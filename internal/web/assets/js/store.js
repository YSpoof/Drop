// The page side of the storage of received files. storeWorker.js does the work.

const persistLimit = 60_000;
const lockTries = 40;
const lockDelay = 250;
const cleanInterval = 10 * 60_000;

/** @type {number} The most bytes that a page keeps when it has to use memory. */
export const memoryLimit = 512 << 20;

/** @typedef {import("./receiver.js").Content} Content */

/**
 * The copy of a finished file.
 *
 * @typedef {object} StoredFile
 * @property {string} key equal for items that share one copy
 * @property {Content} content
 * @property {number} crc the CRC-32 of the file
 * @property {number} saved the time of the last save, 0 for never
 * @property {Blob} file the bytes, on disk unless `inMemory`
 */

/**
 * Why a store operation failed. `ended` means that `suspend` or `discard` came
 * before the end of `open`, the others are reasons of the message `fail`.
 *
 * @typedef {"space" | "write" | "size" | "inUse" | "ended"} StoreReason
 */

/** The error of all store operations. */
export class StoreError extends Error {
  /**
   * @param {StoreReason} reason
   * @param {string} message
   */
  constructor(reason, message) {
    super(message);
    this.name = "StoreError";
    this.reason = reason;
  }
}

/** @returns {string} 32 random hexadecimal characters */
export function randomId() {
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  return Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
}

/**
 * Returns a string that is equal for equal content.
 *
 * @param {Content} content
 * @returns {string}
 */
export function contentId({deviceId, name, size, mtime, head}) {
  return JSON.stringify([deviceId, name, size, mtime, head]);
}

/**
 * What the feed needs of the store beyond the part that the receiver uses.
 * Failures are a StoreError. The calls take effect in the order they were made,
 * but `write` and `finish` need an item whose `open` has answered.
 *
 * @typedef {object} StoreOfFeed
 * @property {boolean} inMemory whether the browser has no private storage
 * @property {(id: string) => StoredFile | undefined} file returns the copy of a
 *   finished item at once, or undefined when it has none any more
 * @property {() => Promise<{id: string, content: Content}[]>} listUnsaved
 *   returns the finished files of this page that were never saved, the oldest
 *   first, as items with new ids. All earlier items lose their copy. It is for
 *   the start and for `clear`.
 * @property {(ids: string[]) => Promise<void>} markSaved states that the copies
 *   of these items were handed to the browser now
 * @property {() => Promise<void>} clean deletes what is too old. It runs by
 *   itself at the start and every 10 minutes.
 * @property {() => void} close ends the store like the end of the page
 *
 * @typedef {import("./receiver.js").Store & StoreOfFeed} Store
 */

/**
 * Holds the lock that shows other tabs that this page is open, and returns the
 * function that ends it. Safari ends the lock when it suspends the page, so this
 * takes it again when that is reported or the page returns, and calls onRetaken.
 */
async function holdLock(name, onRetaken) {
  const taken = Promise.withResolvers();
  const end = Promise.withResolvers();
  const ended = new AbortController();
  let last;
  let wasHeld = false;

  function run() {
    if (wasHeld && !ended.signal.aborted) onRetaken();
    wasHeld = true;
    taken.resolve();
    return end.promise;
  }

  function request() {
    // Behind a lock that is still held, only the last request waits.
    last?.abort();
    const {signal} = (last = new AbortController());
    navigator.locks.request(name, {signal}, run).catch((error) => {
      taken.reject(error);
      if (wasHeld && !signal.aborted) setTimeout(() => signal.aborted || request(), lockDelay);
    });
  }

  request();
  await taken.promise;
  const {signal} = ended;
  addEventListener("pageshow", request, {signal});
  document.addEventListener("resume", request, {signal});
  document.addEventListener("visibilitychange", () => document.hidden || request(), {signal});
  return () => {
    ended.abort();
    last.abort();
    end.resolve();
  };
}

/** Sends operations to the worker and returns the function that does it. */
function connect(worker, now, onRemoved) {
  const calls = new Map();
  let last = 0;
  let broken;
  worker.onmessage = ({data: {call, value, error, removed}}) => {
    if (removed) {
      onRemoved(removed);
      return;
    }
    const answer = calls.get(call);
    calls.delete(call);
    if (error) answer.reject(new StoreError(error.reason, error.message));
    else answer.resolve(value);
  };
  worker.onerror = (event) => {
    broken = new StoreError("write", `storage worker: ${event.message ?? "not loaded"}`);
    for (const answer of calls.values()) answer.reject(broken);
    calls.clear();
  };
  return (op, args = {}, transfer = []) => {
    if (broken) return Promise.reject(broken);
    const answer = Promise.withResolvers();
    calls.set(++last, answer);
    worker.postMessage({call: last, op, args, time: now()}, transfer);
    return answer.promise;
  };
}

/**
 * Starts the storage worker, takes over the files of pages that are gone, and
 * deletes what is too old.
 *
 * @param {object} [config]
 * @param {(ids: string[]) => void} [config.onRemoved] receives the items whose
 *   copy was deleted for its age or for space, or belongs to another tab since
 *   the browser had ended the lock of this page
 * @param {() => number} [config.now] the clock, in milliseconds since 1970
 * @param {Pick<typeof globalThis,
 *   "setTimeout" | "clearTimeout" | "setInterval" | "clearInterval">} [config.timers]
 * @param {Pick<StorageManager, "estimate" | "persist">} [config.storage]
 * @returns {Promise<Store>}
 */
export async function openStore({
  onRemoved = () => {},
  now = Date.now,
  timers = globalThis,
  storage = navigator.storage,
} = {}) {
  const name = randomId();
  // The copies of the finished items, by id.
  const files = new Map();
  const worker = new Worker(new URL("./storeWorker.js", import.meta.url), {type: "module"});
  const call = connect(worker, now, (keys) => {
    const ids = [...files.keys()].filter((id) => keys.includes(files.get(id).key));
    for (const id of ids) files.delete(id);
    if (ids.length > 0) onRemoved(ids);
  });

  let release = () => {};
  let disk = true;
  try {
    await navigator.storage.getDirectory();
    release = await holdLock(name, () => void call("recheck").catch(() => {}));
  } catch {
    disk = false;
  }
  const started = await call("start", {name, disk, memoryLimit});
  const {inMemory} = started;
  // Without storage this page owns nothing that others could want.
  if (inMemory) release();

  // How many bytes were last seen, by contentId. What is not in here costs no
  // message to the worker.
  const held = new Map(started.held);
  // The bytes that opened items need and that are not reserved yet, by id.
  const needs = new Map();
  // The running calls of open, by id.
  const openings = new Map();
  let estimate;
  let asked;

  function delay(milliseconds) {
    const {promise, resolve} = Promise.withResolvers();
    timers.setTimeout(resolve, milliseconds);
    return promise;
  }

  async function persist() {
    const late = Promise.withResolvers();
    const timer = timers.setTimeout(late.resolve, persistLimit);
    await Promise.race([storage.persist().catch(() => {}), late.promise]);
    timers.clearTimeout(timer);
  }

  /** Asks for persistent storage when the estimate is lower than the needs. */
  async function askForSpace() {
    if (!asked) {
      // Thousands of items can be opened at once.
      estimate ??= storage.estimate().finally(() => (estimate = undefined));
      const {quota, usage} = await estimate.catch(() => ({}));
      const needed = [...needs.values()].reduce((sum, bytes) => sum + bytes, 0);
      if (!(quota - usage < needed)) return;
    }
    asked ??= persist();
    await asked;
  }

  function endOpening(id) {
    openings.get(id)?.abort();
    needs.delete(id);
  }

  /** Keeps the copy that came with an answer. */
  function keep(id, {file, ...answer}) {
    if (file) files.set(id, file);
    return {...answer, done: file !== undefined};
  }

  async function open(id, content, onWait) {
    const key = contentId(content);
    if (!held.has(key)) held.set(key, 0);
    const opening = new AbortController();
    const check = () => {
      if (opening.signal.aborted) throw new StoreError("ended", `item ${id} was ended`);
    };
    openings.set(id, opening);
    try {
      if (!inMemory) {
        needs.set(id, content.size - held.get(key));
        await askForSpace();
        check();
      }
      for (let tries = 0; ; tries++) {
        try {
          const opened = await call("open", {id, content});
          held.set(key, opened.offset);
          // With bytes the file is open, and its space reserved.
          if (opened.file || opened.offset > 0) needs.delete(id);
          return keep(id, opened);
        } catch (error) {
          check();
          if (error.reason !== "inUse" || tries === lockTries) throw error;
        }
        if (tries === 0) onWait();
        await delay(lockDelay);
        check();
      }
    } catch (error) {
      if (!opening.signal.aborted) needs.delete(id);
      throw error;
    } finally {
      if (openings.get(id) === opening) openings.delete(id);
    }
  }

  const cleaning = timers.setInterval(() => void call("clean").catch(() => {}), cleanInterval);

  return {
    inMemory,
    open,
    async find(id, content) {
      if (!held.has(contentId(content))) return {held: 0, done: false};
      return keep(id, await call("find", {id, content}));
    },
    async write(id, bytes) {
      await call("write", {id, bytes}, [bytes.buffer]);
      needs.delete(id);
    },
    async finish(id) {
      keep(id, {file: await call("finish", {id})});
      needs.delete(id);
    },
    suspend(id) {
      endOpening(id);
      void call("suspend", {id}).catch(() => {});
    },
    discard(id, content) {
      endOpening(id);
      files.delete(id);
      // An answer that was on its way can have brought the copy again.
      void call("discard", {id, content}).then(() => files.delete(id), () => {});
    },
    checkpoint: () => void call("checkpoint").catch(() => {}),
    file: (id) => files.get(id),
    async listUnsaved() {
      const list = await call("unsaved");
      files.clear();
      for (const [id, file] of list) files.set(id, file);
      return list.map(([id, {content}]) => ({id, content}));
    },
    async markSaved(ids) {
      for (const id of ids) if (files.has(id)) files.get(id).saved = now();
      await call("markSaved", {ids});
    },
    clean: () => call("clean"),
    close() {
      timers.clearInterval(cleaning);
      worker.terminate();
      release();
    },
  };
}
