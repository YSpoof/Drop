// The storage worker with faults, for the tests of store.js. The address names
// those that last:
//   shortAt=n    a data file takes no byte behind position n, without an error
//   shortTest    the file that tests the storage takes no byte
//   noFiles      no file can be opened
//   noKeys       the folder cannot be listed
//   quota=n      all data files together take at most n bytes
//   full=name    the name of the error when they would take more
//   safari       an open file takes as much of the quota as in Safari
//   log          every step on a file is sent to the BroadcastChannel "storeLog"
//   stop=n       the worker dies before step n, counted from 0
//
// armFault of storeTools.js sets a fault at a named step: "write data", "flush
// record", "truncate data", "remove record" and so on.
import "../js/storeWorker.js";

const params = new URL(import.meta.url).searchParams;
const shortAt = Number(params.get("shortAt") ?? Infinity);
const quota = Number(params.get("quota") ?? Infinity);
const log = params.has("log") ? new BroadcastChannel("storeLog") : undefined;
const names = new WeakMap(); // of the open files, by handle
const taken = new Map(); // what the data files take of the quota, by name
const mib = 1 << 20;

let fault = params.has("stop") ? {how: "stop", skip: Number(params.get("stop")), times: 1} : undefined;
let hits = [];
let dead = false;

const channel = new BroadcastChannel("storeFaults");
channel.onmessage = ({data}) => {
  if (data.answer) return;
  channel.postMessage({answer: true, hits});
  fault = data.fault;
  hits = [];
};

const kindOf = (name) => (name.endsWith(".json") ? "record" : "data");
const broken = (what) => new DOMException(what, "UnknownError");

/** Runs before each step. Returns how many bytes a torn write still takes. */
function step(op, name, detail) {
  const what = `${op} ${kindOf(name)}`;
  if (dead) throw broken("the worker is dead");
  if (op !== "read") log?.postMessage(detail === undefined ? what : `${what} ${detail}`);
  const here = fault && (fault.at ? fault.at === what : op !== "read");
  if (!here || fault.skip-- > 0) return Infinity;
  const {how, bytes} = fault;
  if (--fault.times === 0) fault = undefined;
  hits.push(what);
  if (how !== "fail") dead = true;
  if (how === "tear") return bytes;
  throw broken(what);
}

// Safari doubles up to 256 MiB, and always takes more than was asked for.
function takenBy(size) {
  if (!params.has("safari")) return size;
  return size < mib ? mib : 2 ** (Math.floor(Math.log2(size)) + 1);
}

function charge(name, bytes) {
  const others = [...taken].reduce((sum, [other, size]) => (other === name ? sum : sum + size), 0);
  if (others + bytes > quota) throw new DOMException("full", params.get("full") ?? "QuotaExceededError");
  taken.set(name, bytes);
}

const folder = FileSystemDirectoryHandle.prototype;
const {getFileHandle, removeEntry} = folder;
Object.assign(folder, {
  async getFileHandle(name, options) {
    if (dead) throw broken("the worker is dead");
    return getFileHandle.call(this, name, options);
  },
  async removeEntry(name) {
    step("remove", name);
    await removeEntry.call(this, name);
    taken.delete(name);
  },
});
if (params.has("noKeys")) {
  folder.keys = () => {
    throw broken("no keys");
  };
}

const {createSyncAccessHandle} = FileSystemFileHandle.prototype;
FileSystemFileHandle.prototype.createSyncAccessHandle = async function () {
  if (dead || params.has("noFiles")) throw broken("no files");
  const handle = await createSyncAccessHandle.call(this);
  names.set(handle, this.name);
  return handle;
};

const file = FileSystemSyncAccessHandle.prototype;
const {read, write, flush, truncate, close, getSize} = file;
Object.assign(file, {
  read(...args) {
    step("read", names.get(this));
    return read.apply(this, args);
  },
  write(bytes, options) {
    const name = names.get(this);
    const torn = step("write", name);
    let room = Infinity;
    if (name.endsWith(".data")) room = Math.max(0, shortAt - options.at);
    if (name.startsWith("test-") && params.has("shortTest")) room = 0;
    const count = write.call(this, bytes.subarray(0, Math.min(torn, room)), options);
    if (dead) throw broken("torn");
    return count;
  },
  flush() {
    step("flush", names.get(this));
    flush.call(this);
  },
  truncate(size) {
    const name = names.get(this);
    step("truncate", name, size);
    if (name.endsWith(".data") && size > getSize.call(this)) charge(name, takenBy(size));
    truncate.call(this, size);
  },
  close() {
    // A dead worker keeps its files until the browser ends it.
    if (dead) return;
    const name = names.get(this);
    try {
      if (taken.has(name)) taken.set(name, getSize.call(this));
    } catch {
      // It is closed already.
    }
    close.call(this);
  },
});
