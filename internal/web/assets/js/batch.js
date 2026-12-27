// The files of one pull as one download: a single file as itself, several as one
// zip that is written while they arrive.

import {createZip, zipLength} from "./zipStream.js";

const quietMillis = 1000;
const mime = "application/octet-stream";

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
 * @property {string} state `done` when the browser took the whole download, and
 *   otherwise `available`, or for the files that ended it what `abort` was given.
 *   A file with wrong content is `failed` without a call of `abort`
 * @property {string} [reason] `interrupted` or `refused` for an `available` file
 *   that did not end the download itself
 * @property {boolean} begun whether the download was opened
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

// One download, from its pull to its end. It is opened with the first content.
function createDownload({files, open, now, onOver}) {
  const {name, size, entries} = planDownload(files, now);
  const zip = entries && createZip(entries);
  // What the sink has not taken. It begins with the header of the first entry.
  const queue = zip ? [{pieces: [zip.next()], answer() {}}] : [];
  let sink = null;
  let feeding = false;
  let begun = false;
  let over = false;
  let current = 0; // the file whose content is next
  let arrived = 0; // its bytes
  let overtaken = false; // content of a later file came first
  let finishing = null; // the last step, which nothing cancels

  function end(outcomeOf) {
    over = true;
    for (const {answer} of queue.splice(0)) answer(false);
    onOver(files.map(({id}) => ({id, ...outcomeOf(id), begun})));
    finishing?.resolve();
  }

  function abort(ids, state, reason) {
    if (over || finishing) return;
    sink?.abort();
    const own = {state, ...(reason && {reason})};
    end((id) => (ids.has(id) ? own : {state: "available", reason: "interrupted"}));
  }

  // One piece after the other, so what the sink has no room for stays in the page.
  async function feed() {
    if (feeding) return;
    feeding = true;
    let outcome = null;
    try {
      sink ??= await open({name, size, mime});
      if (over) sink.abort();
      while (queue.length > 0) {
        const {pieces, answer} = queue[0];
        for (const piece of pieces) await sink.write(piece);
        if (over) return;
        queue.shift();
        answer(true);
      }
      if (finishing) {
        await sink.end();
        outcome = {state: "done"};
      }
    } catch (error) {
      outcome = {state: "available", reason: error?.reason === "refused" ? "refused" : "interrupted"};
    }
    feeding = false;
    if (outcome && !over) end(() => outcome);
  }

  function hand(pieces, answer = () => {}) {
    begun = true;
    queue.push({pieces, answer});
    void feed();
  }

  // Whether the content of a file is the next one. When the sender fails a file,
  // content of later ones can come before the message: it is dropped, and the
  // message ends the download. A file that goes on after that is an error.
  function isNext(index) {
    if (over || finishing) return false;
    if (index > current) overtaken = true;
    if (index !== current) return false;
    if (overtaken) fail("protocol");
    return !overtaken;
  }

  const fail = (reason) => abort(new Set([files[current].id]), "failed", reason);

  return {
    abort,
    finishing: () => finishing?.promise,

    write(index, chunk) {
      if (!isNext(index)) return Promise.resolve(false);
      if (arrived + chunk.length > files[index].size) {
        fail("size");
        return Promise.resolve(false);
      }
      arrived += chunk.length;
      const {promise, resolve} = Promise.withResolvers();
      hand(zip ? zip.content(chunk) : [chunk], resolve);
      return promise;
    },

    end(index) {
      if (!isNext(index)) return;
      if (arrived !== files[index].size) {
        fail("size");
        return;
      }
      current++;
      arrived = 0;
      const isLast = current === files.length;
      if (isLast) finishing = Promise.withResolvers();
      hand(zip ? [zip.endEntry(), isLast ? zip.finish() : zip.next()] : []);
    },
  };
}

/**
 * Receives the files of each pull as one download. A download ends as a whole:
 * all its files are done when the browser took the last byte, and none when
 * anything ends it earlier. From the end of its last file on, nothing but the
 * browser does.
 *
 * @param {object} config
 * @param {(file: {name: string, size: number, mime: string}) => Promise<object>} config.open
 *   begins a download, as `open` of createDownloads
 * @param {() => number} config.now the time in milliseconds since 1970
 * @param {(outcomes: Outcome[]) => void} config.onEnd receives the files of a
 *   download that is over, in the order of their pull, also within a call of
 *   `write`, `end` or `abort`. They can be pulled again at once
 */
export function createPulls({open, now, onEnd}) {
  const running = new Map(); // the download and the place in it of each file, by id

  function abort(ids, state, reason) {
    const causes = new Set(ids);
    const downloads = new Set(ids.map((id) => running.get(id)?.download));
    for (const download of downloads) download?.abort(causes, state, reason);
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
      const onOver = (outcomes) => {
        for (const id of ids) running.delete(id);
        onEnd(outcomes);
      };
      const download = createDownload({files: [...fresh.values()], open, now: now(), onOver});
      ids.forEach((id, index) => running.set(id, {download, index}));
      return ids;
    },

    /**
     * Takes the next content of a file. It must not change afterwards.
     *
     * @param {string} id
     * @param {Uint8Array} chunk
     * @returns {Promise<boolean>} fulfilled when the content counts for `credit`:
     *   with true when the download took it, with false when it was dropped. It
     *   never rejects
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
     * Ends the downloads of files, unless they are in their last step. These
     * files get the given outcome, and the others are interrupted.
     *
     * @param {string[]} ids
     * @param {string} state such as `failed`, or `available` for a stop
     * @param {string} [reason]
     */
    abort,

    /**
     * Ends every download that is not in its last step: the link is lost, or with
     * other values the session has ended.
     *
     * @param {string} [state]
     * @param {string} [reason]
     */
    abortAll(state = "available", reason = "interrupted") {
      abort([...running.keys()], state, reason);
    },

    /**
     * The last step of the download of a file: everything has arrived, and the
     * browser has not taken all of it yet.
     *
     * @param {string} id
     * @returns {Promise<void> | undefined} fulfilled after `onEnd`, undefined when
     *   this step has not begun
     */
    finishing: (id) => running.get(id)?.download.finishing(),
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
