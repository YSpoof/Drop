// The items of the peer: its offers, and their content on the way into downloads
// of the browser.

import {createGathering, createPulls, planDownload} from "./batch.js";
import {cleanName} from "./names.js";
import {creditStep, failReasons, itemKinds, parseFrame, splitPull, windowSize} from "./wire.js";

/**
 * What the receiver needs beyond the context of both directions.
 *
 * @typedef {object} Downloads
 * @property {(file: {name: string, size: number, mime: string}) => Promise<object>} open
 *   begins a download, as `open` of createDownloads
 * @property {() => number} now the time in milliseconds since 1970
 * @property {number} [limit] the most bytes that one download may have, Infinity
 *   for no limit. While it is not known, pulls wait for setLimit
 * @property {(key: string) => boolean} hasFinished whether this tab has downloaded
 *   the content completely. The key is the hexadecimal SHA-256 of the JSON array
 *   `[deviceId, name, size, mtime, head]`, with the name as received
 * @property {(keys: string[]) => void} addFinished remembers the contents of a
 *   complete download, called once for each
 */

// How many contents that automatic download must not pull are remembered.
const maxRefused = 10_000;

const interrupted = "interrupted";
const sessionEnded = "sessionEnded";

/**
 * Creates the receiving side of an engine. The keys of `on` are the control
 * messages it takes while a link is open.
 *
 * @param {import("./engine.js").Context & Downloads & {
 *   isOwn: (id: string) => boolean,
 *   autoDownload: boolean,
 *   timers: import("./batch.js").Timers,
 * }} context
 */
export function createReceiver({
  emit, tell, isBusy, progress, hash, isOwn, autoDownload, timers, open, now, limit, hasFinished, addFinished,
}) {
  const items = new Map(); // by id, in list order
  const alike = new Map(); // the files among them, by their identity
  const streams = new Map(); // by the id that they have in `pulls`
  const waiting = []; // the pulls that are not sent yet, each a list of items
  // What automatic download leaves to the user: the ids that the user stopped,
  // with their devices, and the identities that were pulled without success or
  // declined, the oldest first.
  const stopped = new Map();
  const refused = new Set();
  let lookups = Promise.resolve(); // looks at one offer after the other
  let lastPulled = 0;
  let conn = null; // the state of the open link

  const pulls = createPulls({open, now, onEnd: endDownload});
  const gathering = createGathering({timers, onPull: pullWanted});

  // Offers, offersEnd and withdraw pass through one queue, so each finds the
  // result of the earlier ones.
  function enqueue(job) {
    const at = conn;
    lookups = lookups.then(() => (at === conn ? job() : undefined));
  }

  const isOffered = (item) => conn !== null && item.conn === conn && !item.withdrawn;

  function setState(item, state, reason) {
    item.state = state;
    item.reason = reason;
    item.again = state === "done" && item.content !== null && isOffered(item);
    const {id, again} = item;
    emit({type: "receivedState", id, state, ...(reason && {reason}), ...(again && {again})});
  }

  function newItem(id, kind, name, content, text) {
    return {
      id,
      kind,
      name, // cleaned
      content, // null for a text
      text,
      size: content?.size,
      identity: JSON.stringify(content ? Object.values(content) : text),
      key: "", // of a file, for what the tab remembers
      state: "available",
      reason: undefined,
      again: false, // the last event said that it can be pulled again
      conn, // the link it was last offered on
      deviceId: conn.deviceId,
      sessionId: conn.sessionId, // of the peer when it was offered
      stream: null, // from the start of a pull until its download is over
      waiting: null, // the pull in `waiting` that it belongs to
      failure: null, // the reason when this side failed the last transfer
      finished: false, // downloaded once; stays true when the item is dismissed
      withdrawn: false,
    };
  }

  function keep(item) {
    const {id, content, identity} = item;
    items.set(id, item);
    if (!content) return;
    if (!alike.has(identity)) alike.set(identity, new Set());
    alike.get(identity).add(item);
  }

  function forget(item) {
    const {id, identity} = item;
    items.delete(id);
    const others = alike.get(identity);
    others?.delete(item);
    if (others?.size === 0) alike.delete(identity);
  }

  function refuse({identity}) {
    refused.delete(identity);
    refused.add(identity);
    if (refused.size > maxRefused) refused.delete(refused.values().next().value);
  }

  const isRefused = (item) => stopped.has(item.id) || refused.has(item.identity);

  function show(item, replaces) {
    keep(item);
    const {id, kind, name, size, text} = item;
    const fields = item.content ? {name, size, held: 0} : {text};
    emit({type: "offerReceived", id, kind, ...fields, ...(replaces && {replaces})});
  }

  function remove(item) {
    leaveWaiting(item);
    forget(item);
    emit({type: "offerRemoved", id: item.id});
  }

  // Pulls

  function tooLarge(count) {
    emit({type: "commandFailed", command: "pull", reason: count === 1 ? "fileLimit" : "zipLimit"});
  }

  const pulledFile = ({name, size, content}, id) => ({id: String(id), name, size, mtime: content.mtime});

  function fits(files) {
    try {
      return planDownload(files.map(pulledFile), now()).size <= limit;
    } catch {
      return false; // Its length is no number that a peer can mean.
    }
  }

  // An item of an earlier link that the peer has not repeated yet, but still can.
  const isAwaited = (item) => !conn.offersEnded && item.deviceId === conn.deviceId && !item.withdrawn;

  function canPull(item) {
    if (!item.content || item.stream || item.waiting) return false;
    if (conn && !isOffered(item) && !isAwaited(item)) return false;
    return item.state === "available" || item.state === "failed" || item.again;
  }

  // Lets files wait for offersEnd, on this link or the next one, or for the limit.
  function wait(files) {
    waiting.push(files);
    for (const item of files) {
      item.waiting = files;
      item.failure = null;
      setState(item, "pulled");
    }
  }

  function leaveWaiting(item) {
    const files = item.waiting;
    if (!files) return;
    item.waiting = null;
    files.splice(files.indexOf(item), 1);
    if (files.length === 0) waiting.splice(waiting.indexOf(files), 1);
  }

  function sendWaiting() {
    if (!conn?.offersEnded || limit === undefined) return;
    for (const pulled of [...waiting]) {
      const files = pulled.filter(isOffered);
      files.forEach(leaveWaiting);
      if (files.length === 0) continue;
      if (fits(files)) {
        start(files, false);
        continue;
      }
      for (const item of files) {
        if (item.finished) endSecond(item, "available", undefined, "memory");
        else endFirst(item, "available");
      }
      tooLarge(files.length);
    }
  }

  // Pulls files that are offered on the open link into one download.
  function start(files, isAutomatic) {
    const pulled = files.map((item) => {
      const file = pulledFile(item, ++lastPulled);
      const stream = {
        id: file.id,
        conn,
        item,
        number: ++conn.lastStream,
        isAutomatic,
        own: false,
        open: true,
        bytes: 0, // what the download has taken
        last: null, // the content of the last answer of `pulls`, and its size
      };
      streams.set(stream.id, stream);
      conn.streams.set(stream.number, stream);
      item.stream = stream;
      item.failure = null;
      if (item.state !== "pulled") setState(item, "pulled");
      return file;
    });
    pulls.pull(pulled);
    const wanted = files.map(({id, stream}) => ({id, offset: 0, stream: stream.number}));
    for (const message of splitPull(wanted)) tell(message);
  }

  // Before the limit is known, setLimit asks for them again.
  function pullWanted(ids) {
    const files = listed(ids).filter((item) => canPull(item) && !isRefused(item));
    if (files.length > 0 && limit !== undefined && fits(files)) start(files, true);
  }

  function gatherAvailable() {
    if (!autoDownload) return;
    const isWanted = (item) => item.state === "available" && isOffered(item) && !isRefused(item);
    gathering.add(Array.from(items.values()).filter(isWanted).map(({id}) => id));
  }

  // The end of a download

  function closeStream(stream) {
    stream.open = false;
    stream.item.stream = null;
    streams.delete(stream.id);
    stream.conn.streams.delete(stream.number);
  }

  // Runs within any call of `pulls`, or when the browser ends a download. `state`
  // is `done`, `available`, `failed`, or one that the callers below pass:
  // `failedByPeer`, `withdrawn`, `dismissed`.
  function endDownload(outcomes, cause) {
    const ended = outcomes.map(({id, state, reason}) => ({stream: streams.get(id), state, reason}));
    for (const {stream} of ended) closeStream(stream);
    if (ended[0].state === "done") addFinished(ended.map(({stream}) => stream.item.key));
    for (const {stream, state, reason} of ended) {
      if (state === "done") {
        finish(stream);
        continue;
      }
      tellEnd(stream, state, reason);
      if (stream.item.finished) endSecond(stream.item, state, reason, cause);
      else endFirst(stream.item, state, reason);
    }
    if (cause === "memory" && !ended[0].stream.isAutomatic) tooLarge(ended.length);
  }

  function finish({conn: at, item}) {
    item.finished = true;
    if (at === conn || isOffered(item)) tell({type: "ack", id: item.id});
    setState(item, "done");
  }

  // Tells the sender that the stream is closed. The number means nothing on
  // another link.
  function tellEnd({conn: at, item, number}, state, reason) {
    const {id} = item;
    switch (state) {
      case "failedByPeer":
      case "withdrawn":
        return;
      case "failed":
        if (at === conn) tell({type: "fail", id, reason, stream: number});
        return;
      case "dismissed":
        if (!item.finished) {
          if (isOffered(item)) tell({type: "decline", id});
          return;
        }
        break;
      default:
    }
    if (at === conn) tell({type: "stop", id});
  }

  // The file of the first download is whole, whatever became of this one.
  function endSecond(item, state, reason, cause) {
    if (state === "dismissed") setState(item, state);
    else if (cause === "memory") setState(item, "done");
    else setState(item, "done", reason === "refused" ? reason : interrupted);
  }

  function endWaitingSecond(item) {
    leaveWaiting(item);
    endSecond(item, "available");
  }

  function endFirst(item, state, reason) {
    if (state !== "withdrawn" && reason !== failReasons.changed) refuse(item);
    if (state === "dismissed") {
      setState(item, state);
    } else if (isGone(item)) {
      remove(item);
    } else {
      if (state === "failed" && reason !== sessionEnded) item.failure = reason;
      setState(item, state === "failedByPeer" ? "failed" : state, reason);
    }
  }

  // The sender does not offer it any more. Until offersEnd that is not known.
  function isGone(item) {
    if (item.withdrawn) return true;
    return conn !== null && conn.offersEnded && item.deviceId === conn.deviceId && item.conn !== conn;
  }

  // Offers

  // Its download ended early, so it stays in the list for its next offer.
  const isInterrupted = ({state, reason}) => (
    (state === "available" && reason !== undefined) || (state === "failed" && reason === sessionEnded)
  );

  // The listed item whose place an offer with the same content takes.
  function findReplaced(earlier) {
    const shown = earlier.filter(({state}) => state !== "dismissed");
    return shown.find(({finished}) => finished)
      ?? shown.find((other) => other.stream || other.waiting || isInterrupted(other));
  }

  // What runs or waits for the replaced item goes on for the new one.
  function takePlace(item, replaced) {
    const {stream} = replaced;
    if (item.finished) leaveWaiting(replaced);
    const files = replaced.waiting;
    forget(replaced);
    if (stream) stream.item = item;
    item.stream = stream;
    if (files) files[files.indexOf(replaced)] = item;
    item.waiting = files;
  }

  // Looks at an offer. The item is new, or known from an earlier link.
  async function take(item) {
    const known = items.get(item.id);
    if (known) {
      takeAgain(known, item);
      gathering.offered();
      return;
    }
    if (!item.content) {
      item.finished = true;
      show(item);
      tell({type: "ack", id: item.id});
      setState(item, "done");
      gathering.offered();
      return;
    }
    const at = conn;
    item.key = await hash(new TextEncoder().encode(item.identity));
    if (at !== conn) return;
    const earlier = Array.from(alike.get(item.identity) ?? []).filter((other) => !isOffered(other));
    const replaced = findReplaced(earlier);
    item.finished = hasFinished(item.key) || replaced?.finished === true;
    const isWanted = !item.finished && !replaced && autoDownload && !isRefused(item);
    gathering.offered(isWanted ? item.id : undefined);
    if (item.finished) tell({type: "ack", id: item.id});
    // The user has dismissed the file, and the sender has restarted.
    const isHidden = ({finished, state, sessionId}) => (
      finished && state === "dismissed" && sessionId !== item.sessionId
    );
    if (item.finished && !replaced && earlier.some(isHidden)) {
      item.state = "dismissed";
      keep(item);
      return;
    }
    if (replaced) takePlace(item, replaced);
    show(item, replaced?.id);
    if (item.finished && !item.stream) {
      setState(item, "done", replaced?.finished ? replaced.reason : undefined);
    } else if (replaced) {
      setState(item, replaced.state, replaced.reason);
    }
  }

  function takeAgain(known, item) {
    // An id never stands for other content.
    if (known.identity !== item.identity || known.deviceId !== item.deviceId) return;
    known.conn = conn;
    known.sessionId = item.sessionId;
    known.withdrawn = false;
    if (known.finished) {
      tell({type: "ack", id: known.id});
      if (known.state === "done" && known.content) setState(known, "done", known.reason);
    } else if (known.state === "dismissed") {
      tell({type: "decline", id: known.id});
    } else if (known.state === "failed" && known.failure) {
      // The first one may be lost.
      tell({type: "fail", id: known.id, reason: known.failure});
    }
  }

  function withdraw(id) {
    const item = items.get(id);
    if (!item || !isOffered(item)) return;
    item.withdrawn = true;
    // Without effect when the last step of its download runs. The result of this
    // step then decides.
    if (item.stream) pulls.fail(item.stream.id, "withdrawn");
    else if (item.again) setState(item, "done", item.reason);
    else if (item.waiting && item.finished) endWaitingSecond(item);
    else if (!item.finished && item.state !== "dismissed") remove(item);
  }

  // What was pulled, interrupted or failed earlier and is not offered on this link
  // is gone. A download in its last step decides when it is over.
  function endOffers() {
    conn.offersEnded = true;
    for (const item of [...items.values()]) {
      if (!item.finished && !item.stream && item.state !== "dismissed" && isGone(item)) remove(item);
    }
    for (const [id, device] of stopped) {
      if (device === conn.deviceId && !conn.offers.has(id)) stopped.delete(id);
    }
    sendWaiting();
    emit({type: "offersEnd"});
    gathering.offersEnd();
  }

  // Content

  function sendCredit(at) {
    const {arrived, disposed, credited} = at;
    if (at !== conn || disposed === credited) return;
    if (disposed < arrived && disposed - credited < creditStep) return;
    // The count only grows, so one credit after a pause stands for all before.
    if (isBusy()) return;
    at.credited = disposed;
    tell({type: "credit", bytes: disposed});
  }

  function takeContent(stream, content) {
    const {id, conn: at, item, number} = stream;
    if (item.state === "pulled") setState(item, "receiving");
    if (content.length === 0) {
      at.streams.delete(number); // What still arrives for it is dropped.
      pulls.end(id);
      return;
    }
    const answer = pulls.write(id, content);
    // Content that waits together has one answer. Nothing is kept for each frame,
    // because a peer can send millions of tiny ones.
    if (stream.last?.answer === answer) {
      stream.last.size += content.length;
      return;
    }
    const part = {answer, size: content.length};
    stream.last = part;
    answer.then((isTaken) => {
      at.disposed += part.size;
      if (isTaken) {
        stream.bytes += part.size;
        progress(stream);
      }
      sendCredit(at);
    });
  }

  const listed = (ids) => ids.map((id) => items.get(id)).filter((item) => item !== undefined);
  const pulledIds = (list) => list.filter(({stream}) => stream).map(({stream}) => stream.id);

  return {
    /**
     * Pulls files into one download, in this order: those that are available or
     * failed, and finished ones that have `again`. Without a link, or while the
     * peer has not repeated all their offers, they wait, and those that it has
     * offered again by offersEnd are pulled together. More than the limit is
     * refused as a whole with the event `commandFailed`.
     *
     * @param {string[]} ids
     */
    pull(ids) {
      const files = [...new Set(listed(ids))].filter(canPull);
      if (files.length === 0) return;
      if (limit !== undefined && !fits(files)) {
        tooLarge(files.length);
        return;
      }
      gathering.remove(files.map(({id}) => id));
      for (const item of files) {
        stopped.delete(item.id);
        refused.delete(item.identity);
      }
      if (conn && limit !== undefined && files.every(isOffered)) start(files, false);
      else wait(files);
    },

    /**
     * Ends the downloads of items, at any moment before the browser has taken
     * all of them.
     *
     * @param {string[]} ids
     */
    stop(ids) {
      const running = listed(ids).filter(({stream, waiting: files}) => stream || files);
      for (const item of running) {
        if (!item.finished) stopped.set(item.id, item.deviceId);
      }
      pulls.abort(pulledIds(running), "available");
      for (const item of running) {
        if (!item.waiting) continue;
        if (item.finished) {
          endWaitingSecond(item);
        } else {
          leaveWaiting(item);
          endFirst(item, "available");
        }
      }
    },

    /**
     * Hides items, and ends their downloads as stop does. The peer learns of
     * those that are not finished.
     *
     * @param {string[]} ids
     */
    dismiss(ids) {
      const dismissed = listed(ids);
      pulls.abort(pulledIds(dismissed), "dismissed");
      for (const item of dismissed) {
        if (item.state === "dismissed") continue;
        leaveWaiting(item);
        if (!item.finished) {
          if (isOffered(item)) tell({type: "decline", id: item.id});
          refuse(item);
        }
        setState(item, "dismissed");
      }
    },

    /**
     * Switching it on pulls what is available, except content that the user
     * stopped or declined, or whose download was interrupted or failed.
     *
     * @param {boolean} on
     */
    setAutoDownload(on) {
      autoDownload = on;
      if (on) gatherAvailable();
      else gathering.clear();
    },

    /**
     * The service worker came or went, or it is known now whether there is one.
     * Ends the downloads that are larger and have not begun, each with the event
     * `commandFailed` when a command pulled it.
     *
     * @param {number} bytes the most that one download may have, Infinity for no
     *   limit
     */
    setLimit(bytes) {
      const isFirst = limit === undefined;
      limit = bytes;
      pulls.limit(bytes);
      sendWaiting();
      if (isFirst) gatherAvailable();
    },

    /**
     * A link has opened. Offers of an earlier one that were not pulled leave the
     * list.
     *
     * @param {string} deviceId of the peer
     * @param {string} sessionId of the peer
     */
    open(deviceId, sessionId) {
      conn = {
        deviceId,
        sessionId,
        offers: new Set(), // the ids that the peer offered
        offersEnded: false,
        streams: new Map(), // those whose end has not arrived, by number
        lastStream: 0,
        // Content bytes that arrived, that were taken by a download or dropped,
        // and those in the last credit.
        arrived: 0,
        disposed: 0,
        credited: 0,
      };
      for (const item of [...items.values()]) {
        if (item.state === "available" && !isInterrupted(item)) remove(item);
      }
    },

    /** Goes on after a pause of isBusy. */
    resume() {
      if (conn) sendCredit(conn);
    },

    /**
     * The link or, with or without one, the session has ended.
     *
     * @param {boolean} isSessionOver
     */
    close(isSessionOver) {
      conn = null;
      gathering.linkLost();
      if (isSessionOver) pulls.sessionEnded();
      else pulls.linkLost();
      for (const item of items.values()) {
        if (item.again) {
          setState(item, "done", item.reason);
        } else if (item.waiting && item.finished) {
          endWaitingSecond(item);
        } else if (item.waiting && isSessionOver) {
          leaveWaiting(item);
          endFirst(item, "failed", sessionEnded);
        }
      }
    },

    /**
     * Takes a data frame. What is dropped counts as disposed of at once, the
     * rest when its download has taken it.
     *
     * @param {ArrayBuffer} data
     */
    frame(data) {
      const frame = parseFrame(data);
      if (!frame) return;
      const {stream: number, content} = frame;
      const at = conn;
      const stream = at.streams.get(number);
      const isOverrun = at.arrived + content.length - at.disposed > windowSize;
      at.arrived += content.length;
      if (stream && !isOverrun) {
        takeContent(stream, content);
      } else {
        at.disposed += content.length;
        if (stream) pulls.abort([stream.id], "failed", failReasons.protocol);
      }
      sendCredit(at);
    },

    on: {
      offer({id, kind, name, size, mtime, head, text}) {
        if (conn.offers.has(id) || isOwn(id)) return;
        conn.offers.add(id);
        if (kind === itemKinds.text) {
          const item = newItem(id, kind, undefined, null, text);
          enqueue(() => take(item));
          return;
        }
        const clean = cleanName(name);
        if (clean === null) {
          tell({type: "fail", id, reason: failReasons.name});
          return;
        }
        const item = newItem(id, kind, clean, {deviceId: conn.deviceId, name, size, mtime, head});
        enqueue(() => take(item));
      },

      offersEnd: () => enqueue(endOffers),
      withdraw: ({id}) => enqueue(() => withdraw(id)),

      // A failure of an earlier pull can arrive after a stop and a new pull.
      fail({id, reason, stream: number}) {
        const stream = items.get(id)?.stream;
        if (stream?.conn === conn && stream.number === number) pulls.fail(stream.id, "failedByPeer", reason);
      },
    },
  };
}
