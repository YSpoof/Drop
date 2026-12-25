// Which received files are saved together, and under which names.

const quietMillis = 1000;

/**
 * @typedef {object} Timers
 * @property {(run: () => void, milliseconds: number) => unknown} setTimeout
 * @property {(timer: unknown) => void} clearTimeout
 */

/**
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
