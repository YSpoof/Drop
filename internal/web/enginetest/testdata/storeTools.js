// Helpers for the tests of store.js, on the unit page and in the tabs that the
// Go tests open.
import {crc32Update} from "../js/crc32.js";
import {contentId, openStore} from "../js/store.js";

export const mib = 1 << 20;
export const hour = 3_600_000;

/** @returns {import("../js/receiver.js").Content} */
export const contentOf = (name, size) => ({
  deviceId: "d".repeat(32), name, size, mtime: 1_735_129_800_123, head: "e".repeat(64),
});

export function generator(seed) {
  let state = seed;
  return (n) => {
    state = (Math.imul(state, 1664525) + 1013904223) >>> 0;
    return (state >>> 8) % n;
  };
}

/** The bytes of a content, which follow from its name. */
export function bytesOf({name, size}) {
  const random = generator(crc32Update(0, new TextEncoder().encode(name)));
  const words = Uint32Array.from({length: Math.ceil(size / 4)}, () => random(1 << 24) * 251);
  return new Uint8Array(words.buffer, 0, size);
}

export function wait(milliseconds) {
  const {promise, resolve} = Promise.withResolvers();
  setTimeout(resolve, milliseconds);
  return promise;
}

/** Waits until check returns true, for what the end of another store causes. */
export async function until(check) {
  while (!(await check())) await wait(50);
}

/** Timers that run faster than the clock. */
export const fastTimers = (factor) => ({
  setTimeout: (run, milliseconds) => setTimeout(run, milliseconds / factor),
  clearTimeout: (timer) => clearTimeout(timer),
  setInterval: () => 0,
  clearInterval: () => {},
});

/** Writes the bytes from offset to end in pieces, as frames of the peer. */
export async function send(store, id, content, offset, end = content.size, piece = 256 << 10) {
  const bytes = bytesOf(content);
  const writes = [];
  for (let at = offset; at < end; at += piece) {
    // A frame has 4 bytes before its content.
    const frame = new Uint8Array(4 + Math.min(piece, end - at));
    frame.set(bytes.subarray(at, Math.min(at + piece, end)), 4);
    writes.push(store.write(id, frame.subarray(4)));
  }
  await Promise.all(writes);
}

/** Pulls a content like the receiver, and returns the offset it began with. */
export async function receive(store, id, content) {
  const {offset, done} = await store.open(id, content, () => {});
  if (done) throw new Error(`${content.name} is there already`);
  await send(store, id, content, offset);
  await store.finish(id);
  return offset;
}

export async function sameBytes(file, content) {
  const got = new Uint8Array(await file.arrayBuffer());
  const want = bytesOf(content);
  return got.length === want.length && want.every((byte, i) => byte === got[i]);
}

/** Fails unless the item has the right copy. */
export async function checkCopy(store, id, content) {
  const copy = store.file(id);
  if (!copy) throw new Error(`${id} has no copy`);
  if (!(await sameBytes(copy.file, content))) throw new Error(`${id} has wrong bytes`);
  if (copy.crc !== crc32Update(0, bytesOf(content))) throw new Error(`${id} has a wrong CRC-32`);
  if (contentId(copy.content) !== contentId(content)) throw new Error(`${id} has a wrong content`);
}

export async function folder() {
  const root = await navigator.storage.getDirectory();
  return root.getDirectoryHandle("received", {create: true});
}

export async function keyOf(content, number = 0) {
  const hash = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(contentId(content)));
  const key = Array.from(new Uint8Array(hash), (byte) => byte.toString(16).padStart(2, "0")).join("");
  return number > 0 ? `${key}-${number}` : key;
}

/** The files of the folder with their sizes, records without their spaces. */
export async function listFolder() {
  const found = {};
  for await (const [name, handle] of (await folder()).entries()) {
    const file = await handle.getFile();
    found[name] = name.endsWith(".json") ? (await file.text()).trim() : file.size;
  }
  return found;
}

export async function readRecord(content, number) {
  const handle = await (await folder()).getFileHandle(`${await keyOf(content, number)}.json`);
  return JSON.parse(await (await handle.getFile()).text());
}

/** Replaces a file of the folder, as a crash or another version could. */
export async function putFile(name, data) {
  const handle = await (await folder()).getFileHandle(name, {create: true});
  const stream = await handle.createWritable();
  await stream.write(data);
  await stream.close();
}

export async function changeRecord(content, changes, number) {
  const {check, ...record} = {...(await readRecord(content, number)), ...changes};
  await putFile(`${await keyOf(content, number)}.json`, JSON.stringify({...record, check: checkOf(record)}));
}

/** The CRC-32 of a record as it is written, without its check. */
export const checkOf = (record) => crc32Update(0, new TextEncoder().encode(JSON.stringify(record)));

/** Holds a file as a tab does that receives it, until the function is called. */
export async function lockFile(content, number) {
  const code = `onmessage = async ({data}) => {
    const root = await navigator.storage.getDirectory();
    const folder = await root.getDirectoryHandle("received", {create: true});
    const file = await folder.getFileHandle(data, {create: true});
    self.held = await file.createSyncAccessHandle();
    postMessage("locked");
  }`;
  const worker = new Worker(URL.createObjectURL(new Blob([code])));
  const locked = Promise.withResolvers();
  worker.onmessage = locked.resolve;
  worker.postMessage(`${await keyOf(content, number)}.data`);
  await locked.promise;
  return () => worker.terminate();
}

/** Removes everything that is stored. Stores have to be closed before. */
export async function removeAll() {
  const root = await navigator.storage.getDirectory();
  for (let tries = 0; ; tries++) {
    try {
      for await (const name of root.keys()) await root.removeEntry(name, {recursive: true});
      return;
    } catch (error) {
      // The handles of a closed worker are free a moment later.
      if (tries === 100) throw error;
      await wait(50);
    }
  }
}

/** Starts a store whose worker has the faults of storeFaults.js. */
export async function openFaulty(faults, config) {
  const {Worker} = globalThis;
  globalThis.Worker = class extends Worker {
    constructor(_, options) {
      super(new URL(`./storeFaults.js?${faults}`, import.meta.url), options);
    }
  };
  try {
    return await openStore(config);
  } finally {
    globalThis.Worker = Worker;
  }
}

/** Starts a store on a page without private storage. */
export async function openInMemory(config) {
  const own = Object.getOwnPropertyDescriptor(StorageManager.prototype, "getDirectory");
  StorageManager.prototype.getDirectory = () => Promise.reject(new DOMException("private", "SecurityError"));
  try {
    return await openStore(config);
  } finally {
    Object.defineProperty(StorageManager.prototype, "getDirectory", own);
  }
}

/**
 * Sets the next fault of the worker that openFaulty started, or none, and
 * returns the steps that the last one hit. `how` is "fail" for an error, "stop"
 * for a crash before the step, or "tear" for a crash in a write after `bytes`
 * bytes. Without `at` every step counts. It begins after `skip` steps and lasts
 * for `times`.
 *
 * @param {{how: string, at?: string, skip?: number, times?: number, bytes?: number}} [fault]
 * @returns {Promise<string[]>}
 */
export async function armFault(fault) {
  const channel = new BroadcastChannel("storeFaults");
  const {promise, resolve} = Promise.withResolvers();
  channel.onmessage = ({data}) => resolve(data.hits);
  channel.postMessage({fault: fault && {skip: 0, times: 1, ...fault}});
  const hits = await promise;
  channel.close();
  return hits;
}

/**
 * Replaces navigator.locks until `restore`. `lose` ends the held locks like
 * Safari when it suspends a page: with an AbortError, or without any sign.
 */
export function losableLocks() {
  const real = navigator.locks;
  const held = new Set();
  const locks = {
    async request(name, ...rest) {
      const run = rest.pop();
      const lost = Promise.withResolvers();
      let silent = false;
      const lose = (quiet) => {
        silent = quiet;
        lost.reject(new DOMException("the page is suspended", "AbortError"));
      };
      try {
        return await real.request(name, ...rest, (lock) => {
          if (lock) held.add(lose);
          return Promise.race([run(lock), lost.promise]);
        });
      } catch (error) {
        if (silent) await Promise.withResolvers().promise;
        throw error;
      } finally {
        held.delete(lose);
      }
    },
  };
  Object.defineProperty(navigator, "locks", {value: locks, configurable: true});
  return {
    lose: (quiet = false) => held.forEach((lose) => lose(quiet)),
    restore: () => delete navigator.locks,
  };
}
