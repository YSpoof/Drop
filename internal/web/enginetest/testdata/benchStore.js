// The measurements of store.js for bench_test.go. Each writes like the receiver
// and returns how many seconds it took.
import {openStore} from "../js/store.js";
import {frameHeaderSize, maxFrameSize, windowSize} from "../js/wire.js";
import {contentOf} from "./storeTools.js";

const frameContent = maxFrameSize - frameHeaderSize;
// The writes that the send window lets the receiver have without an answer.
const writesAtOnce = Math.ceil(windowSize / frameContent);

async function open() {
  const store = await openStore();
  if (store.inMemory) throw new Error("the page has no private storage");
  return store;
}

/** Random bytes, so that no file system can compress them. */
function randomBytes(size) {
  const bytes = new Uint8Array(size);
  for (let at = 0; at < size; at += 65_536) crypto.getRandomValues(bytes.subarray(at, at + 65_536));
  return bytes;
}

/** Writes size bytes as the frames that hold them, which the store takes over. */
async function write(store, id, pattern, size) {
  const writes = [];
  for (let at = 0; at < size; at += frameContent) {
    const frame = new Uint8Array(frameHeaderSize + Math.min(frameContent, size - at));
    frame.set(pattern.subarray(0, frame.length - frameHeaderSize), frameHeaderSize);
    writes.push(store.write(id, frame.subarray(frameHeaderSize)));
    if (writes.length === writesAtOnce) await writes.shift();
  }
  await Promise.all(writes);
}

/** Opens, writes and finishes the files one after the other. */
async function receive(files, size) {
  const store = await open();
  const pattern = randomBytes(Math.min(frameContent, size));
  const start = performance.now();
  for (let i = 0; i < files; i++) {
    const id = `item${i}`;
    await store.open(id, contentOf(`bench/${i}`, size), () => {});
    await write(store, id, pattern, size);
    await store.finish(id);
  }
  const seconds = (performance.now() - start) / 1000;
  for (let i = 0; i < files; i++) {
    const stored = store.file(`item${i}`)?.file.size;
    if (stored !== size) throw new Error(`file ${i} has ${stored} bytes, want ${size}`);
  }
  store.close();
  return seconds;
}

export const smallFiles = (files) => receive(files, 1024);

export const largeFile = (mib) => receive(1, mib * 2 ** 20);
