// The page of the end-to-end tests: a feed of the real modules, which also counts
// the received content on its way to the storage.
import {createLink} from "../js/link.js";
import {openStore} from "../js/store.js";
import {frameHeaderSize} from "../js/wire.js";
import {feed, seen, start} from "./feedTab.js";

export * from "./feedTab.js";

const chunkSize = 1 << 20;
const cipherBlock = 16;

/**
 * Bytes of received content since the start of the page. What arrived and was not
 * handed over is held by the page, what was handed over and is not stored by the
 * storage worker. Content that the engine drops, as after a stop, stays in
 * `arrived` alone.
 */
export const content = {arrived: 0, handedOver: 0, stored: 0, mostInPage: 0, mostInWorker: 0, mostHeld: 0};

/** How the page sends. A benchmark changes it before its peer pulls. */
export const sending = {framesPerRead: 1};

function count(field, bytes) {
  content[field] += bytes;
  const {arrived, handedOver, stored} = content;
  content.mostInPage = Math.max(content.mostInPage, arrived - handedOver);
  content.mostInWorker = Math.max(content.mostInWorker, handedOver - stored);
  content.mostHeld = Math.max(content.mostHeld, arrived - stored);
}

function countingLink(config) {
  const link = createLink(config);
  const listen = (handlers) => link.listen({
    ...handlers,
    frame(data) {
      count("arrived", Math.max(0, data.byteLength - frameHeaderSize));
      handlers.frame(data);
    },
  });
  return Object.create(link, {listen: {value: listen}, framesPerRead: {get: () => sending.framesPerRead}});
}

async function countingStore(config) {
  const store = await openStore(config);
  return {
    ...store,
    async write(id, bytes) {
      const size = bytes.length; // the worker takes over the memory
      count("handedOver", size);
      await store.write(id, bytes);
      count("stored", size);
    },
  };
}

/** Starts the feed of this page. */
export function startEngine() {
  start({defaultName: "Browser", parts: {createLink: countingLink, openStore: countingStore}});
}

/**
 * Makes a file on the disk with the bytes that testContent of the Go tests gives
 * for the same seed, one piece at a time, and adds it. A file that is there
 * already is added again unchanged, also after a reload.
 *
 * @param {string} name without "/"
 * @param {number} size
 * @param {number} seed
 */
export async function addGenerated(name, size, seed) {
  const root = await navigator.storage.getDirectory();
  // Next to the folder of the engine.
  const folder = await root.getDirectoryHandle("sources", {create: true});
  const handle = await folder.getFileHandle(name, {create: true});
  if ((await handle.getFile()).size !== size) await generate(handle, size, seed);
  feed.addFiles([await handle.getFile()]);
}

async function generate(handle, size, seed) {
  const bytes = new Uint8Array(cipherBlock);
  new DataView(bytes.buffer).setUint32(0, seed);
  const key = await crypto.subtle.importKey("raw", bytes, "AES-CTR", false, ["encrypt"]);
  const zeros = new Uint8Array(chunkSize);
  const writable = await handle.createWritable();
  for (let from = 0; from < size; from += chunkSize) {
    const counter = new Uint8Array(cipherBlock);
    new DataView(counter.buffer).setBigUint64(8, BigInt(from / cipherBlock));
    const chunk = zeros.subarray(0, Math.min(chunkSize, size - from));
    await writable.write(await crypto.subtle.encrypt({name: "AES-CTR", counter, length: 64}, key, chunk));
  }
  await writable.close();
}

/**
 * The listed items by id, with their last state.
 *
 * @returns {Record<string, {own: boolean, kind: string, name: string, size: number,
 *   text: string, state: string, reason: string}>}
 */
export function items() {
  const listed = new Map();
  for (const {type, id, kind, name = "", size = 0, text = "", state, reason = "", replaces} of seen) {
    switch (type) {
      case "reset":
        listed.clear();
        break;
      case "ownItem":
        listed.set(id, {own: true, kind, name, size, text, state: "offered", reason: ""});
        break;
      case "offerReceived":
        listed.delete(replaces);
        listed.set(id, {own: false, kind, name, size, text, state: "available", reason: ""});
        break;
      case "ownState":
      case "receivedState":
        Object.assign(listed.get(id), {state, reason});
        break;
      case "ownItemRemoved":
      case "offerRemoved":
        listed.delete(id);
        break;
    }
  }
  return Object.fromEntries(listed);
}
