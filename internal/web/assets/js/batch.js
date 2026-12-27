// The files of one pull as one download: a single file as itself, several as one
// zip that is written while they arrive.

import {createZip, zipLength} from "./zipStream.js";

const quietMillis = 1000;
const mime = "application/octet-stream";
// Waiting content below the first size is copied behind the content before it,
// until the buffer has the second one. So a peer that sends tiny frames cannot make
// the page hold more buffers than its window has room for.
const largeChunk = 64 * 1024;
const fullBuffer = 256 * 1024;

/**
 * @typedef {object} PulledFile
 * @property {string} id
 * @property {string} name cleaned, with its folders
 * @property {number} size
 * @property {number} mtime in milliseconds since 1970
 */

/**
 * What became of a file when its download was over.
 *
 * @typedef {object} Outcome
 * @property {string} id
 * @property {string} state `done` when the browser took the whole download. The
 *   files that ended it get what `abort` or `fail` was given, and the others are
 *   `available`. A file with wrong content is `failed` without such a call
 * @property {string} [reason] `interrupted` or `refused` for an `available` file
 *   that did not end the download itself
 */

/**
 * The download of files that are pulled together.
 *
 * @param {PulledFile[]} files at least one, in the order of the pull
 * @param {number} now the time of the pull in milliseconds since 1970
 * @returns {{name: string, size: number, entries: import("./zipStream.js").ZipStreamEntry[] | null}}
 *   the name and the exact length, and the entries of the zip, or null for a
 *   single file. Throws a RangeError when the length is not a safe integer
 */
export function planDownload(files, now) {
  const {name, entries: names} = saveNames(files.map((file) => file.name), now);
  if (!names) return {name, size: files[0].size, entries: null};
  const entries = files.map(({size, mtime}, i) => ({name: names[i], size, time: mtime}));
  return {name, size: zipLength(entries), entries};
}

const interrupted = {state: "available", reason: "interrupted"};

// The files of a download that the browser or the service worker ended. With
// `memory` it was too large to begin, so nothing was interrupted.
function endedEarly(cause) {
  switch (cause) {
    case "refused":
      return {state: "available", reason: "refused"};
    case "memory":
      return {state: "available"};
    default:
      return interrupted;
  }
}

// Copies a small chunk behind the last waiting buffer of its file. Returns false
// when it has to begin one of its own.
function join(buffer, chunk) {
  if (!buffer || buffer.isTaken || chunk.length >= largeChunk) return false;
  if (buffer.length >= (buffer.isJoined ? fullBuffer : largeChunk)) return false;
  const length = buffer.length + chunk.length;
  if (length > buffer.data.length) {
    const data = new Uint8Array(Math.min(2 * length, fullBuffer + largeChunk));
    data.set(buffer.data.subarray(0, buffer.length));
    buffer.data = data;
    buffer.isJoined = true;
  }
  buffer.data.set(chunk, buffer.length);
  buffer.length = length;
  return true;
}

// One download, from its pull to its end. `turn` is fulfilled when the ones
// before it are over.
function createDownload({files: pulled, open, now, turn, onOver}) {
  const {name, size, entries} = planDownload(pulled, now);
  const zip = entries && createZip(entries);
  // With the content that the sink has not taken. It is taken file after file, so
  // content that comes before its turn waits here.
  const files = pulled.map((file) => ({id: file.id, size: file.size, arrived: 0, ended: false, buffers: []}));
  const over = Promise.withResolvers();
  let isOver = false;
  let begun = false;
  let sink = null;
  let missing = files.length; // the files whose content has not all arrived
  let wake = () => {};

  function end(outcomeOf, cause) {
    if (isOver) return;
    isOver = true;
    over.resolve();
    for (const {buffers} of files) {
      for (const {answer} of buffers.splice(0)) answer.resolve(false);
    }
    onOver(files.map(({id}) => ({id, ...outcomeOf(id)})), cause);
  }

  function abort(ids, state, reason) {
    if (isOver) return;
    sink?.abort();
    const own = {state, ...(reason && {reason})};
    end((id) => (ids.has(id) ? own : interrupted));
  }

  // The next content of a file, or undefined when all of it was taken.
  async function contentOf(file) {
    while (file.buffers.length === 0 && !file.ended) {
      const arrival = Promise.withResolvers();
      wake = arrival.resolve;
      await arrival.promise;
    }
    return file.buffers[0];
  }

  // Hands one piece after the other to the sink, so what it has no room for stays
  // in the page. After an abort the sink rejects the next one.
  async function run() {
    await turn;
    await contentOf(files[0]);
    if (isOver) return;
    begun = true;
    sink = await open({name, size, mime});
    if (isOver) {
      sink.abort();
      return;
    }
    // While the sender is silent, no call of the sink would tell an early end.
    sink.closed.then((reason) => {
      if (reason !== undefined) end(() => endedEarly(reason), reason);
    });
    for (const file of files) {
      if (zip) await sink.write(zip.next());
      for (let next = await contentOf(file); next; next = await contentOf(file)) {
        next.isTaken = true;
        const content = next.data.subarray(0, next.length);
        for (const piece of zip ? zip.content(content) : [content]) await sink.write(piece);
        file.buffers.shift();
        next.answer.resolve(true);
      }
      if (zip) await sink.write(zip.endEntry());
    }
    if (zip) await sink.write(zip.finish());
    await sink.end();
  }

  run().then(
    () => end(() => ({state: "done"})),
    (error) => end(() => endedEarly(error?.reason), error?.reason),
  );

  return {
    over: over.promise,
    abort,
    hasAll: () => missing === 0,

    write(index, chunk) {
      const file = files[index];
      if (isOver || file.ended) return Promise.resolve(false);
      if (file.arrived + chunk.length > file.size) {
        abort(new Set([file.id]), "failed", "size");
        return Promise.resolve(false);
      }
      file.arrived += chunk.length;
      const last = file.buffers.at(-1);
      if (join(last, chunk)) return last.answer.promise;
      const answer = Promise.withResolvers();
      file.buffers.push({data: chunk, length: chunk.length, answer, isTaken: false, isJoined: false});
      wake();
      return answer.promise;
    },

    end(index) {
      const file = files[index];
      if (isOver || file.ended) return;
      if (file.arrived !== file.size) {
        abort(new Set([file.id]), "failed", "size");
        return;
      }
      file.ended = true;
      missing--;
      wake();
    },

    limit(bytes) {
      if (!begun && size > bytes) end(() => endedEarly("memory"), "memory");
    },
  };
}

/**
 * Receives the files of each pull as one download, one download after the other
 * in the order of the pulls. A download ends as a whole: all its files are done
 * when the browser took the last byte, and none when anything ends it earlier.
 *
 * @param {object} config
 * @param {(file: {name: string, size: number, mime: string}) => Promise<object>} config.open
 *   begins a download, as `open` of createDownloads. `closed` of the sink is
 *   fulfilled when the download is over: with the reason of an early end, or
 *   with undefined
 * @param {() => number} config.now the time in milliseconds since 1970
 * @param {(outcomes: Outcome[], cause?: string) => void} config.onEnd receives
 *   the files of a download that is over, in the order of their pull, also within
 *   a call that ends it. They can be pulled again at once. `cause` is the reason
 *   of the sink when that ended the download
 */
export function createPulls({open, now, onEnd}) {
  const running = new Map(); // the download and the place in it of each file, by id
  let turn = Promise.resolve(); // fulfilled when all downloads so far are over

  const downloadsOf = (ids) => new Set(ids.flatMap((id) => running.get(id)?.download ?? []));

  function abort(ids, state, reason) {
    const causes = new Set(ids);
    for (const download of downloadsOf(ids)) download.abort(causes, state, reason);
  }

  // For what does not end a download any more that has all its content.
  function abortIncomplete(ids, state, reason) {
    abort(ids.filter((id) => running.get(id)?.download.hasAll() === false), state, reason);
  }

  return {
    /**
     * Fixes one download for files. One that is being received is left out.
     * Throws as planDownload does.
     *
     * @param {PulledFile[]} files
     * @returns {string[]} the ids to pull, in this order
     */
    pull(files) {
      const fresh = new Map();
      for (const file of files) {
        if (!running.has(file.id)) fresh.set(file.id, file);
      }
      const ids = [...fresh.keys()];
      if (ids.length === 0) return ids;
      const onOver = (outcomes, cause) => {
        for (const id of ids) running.delete(id);
        onEnd(outcomes, cause);
      };
      const download = createDownload({files: [...fresh.values()], open, now: now(), turn, onOver});
      turn = turn.then(() => download.over);
      ids.forEach((id, index) => running.set(id, {download, index}));
      return ids;
    },

    /**
     * Takes the next content of a file, which must not change afterwards. Content
     * that comes before its turn is held.
     *
     * @param {string} id
     * @param {Uint8Array} chunk
     * @returns {Promise<boolean>} fulfilled when the content counts for `credit`:
     *   with true when the download took it, with false when it was dropped. It
     *   never rejects. Small chunks that wait together are taken or dropped
     *   together, and get the same promise
     */
    write(id, chunk) {
      const file = running.get(id);
      return file ? file.download.write(file.index, chunk) : Promise.resolve(false);
    },

    /**
     * All content of a file has arrived.
     *
     * @param {string} id
     */
    end(id) {
      const file = running.get(id);
      file?.download.end(file.index);
    },

    /**
     * Ends the downloads of files on request, at any moment before the browser
     * took the last byte. These files get the given outcome, and the others are
     * interrupted.
     *
     * @param {string[]} ids
     * @param {string} state such as `available` for a stop
     * @param {string} [reason]
     */
    abort,

    /**
     * The peer failed or withdrew a file. As abort, but without effect once all
     * content of the download has arrived.
     *
     * @param {string} id
     * @param {string} state
     * @param {string} [reason]
     */
    fail: (id, state, reason) => abortIncomplete([id], state, reason),

    /** The link is lost: what has not all its content is interrupted. */
    linkLost: () => abortIncomplete([...running.keys()], interrupted.state, interrupted.reason),

    /** The session has ended, and every download with it. */
    sessionEnded: () => abort([...running.keys()], "failed", "sessionEnded"),

    /**
     * The service worker is gone: ends the downloads that have not begun and are
     * larger, with the cause `memory`.
     *
     * @param {number} bytes the most that one download may have now
     */
    limit(bytes) {
      for (const download of downloadsOf([...running.keys()])) download.limit(bytes);
    },

    /**
     * Whether nothing but the browser or a request ends the download of a file any
     * more, because all its content has arrived.
     *
     * @param {string} id
     * @returns {Promise<void> | undefined} fulfilled after `onEnd`, or undefined
     *   while content is missing
     */
    finishing(id) {
      const download = running.get(id)?.download;
      return download?.hasAll() ? download.over : undefined;
    },
  };
}

/**
 * Gathers the files of automatic download into pulls: what is wanted is pulled
 * together when the peer has sent `offersEnd` on this link and its last offer is
 * 1 second old.
 *
 * @param {object} config
 * @param {Timers} config.timers
 * @param {(ids: string[]) => void} config.onPull
 */
export function createGathering({timers, onPull}) {
  const {setTimeout, clearTimeout} = timers;
  const wanted = new Set();
  let offersEnded = false;
  let quiet; // runs for 1 second after each offer

  function check() {
    if (!offersEnded || quiet !== undefined || wanted.size === 0) return;
    const ids = [...wanted];
    wanted.clear();
    onPull(ids);
  }

  function stopQuietTime() {
    clearTimeout(quiet);
    quiet = undefined;
  }

  return {
    /**
     * An offer has arrived.
     *
     * @param {string} [id] left out when it is not to be pulled
     */
    offered(id) {
      if (id !== undefined) wanted.add(id);
      stopQuietTime();
      quiet = setTimeout(() => {
        quiet = undefined;
        check();
      }, quietMillis);
    },

    /** @param {string[]} ids of earlier offers: automatic download is switched on */
    add(ids) {
      for (const id of ids) wanted.add(id);
      check();
    },

    /** @param {string[]} ids withdrawn, dismissed, or pulled by the user */
    remove(ids) {
      for (const id of ids) wanted.delete(id);
    },

    /** Automatic download is switched off. */
    clear: () => wanted.clear(),

    /** The peer has sent `offersEnd`. */
    offersEnd() {
      offersEnded = true;
      check();
    },

    /** The link is lost, or the session has ended. */
    linkLost() {
      offersEnded = false;
      wanted.clear();
      stopQuietTime();
    },
  };
}

/**
 * @typedef {object} Timers
 * @property {(run: () => void, milliseconds: number) => unknown} setTimeout
 * @property {(timer: unknown) => void} clearTimeout
 */

/**
 * Belongs to the stored files, and goes with them.
 *
 * Keeps the batches of received files, by the ids of their items. A file is
 * open from its pull until it is finished or leaves; also while it is
 * interrupted. A batch ends when none of its files is open, and at the latest
 * with `sessionEnd`.
 *
 * The files of one pull command are one batch. The files of automatic download
 * gather in one batch, and those that continue from before the session in
 * another. Each of these two ends only when the peer has sent `offersEnd` on
 * the current link and none of its files was open for 1 second.
 *
 * @param {object} config
 * @param {Timers} config.timers
 * @param {(ids: string[]) => void} config.onEnd receives the finished files of
 *   an ended batch, in the order of their pull; not called when there are none
 */
export function createBatches({timers, onEnd}) {
  const {setTimeout, clearTimeout} = timers;
  // The files of the batches that have not ended, by id.
  const files = new Map();
  // The batches that stay open for more files, by their kind.
  const gathering = new Map();
  let offersEnded = false;

  const newBatch = (kind) => ({kind, files: new Set(), open: 0, quiet: undefined});

  function add(batch, id) {
    const file = {id, batch, finished: false};
    files.set(id, file);
    batch.files.add(file);
    batch.open++;
  }

  function stopQuietTime(batch) {
    clearTimeout(batch.quiet);
    batch.quiet = undefined;
  }

  function end(batch) {
    stopQuietTime(batch);
    gathering.delete(batch.kind);
    const finished = [];
    for (const file of batch.files) {
      files.delete(file.id);
      if (file.finished) finished.push(file.id);
    }
    if (finished.length > 0) onEnd(finished);
  }

  // Ends the batch when it can, a gathering one after the quiet time.
  function check(batch) {
    if (!batch.kind) {
      if (batch.open === 0) end(batch);
    } else if (batch.open > 0 || !offersEnded) {
      stopQuietTime(batch);
    } else {
      batch.quiet ??= setTimeout(() => end(batch), quietMillis);
    }
  }

  function gather(kind, id) {
    if (files.has(id)) return;
    const batch = gathering.get(kind) ?? newBatch(kind);
    gathering.set(kind, batch);
    add(batch, id);
    check(batch);
  }

  return {
    /**
     * The files of one pull command of the running session. A file that is in a
     * batch stays there. A pull without a session is not for this: its files
     * are given to `resume` when they continue.
     *
     * @param {string[]} ids
     */
    pull(ids) {
      const batch = newBatch();
      for (const id of ids) {
        if (!files.has(id)) add(batch, id);
      }
    },

    /**
     * A file that automatic download pulls. A file that is in a batch stays
     * there.
     *
     * @param {string} id
     */
    collect(id) {
      gather("automatic", id);
    },

    /**
     * A file that was pulled before and continues without a command. To be
     * called before `offersEnd` of its link. A file that is in a batch stays
     * there, so only one from before this session, or from before another
     * device, joins the batch of the continued files.
     *
     * @param {string} id
     */
    resume(id) {
      gather("continued", id);
    },

    /**
     * The file is complete and waits to be saved.
     *
     * @param {string} id
     */
    finish(id) {
      const file = files.get(id);
      if (!file || file.finished) return;
      file.finished = true;
      file.batch.open--;
      check(file.batch);
    },

    /**
     * The file is not to be saved with its batch: it failed, was stopped,
     * declined or removed, or the user has saved it already.
     *
     * @param {string} id
     */
    leave(id) {
      const file = files.get(id);
      if (!file) return;
      files.delete(id);
      file.batch.files.delete(file);
      if (!file.finished) file.batch.open--;
      check(file.batch);
    },

    /**
     * A new item took the place of a listed one.
     *
     * @param {string} id
     * @param {string} next the id of the new item
     */
    replace(id, next) {
      const file = files.get(id);
      if (!file) return;
      files.delete(id);
      file.id = next;
      files.set(next, file);
    },

    /** The peer has sent `offersEnd`. */
    offersEnd() {
      offersEnded = true;
      gathering.forEach(check);
    },

    /** The link is lost, and the session goes on. */
    linkLost() {
      offersEnded = false;
      gathering.forEach(check);
    },

    /**
     * Every batch ends with what is finished: the session has ended, or a link
     * with another device has opened. In the second case, to be called before
     * anything else of that link.
     */
    sessionEnd() {
      offersEnded = false;
      const all = new Set(Array.from(files.values(), (file) => file.batch));
      for (const batch of gathering.values()) all.add(batch);
      all.forEach(end);
    },
  };
}

// Tells whether a name is a folder of one of the paths, which are sorted. The
// folders are not listed one by one: deep paths have too many.
function isFolder(paths, name) {
  const folder = `${name}/`;
  let low = 0;
  let high = paths.length;
  while (low < high) {
    const middle = (low + high) >> 1;
    if (paths[middle] < folder) low = middle + 1;
    else high = middle;
  }
  return low < paths.length && paths[low].startsWith(folder);
}

// The names inside a zip: a name that another entry or a folder has, without
// regard to case, gets the first free number, as freeName of names.js gives it.
// That one is asynchronous, and saving must not wait within a tap.
function entryNames(names) {
  const paths = names.map((name) => name.toLowerCase()).sort();
  const taken = new Set();
  // The last number given to each name, so equal names do not search again.
  const numbers = new Map();
  return names.map((name) => {
    let dot = name.lastIndexOf(".");
    if (dot <= name.lastIndexOf("/") + 1) dot = name.length;
    const key = name.toLowerCase();
    let number = numbers.get(key) ?? 0;
    let entry = name;
    let lower = key;
    while (taken.has(lower) || isFolder(paths, lower)) {
      number++;
      entry = `${name.slice(0, dot)} (${number})${name.slice(dot)}`;
      lower = entry.toLowerCase();
    }
    numbers.set(key, number);
    taken.add(lower);
    return entry;
  });
}

function zipName(names, date) {
  // Empty, or the first folder of the first name with its "/".
  const folder = names[0].slice(0, names[0].indexOf("/") + 1);
  if (folder && names.every((name) => name.startsWith(folder))) return `${folder.slice(0, -1)}.zip`;
  const two = (value) => String(value).padStart(2, "0");
  const day = `${date.getFullYear()}-${two(date.getMonth() + 1)}-${two(date.getDate())}`;
  return `Drop-${day}-${two(date.getHours())}${two(date.getMinutes())}.zip`;
}

/**
 * The names under which files are saved together: one file as itself, under the
 * last segment of its name, and several as one zip.
 *
 * @param {string[]} names cleaned names, at least one
 * @param {number} now milliseconds since 1970
 * @returns {{name: string, entries: string[] | null}} the name of the saved
 *   file, and the names inside the zip in the order of `names`, or null when
 *   the file is saved as itself
 */
export function saveNames(names, now) {
  if (names.length === 1) {
    return {name: names[0].slice(names[0].lastIndexOf("/") + 1), entries: null};
  }
  return {name: zipName(names, new Date(now)), entries: entryNames(names)};
}
