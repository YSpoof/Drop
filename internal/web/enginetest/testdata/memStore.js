// A Store of receiver.js in memory, which works through its calls in order, as
// the storage worker does. It can be slow, full, locked or fail at a byte.

import {track, turn} from "./memLink.js";

const identityOf = ({deviceId, name, size, mtime, head}) => JSON.stringify([deviceId, name, size, mtime, head]);
const problem = (reason) => Object.assign(new Error(reason), {reason});

/** Joins pieces of content. */
export function join(chunks) {
  const bytes = new Uint8Array(chunks.reduce((sum, chunk) => sum + chunk.length, 0));
  let at = 0;
  for (const chunk of chunks) {
    bytes.set(chunk, at);
    at += chunk.length;
  }
  return bytes;
}

export class MemStore {
  /** @type {{identity: string, content: object, chunks: Uint8Array[], stored: number, durable: number,
   *   done: boolean, open: string | null, error: Error | null, owners: Set<string>}[]} */
  files = [];
  /** Offered name -> {at: byte, reason} for write, or {finish: reason}. */
  failures = new Map();
  /** Offered names that another page has locked. */
  locked = new Set();
  /** Milliseconds that each write takes. */
  delay = () => 0;
  /** Names that were finished while a finished copy was there. */
  twice = [];
  /** The most bytes that waited for their write. */
  mostWaiting = 0;
  /** The most calls that waited at the same time. */
  mostCalls = 0;
  /** The most unfinished files with bytes that were open at the same time. */
  mostOpen = 0;
  /** The number of writes, and of lookups that were not answered at once. */
  writes = 0;
  finds = 0;
  #waiting = 0;
  #clock;
  #held = new Set();
  #opens = new Map(); // id -> the call of open that may still wait
  #queue = [];
  #running = false;

  constructor(clock) {
    this.#clock = clock;
  }

  /** Keeps back a kind of call, and with it every later one. */
  hold(kind) {
    this.#held.add(kind);
  }

  release(kind) {
    this.#held.delete(kind);
    this.#run();
  }

  /** The page is gone: only durable bytes and finished files stay. */
  crash() {
    this.#queue = [];
    this.#held.clear();
    this.#waiting = 0;
    this.files = this.files.filter((file) => file.done || file.durable > 0);
    for (const file of this.files) {
      if (file.done) continue;
      file.chunks = [join(file.chunks).slice(0, file.durable)];
      file.stored = file.durable;
      file.open = null;
      file.error = null;
    }
  }

  /** Puts bytes of a content into the store, as if from an earlier run. */
  put(content, bytes) {
    const done = bytes.length === content.size;
    const file = this.#add(content, null);
    Object.assign(file, {chunks: [bytes], stored: bytes.length, durable: bytes.length, done});
    return file;
  }

  /** The content of the finished file of an item, or undefined. */
  finished(id) {
    const file = this.files.find(({done, owners}) => done && owners.has(id));
    return file && join(file.chunks);
  }

  find(id, content) {
    return this.#call("find", () => {
      this.finds++;
      if (this.#own(id, content)) return {held: content.size, done: true};
      const held = this.#partials(content).map(({durable}) => durable);
      return {held: Math.max(0, ...held), done: false};
    });
  }

  open(id, content, onWait) {
    const opened = Promise.withResolvers();
    const waiting = {cancelled: false};
    const identity = identityOf(content);
    const unknown = !this.files.some((file) => file.identity === identity) && !this.locked.has(content.name);
    // As with the index of the page, only a known content needs the worker.
    if (unknown && !this.#held.has("open")) opened.resolve({offset: 0, done: false});
    const attempt = (left) => {
      if (waiting.cancelled) return undefined;
      if (this.locked.has(content.name)) {
        if (left === 0) return opened.reject(problem("inUse"));
        if (left === 40) onWait();
        return this.#clock.timers.setTimeout(() => attempt(left - 1), 250);
      }
      if (this.#own(id, content)) return opened.resolve({offset: 0, done: true});
      const file = this.#partials(content).find(({stored}) => stored > 0) ?? this.#add(content, id);
      file.open = id;
      this.#countOpen();
      return opened.resolve({offset: file.durable, done: false});
    };
    this.#call("open", () => {
      this.#opens.set(id, waiting);
      attempt(40);
    });
    return opened.promise;
  }

  write(id, bytes) {
    this.#waiting += bytes.length;
    this.mostWaiting = Math.max(this.mostWaiting, this.#waiting);
    return this.#call("write", () => {
      this.#waiting -= bytes.length;
      this.writes++;
      const file = this.#opened(id);
      const failure = this.failures.get(file.content.name);
      if (file.stored + bytes.length > (failure?.at ?? Infinity)) file.error ??= problem(failure.reason);
      if (file.error) throw file.error;
      file.chunks.push(bytes);
      file.stored += bytes.length;
      this.#countOpen();
      if (file.stored > file.content.size) throw new Error("the receiver stored too much");
    });
  }

  finish(id) {
    return this.#call("finish", () => {
      const file = this.#opened(id);
      const {content, identity} = file;
      if (file.error) throw file.error;
      const reason = this.failures.get(content.name)?.finish;
      if (reason) throw problem(reason);
      if (file.stored !== content.size) throw new Error("finished too early");
      if (this.files.some((other) => other.done && other.identity === identity)) this.twice.push(content.name);
      Object.assign(file, {done: true, open: null});
      file.owners.add(id);
    });
  }

  suspend(id) {
    this.#call("suspend", () => {
      this.#cancel(id);
      const file = this.files.find(({open}) => open === id);
      if (file) Object.assign(file, {open: null, error: null, durable: file.stored});
    });
  }

  discard(id, content) {
    this.#call("discard", () => {
      this.#cancel(id);
      const own = this.files.find(({open, owners}) => open === id || owners.has(id));
      // As in the worker, an open item without bytes has no file yet.
      const hasFile = own && (own.done || own.stored > 0);
      if (!hasFile) this.files = this.files.filter((other) => other !== own);
      const file = hasFile ? own : this.#partials(content)[0];
      file?.owners.delete(id);
      if (file?.owners.size === 0) this.files = this.files.filter((other) => other !== file);
    });
  }

  checkpoint() {
    this.#call("checkpoint", () => {
      for (const file of this.files) file.durable = file.stored;
    });
  }

  #countOpen() {
    const open = this.files.filter((file) => file.open !== null && file.stored > 0);
    this.mostOpen = Math.max(this.mostOpen, open.length);
  }

  #cancel(id) {
    const waiting = this.#opens.get(id);
    if (waiting) waiting.cancelled = true;
  }

  #add(content, open) {
    const identity = identityOf(content);
    const file = {
      identity, content, chunks: [], stored: 0, durable: 0, done: false, open, error: null, owners: new Set(),
    };
    this.files.push(file);
    return file;
  }

  #partials(content) {
    const identity = identityOf(content);
    return this.files.filter((file) => file.identity === identity && !file.done && file.open === null);
  }

  // Makes the finished file of a content belong to an item too.
  #own(id, content) {
    const identity = identityOf(content);
    const file = this.files.find((other) => other.done && other.identity === identity);
    file?.owners.add(id);
    return file !== undefined;
  }

  #opened(id) {
    const file = this.files.find(({open}) => open === id);
    if (!file) throw new Error(`item ${id} is not open`);
    return file;
  }

  #call(kind, run) {
    const {promise, resolve, reject} = Promise.withResolvers();
    this.#queue.push({kind, run, resolve, reject});
    this.mostCalls = Math.max(this.mostCalls, this.#queue.length);
    this.#run();
    return promise;
  }

  async #run() {
    if (this.#running) return;
    this.#running = true;
    while (this.#queue.length > 0 && !this.#held.has(this.#queue[0].kind)) {
      const [call] = this.#queue;
      const delay = call.kind === "write" ? this.delay() : 0;
      if (delay > 0) await this.#clock.wait(delay);
      else await track(turn());
      if (this.#queue[0] !== call) continue; // crashed
      if (this.#held.has(call.kind)) break;
      this.#queue.shift();
      try {
        call.resolve(call.run());
      } catch (error) {
        call.reject(error);
      }
    }
    this.#running = false;
  }
}
