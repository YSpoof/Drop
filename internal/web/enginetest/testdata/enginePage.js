// The page of the end-to-end tests: a feed of the real modules under the real service
// worker, which also counts the received content.
import {createLink} from "../js/link.js";
import {frameHeaderSize} from "../js/wire.js";
import {feed, seen, start} from "./feedTab.js";

export * from "./feedTab.js";

const chunkSize = 1 << 20;
const cipherBlock = 16;

/** The bytes of content that arrived since the start of the page. */
export const content = {arrived: 0};

/** How the page sends. A benchmark changes it before its peer pulls. */
export const sending = {framesPerRead: 1};

function countingLink(config) {
  const link = createLink(config);
  const listen = (handlers) => link.listen({
    ...handlers,
    frame(data) {
      content.arrived += Math.max(0, data.byteLength - frameHeaderSize);
      handlers.frame(data);
    },
  });
  return Object.create(link, {listen: {value: listen}, framesPerRead: {get: () => sending.framesPerRead}});
}

// Waits until the service worker of the web app controls the page.
async function useWorker() {
  const {serviceWorker} = navigator;
  const controlled = Promise.withResolvers();
  serviceWorker.addEventListener("controllerchange", controlled.resolve, {once: true});
  void serviceWorker.register("/worker/serviceWorker.js", {type: "module", scope: "/", updateViaCache: "none"});
  if (!serviceWorker.controller) await controlled.promise;
}

/**
 * Starts the feed of this page. With "?withoutWorker" it has no service worker.
 *
 * @param {object} [parts] as in the configuration of the feed
 */
export async function startEngine(parts) {
  if (!new URLSearchParams(location.search).has("withoutWorker")) await useWorker();
  start({defaultName: "Browser", parts: {createLink: countingLink, ...parts}});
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
 *   text: string, state: string, reason: string, again: boolean}>}
 */
export function items() {
  const listed = new Map();
  for (const {type, id, kind, name = "", size = 0, text = "", state, reason = "", again = false, replaces} of seen) {
    switch (type) {
      case "reset":
        listed.clear();
        break;
      case "ownItem":
        listed.set(id, {own: true, kind, name, size, text, state: "offered", reason: "", again});
        break;
      case "offerReceived":
        listed.delete(replaces);
        listed.set(id, {own: false, kind, name, size, text, state: "available", reason: "", again});
        break;
      case "ownState":
      case "receivedState":
        Object.assign(listed.get(id), {state, reason, again});
        break;
      case "ownItemRemoved":
      case "offerRemoved":
        listed.delete(id);
        break;
    }
  }
  return Object.fromEntries(listed);
}

const joined = (...words) => words.filter(Boolean).join(" ");

/** The state of the last listed item with this name, with its reason. */
export function stateOf(name) {
  const item = Object.values(items()).findLast((listed) => listed.name === name);
  return item && joined(item.state, item.reason);
}

/** The states of a received item, "removed" when the offer has left the list. */
export const history = (id) => seen
  .filter((event) => event.id === id && ["receivedState", "offerRemoved"].includes(event.type))
  .map(({state = "removed", reason, again}) => joined(state, reason, again && "again"));

/** What a failed test logs about the connections. enginePageLoss.js knows them. */
export const describeLinks = () => [];
