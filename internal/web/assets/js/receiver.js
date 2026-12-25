// The items of the peer: its offers, and their content on the way to the store.

import {cleanName} from "./names.js";
import {creditStep, failReasons, itemKinds, parseFrame, splitPull, windowSize} from "./wire.js";

/**
 * The identity of a file. Equal values mean the same content.
 *
 * @typedef {object} Content
 * @property {string} deviceId of the sender
 * @property {string} name as received, before cleanName
 * @property {number} size
 * @property {number} mtime
 * @property {string} head
 */

/**
 * Where received files are kept, by the id of their item. store.js implements
 * it. The calls take effect in their order, also those for different items; only
 * an open that waits for another page is left behind. A promise rejects with an
 * error whose `reason` is a fail reason; without one it counts as `write`.
 * After an error of write, every later write and the finish of the item fail with
 * the same reason, until suspend or discard.
 *
 * @typedef {object} Store
 * @property {(id: string, content: Content) => Promise<{held: number, done: boolean}>} find
 *   looks for the content: the bytes held durably, and whether it is a finished
 *   file of this page, or one that it has now taken over. Such a file then
 *   belongs to this item too
 * @property {(id: string, content: Content, onWait: () => void) => Promise<{offset: number, done: boolean}>} open
 *   begins to receive an item, or finds it finished, as find does. offset is
 *   the number of bytes held. It calls onWait when the answer has to wait for
 *   another page, so that later items go first
 * @property {(id: string, bytes: Uint8Array) => Promise<void>} write appends to
 *   an open item, and takes over the memory of bytes. It resolves when they are
 *   stored
 * @property {(id: string) => Promise<void>} finish stores an open item with all
 *   its bytes as a finished file of this item. It is called behind the last
 *   write, before that one has answered
 * @property {(id: string) => void} suspend ends the use of an open item, also
 *   when open has not answered yet, and keeps its bytes for a later one
 * @property {(id: string, content: Content) => void} discard deletes what is
 *   held of an item. When it is not open, this is any unfinished file with this
 *   content that no other item has open. A finished file stays while it belongs to
 *   another item too, or while the browser can still be reading it
 * @property {() => void} checkpoint makes the bytes of all open items durable.
 *   The feed calls it when the page becomes hidden, the receiver never
 */

// Content below this is not stored on its own while its stream has a write under
// way. So the number of writes depends on the bytes and not on the frames.
const smallContent = 16 << 10;
// How many streams may have content and no end yet, because each of them can
// keep a file open. A sender sends one stream after the other, but the end of a
// failed one is a control message, which can come after the first frames of the
// next streams.
const maxBegun = 32;
// How many contents that automatic download must not pull are remembered.
const maxRefused = 10_000;

const nothingHeld = {held: 0, done: false};

const reasonOf = (error) => (Object.hasOwn(failReasons, error?.reason) ? error.reason : failReasons.write);

/**
 * Creates the receiving side of an engine. The keys of `on` are the control
 * messages it takes while a link is open.
 *
 * @param {import("./engine.js").Context & {
 *   store: Store,
 *   isOwn: (id: string) => boolean,
 *   autoDownload: boolean,
 * }} context
 */
export function createReceiver({emit, tell, isBusy, progress, store, isOwn, autoDownload}) {
  const items = new Map(); // by id, in list order
  const alike = new Map(); // the files among them, by their identity
  // What automatic download leaves to the user: the ids that the user stopped,
  // with their devices, and the identities that were stopped, declined or failed,
  // the oldest first.
  const stopped = new Map();
  const refused = new Set();
  let lookups = Promise.resolve(); // looks at one offer after the other
  let conn = null; // the state of the open link

  // Offers, offersEnd and withdraw pass through one queue, so each finds the
  // result of the earlier ones.
  function enqueue(job) {
    const at = conn;
    lookups = lookups.then(() => (at === conn ? job() : undefined));
  }

  const isOffered = (item) => conn !== null && item.conn === conn;

  function setState(item, state, reason) {
    item.state = state;
    item.reason = reason;
    emit({type: "receivedState", id: item.id, state, ...(reason && {reason})});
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
      state: "available",
      conn, // the link it was last offered on
      deviceId: conn?.deviceId,
      sessionId: conn?.sessionId, // of the peer when it was offered
      stream: null, // from a pull until the item ends
      failure: null, // the reason when this side failed the last transfer
      waiting: false, // is pulled when the peer offers it again
      finished: false, // stays true when the item is dismissed
      earlier: false, // finished in an earlier run
      withdrawn: false, // during the final step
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

  const alikeOf = (item) => Array.from(alike.get(item.identity) ?? []).filter((other) => other !== item);

  function refuse({identity}) {
    refused.delete(identity);
    refused.add(identity);
    if (refused.size > maxRefused) refused.delete(refused.values().next().value);
  }

  const isRefused = (item) => stopped.has(item.id) || refused.has(item.identity);

  function show(item, held, replaces) {
    keep(item);
    const {id, kind, name, size, text} = item;
    const fields = item.content ? {name, size, held} : {text};
    emit({type: "offerReceived", id, kind, ...fields, ...(replaces && {replaces})});
  }

  function remove(item) {
    forget(item);
    emit({type: "offerRemoved", id: item.id});
  }

  function finish(item) {
    item.finished = true;
    if (isOffered(item)) tell({type: "ack", id: item.id});
    setState(item, "done");
  }

  // Frames of a closed stream that still arrive are dropped, and so is what
  // waits to be written.
  function closeStream(stream) {
    const {conn: at, number} = stream;
    stream.open = false;
    stream.item.stream = null;
    at.streams.delete(number);
    at.begun.delete(stream);
    at.disposed += stream.pendingSize;
    stream.pendingSize = 0;
    if (number === 0) pullSoon(at);
    sendCredit(at);
  }

  // Ends the stream of an item, if it has one, and its use of the store. Of two
  // unfinished items with the same content, it is not known whose bytes the store
  // holds, except for a file that began with this stream. So they stay for the
  // other one, and expire if nobody needs them.
  function release(item, keepsBytes) {
    const {stream} = item;
    const hasOwnFile = stream?.offset === 0 && stream.arrived > 0;
    const isShared = alikeOf(item).some((other) => !other.finished && other.state !== "dismissed");
    if (stream) closeStream(stream);
    if (!keepsBytes && item.content && (item.finished || hasOwnFile || !isShared)) {
      store.discard(item.id, item.content);
    } else if (stream) {
      store.suspend(item.id);
    }
  }

  function fail(stream, reason) {
    const {item, number} = stream;
    // The number means nothing on another link.
    const own = stream.conn === conn && number > 0;
    if (isOffered(item)) tell({type: "fail", id: item.id, reason, ...(own && {stream: number})});
    item.failure = reason;
    endFailed(item, reason);
  }

  function endFailed(item, reason) {
    release(item, reason !== failReasons.size);
    if (reason !== failReasons.changed) refuse(item);
    setState(item, "failed", reason);
  }

  // Opens an item in the store, which gives the offset, and then pulls it.
  function open(item) {
    const at = conn;
    const stream = {
      conn: at,
      item,
      own: false,
      open: true,
      number: 0, // until the pull is sent
      answer: null, // of the store to open
      offset: 0,
      arrived: 0, // the position in the file, as bytes, which are stored
      bytes: 0,
      writing: 0, // calls of write without an answer
      pending: null, // the buffer for small content that waits for them
      pendingSize: 0,
      // The final step, which nothing cancels: the end-of-stream frame has
      // arrived, with all content before it. A promise of its end.
      finishing: null,
    };
    item.stream = stream;
    item.failure = null;
    item.waiting = false;
    setState(item, "pulled");
    at.opening.push(stream);
    const answer = (value) => {
      stream.answer = value;
      if (!at.opening.includes(stream)) at.opening.unshift(stream);
      pullSoon(at);
    };
    const onWait = () => {
      at.opening = at.opening.filter((other) => other !== stream);
      pullSoon(at);
    };
    store.open(item.id, item.content, onWait).then(answer, (error) => answer({error}));
  }

  // Joins the answers that come at the same time into one pull.
  function pullSoon(at) {
    if (at.pulling) return;
    at.pulling = true;
    queueMicrotask(() => {
      at.pulling = false;
      if (at === conn) pullOpened();
    });
  }

  // Pulls the opened items in the order of their pulls, up to the first one
  // without an answer.
  function pullOpened() {
    const pulls = [];
    while (conn.opening.length > 0) {
      const [stream] = conn.opening;
      const {item, answer} = stream;
      if (stream.open && !answer) break;
      conn.opening.shift();
      if (!stream.open) continue;
      if (answer.error) {
        fail(stream, reasonOf(answer.error));
      } else if (answer.done) {
        closeStream(stream);
        finish(item);
      } else {
        stream.number = ++conn.lastStream;
        stream.offset = stream.arrived = stream.bytes = answer.offset;
        conn.streams.set(stream.number, stream);
        pulls.push({id: item.id, offset: answer.offset, stream: stream.number});
      }
    }
    for (const message of splitPull(pulls)) tell(message);
  }

  function pull(item) {
    if (item.stream || (item.state !== "available" && item.state !== "failed")) return;
    if (conn && !isOffered(item)) return;
    stopped.delete(item.id);
    refused.delete(item.identity);
    if (conn) {
      open(item);
    } else {
      item.waiting = true;
      setState(item, "pulled");
    }
  }

  // Looks at an offer. The item is new, or known from an earlier link.
  async function take(item) {
    const known = items.get(item.id);
    if (known) {
      takeAgain(known, item);
      return;
    }
    if (!item.content) {
      show(item);
      finish(item);
      return;
    }
    // The store answers after a final step of the same content that still runs.
    const {held, done} = await store.find(item.id, item.content).catch(() => nothingHeld);
    const {conn: at, sessionId} = item;
    const earlier = alikeOf(item).filter((other) => other.conn !== at);
    // Finished before the link was lost, or before the sender restarted: listed
    // already, or dismissed. The copy must not belong to this item too.
    const isKnown = (other) => other.finished && (at !== conn || (!other.earlier && other.sessionId !== sessionId));
    if (done && earlier.some(isKnown)) {
      store.discard(item.id, item.content);
      if (at !== conn) return;
      item.finished = true;
      item.state = "dismissed";
      keep(item);
      tell({type: "ack", id: item.id});
      return;
    }
    // A copy that no other item shows is listed also without the link.
    if (at !== conn && !done) return;
    const replaced = earlier.find((other) => other.waiting || (other.earlier && other.state === "done"));
    if (replaced) forget(replaced);
    show(item, held, replaced?.id);
    if (done) {
      if (replaced?.finished) store.discard(replaced.id, replaced.content);
      finish(item);
    } else if (replaced?.waiting || (autoDownload && !isRefused(item))) {
      open(item);
    }
  }

  function takeAgain(known, item) {
    // An id never stands for other content.
    if (known.identity !== item.identity || known.deviceId !== item.deviceId) return;
    known.conn = conn;
    known.sessionId = item.sessionId;
    if (known.finished) tell({type: "ack", id: known.id});
    else if (known.stream) known.withdrawn = false; // The final step answers.
    else if (known.state === "dismissed") tell({type: "decline", id: known.id});
    else if (known.waiting) open(known);
    // The first one may be lost.
    else if (known.state === "failed" && known.failure) tell({type: "fail", id: known.id, reason: known.failure});
  }

  function withdraw(id) {
    const item = items.get(id);
    if (!item || !isOffered(item) || item.finished || item.state === "dismissed") return;
    if (item.stream?.finishing) {
      item.withdrawn = true; // counts when the final step fails
      return;
    }
    release(item, false);
    remove(item);
  }

  // What was pulled or failed earlier and is not offered on this link is gone. An
  // item whose final step still runs is gone too when this step fails.
  async function endOffers() {
    const at = conn;
    const {deviceId} = at;
    const unoffered = () => Array.from(items.values()).filter((item) => item.deviceId === deviceId && item.conn !== at);
    await Promise.all(unoffered().map((item) => item.stream?.finishing));
    if (at !== conn) return;
    for (const item of unoffered()) {
      if (item.waiting || item.state === "available" || item.state === "failed") remove(item);
    }
    for (const [id, device] of stopped) {
      if (device === deviceId && !at.offers.has(id)) stopped.delete(id);
    }
    emit({type: "offersEnd"});
  }

  function sendCredit(at) {
    const {arrived, disposed, credited} = at;
    if (at !== conn || disposed === credited) return;
    if (disposed < arrived && disposed - credited < creditStep) return;
    // The count only grows, so one credit after a pause stands for all before.
    if (isBusy()) return;
    at.credited = disposed;
    tell({type: "credit", bytes: disposed});
  }

  // Why the next content of a stream is not taken.
  function refusal(stream, size) {
    const {arrived, disposed, begun} = stream.conn;
    if (arrived + size - disposed > windowSize) return failReasons.protocol;
    if (stream.arrived + size > stream.item.size) return failReasons.size;
    if (!begun.has(stream) && begun.size === maxBegun) return failReasons.protocol;
    return undefined;
  }

  function takeContent(stream, content) {
    const {begun} = stream.conn;
    const size = content.length;
    if (!begun.has(stream)) {
      begun.add(stream);
      setState(stream.item, "receiving");
    }
    stream.arrived += size;
    if (stream.pendingSize + size > smallContent) writePending(stream);
    if (stream.writing === 0 || size >= smallContent) {
      write(stream, content);
      return;
    }
    stream.pending ??= new Uint8Array(smallContent);
    stream.pending.set(content, stream.pendingSize);
    stream.pendingSize += size;
  }

  function writePending(stream) {
    const size = stream.pendingSize;
    if (size === 0) return;
    stream.pendingSize = 0;
    write(stream, stream.pending.slice(0, size));
  }

  function write(stream, content) {
    const {conn: at, item} = stream;
    const size = content.length;
    const answer = (error) => {
      stream.writing--;
      at.disposed += size;
      sendCredit(at);
      if (!stream.open) return;
      if (!error) {
        stream.bytes += size;
        progress(stream);
        if (stream.writing === 0) writePending(stream);
      } else if (!stream.finishing) {
        // Otherwise the final step fails with it.
        fail(stream, reasonOf(error));
      }
    };
    stream.writing++;
    store.write(item.id, content).then(() => answer(), (error) => answer(error ?? {}));
  }

  // Begins the final step at once. The next items wait behind it in the store, so
  // many small ones are not all open at the same time.
  function endContent(stream) {
    const {item} = stream;
    if (stream.arrived !== item.size) {
      fail(stream, failReasons.size);
      return;
    }
    stream.conn.begun.delete(stream);
    writePending(stream);
    stream.finishing = store.finish(item.id).then(
      () => {
        closeStream(stream);
        finish(item);
      },
      (error) => {
        if (item.withdrawn) {
          release(item, false);
          remove(item);
        } else {
          fail(stream, reasonOf(error));
        }
      },
    );
  }

  const known = (ids) => ids.map((id) => items.get(id)).filter((item) => item !== undefined);

  return {
    /**
     * Pulls items that are available or failed, in this order. Without a link
     * they are pulled when the same peer offers them again.
     *
     * @param {string[]} ids
     */
    pull(ids) {
      known(ids).forEach(pull);
    },

    /**
     * Ends the transfer of items and keeps their bytes for a later pull. Like
     * dismiss, it ignores an item whose content has arrived completely.
     *
     * @param {string[]} ids
     */
    stop(ids) {
      for (const item of known(ids)) {
        const {stream} = item;
        if (stream?.finishing || (!stream && !item.waiting)) continue;
        if (stream) {
          if (stream.number > 0) tell({type: "stop", id: item.id});
          release(item, true);
        }
        item.waiting = false;
        stopped.set(item.id, item.deviceId);
        refuse(item);
        setState(item, "available");
      }
    },

    /**
     * Hides items and deletes what is stored of them. The peer learns of those
     * that are not finished.
     *
     * @param {string[]} ids
     */
    dismiss(ids) {
      for (const item of known(ids)) {
        if (item.state === "dismissed" || item.stream?.finishing) continue;
        if (!item.finished && isOffered(item)) tell({type: "decline", id: item.id});
        release(item, false);
        if (!item.finished) refuse(item);
        item.waiting = false;
        setState(item, "dismissed");
      }
    },

    /**
     * Switching it on pulls what is available, except content that the user
     * stopped or declined, or that failed.
     *
     * @param {boolean} on
     */
    setAutoDownload(on) {
      autoDownload = on;
      if (!on) return;
      for (const item of items.values()) {
        if (item.state === "available" && !isRefused(item)) pull(item);
      }
    },

    /**
     * Lists files that were finished in an earlier run, before the first link
     * opens. The store knows them by these ids.
     *
     * @param {{id: string, content: Content}[]} files
     */
    addFinished(files) {
      for (const {id, content} of files) {
        const {deviceId, name, size, mtime, head} = content;
        const item = newItem(id, itemKinds.file, cleanName(name) ?? "_", {deviceId, name, size, mtime, head});
        Object.assign(item, {conn: null, deviceId, sessionId: undefined, finished: true, earlier: true});
        show(item, size);
        setState(item, "done");
      }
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
        opening: [], // the streams without a number, in the order of the pulls
        pulling: false,
        streams: new Map(), // the open ones, by number
        begun: new Set(), // those with content and without an end
        lastStream: 0,
        // Content bytes that arrived, that were stored or dropped, and those in
        // the last credit.
        arrived: 0,
        disposed: 0,
        credited: 0,
      };
      for (const item of items.values()) {
        if (item.state === "available") remove(item);
      }
    },

    /** Goes on after a pause of isBusy. */
    resume() {
      if (conn) sendCredit(conn);
    },

    /**
     * The link or, with or without one, the session has ended.
     *
     * @param {boolean} sessionOver
     */
    close(sessionOver) {
      conn = null;
      for (const item of items.values()) {
        const {stream} = item;
        if (stream && !stream.finishing) {
          release(item, true);
          item.waiting = true;
          if (!sessionOver) setState(item, "interrupted");
        }
        // It still continues when the same peer returns in a later session.
        if (sessionOver && item.waiting && item.reason !== "sessionEnded") setState(item, "failed", "sessionEnded");
      }
    },

    /**
     * Takes a data frame. What is dropped counts as disposed of at once, the
     * rest when the store has answered.
     *
     * @param {ArrayBuffer} data
     */
    frame(data) {
      const frame = parseFrame(data);
      if (!frame) return;
      const {stream: number, content} = frame;
      const size = content.length;
      const stream = conn.streams.get(number);
      const reason = stream && refusal(stream, size);
      conn.arrived += size;
      if (!stream || stream.finishing) {
        conn.disposed += size;
      } else if (size === 0) {
        endContent(stream);
      } else if (reason) {
        conn.disposed += size;
        fail(stream, reason);
      } else {
        takeContent(stream, content);
      }
      sendCredit(conn);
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
        const stream = conn.streams.get(number);
        if (stream?.item.id !== id || stream.finishing) return;
        endFailed(stream.item, reason);
      },
    },
  };
}
