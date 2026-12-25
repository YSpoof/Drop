// The storage worker: keeps received files in the private storage of the site,
// or in memory where the browser offers none. store.js is its only user.
//
// A file is a pair of storeFiles.js. Its record tells how many bytes of the data
// were flushed, and only this count is a resume point. The exclusive handle on
// the pair is the lock between tabs, for a finished file it is the Web Lock of
// its page.
import {crc32Update} from "./crc32.js";
import {contentId, randomId} from "./store.js";
import {
  isFull, isLocked, isMissing, PairFolder, readRecord, ReasonError, unlock, withReason, writeRecord,
} from "./storeFiles.js";
import {MemoryFolder} from "./storeMemory.js";

const checkpointSize = 64 << 20;
const pageLockLimit = 1000;
const lockTries = 20;
const lockDelay = 50;
const quotaStep = 128 << 20;
const minutes = 60_000;
const readingAge = 10 * minutes;
const savedAge = 60 * minutes;
const unsavedAge = 7 * 24 * 60 * minutes;

/** @type {PairFolder} */
let folder;
let inMemory = false;
// The random name of this page, which is also the name of its Web Lock.
let page = "";
// The time of the page at the running operation.
let now = 0;
// The items between open and finish, suspend or discard, by id.
const items = new Map();
// The key of the finished file that an item shows, by id. Items can share one.
// It is null when the file is gone, so that the item is not taken for one that
// was never finished.
const shown = new Map();
// The ids in shown until the last list of unsaved files. A discard from before
// the page had this list can still come for them. Each list replaces them.
let earlier = new Set();
// The last record seen of each pair by key, undefined when it was unreadable.
let known = new Map();
// The pages that held their lock for the whole limit.
const openPages = new Set();

function saveRecord(key, json, record) {
  writeRecord(json, record);
  known.set(key, record);
}

/** Takes a file from the items that show it. */
function hide(key) {
  for (const [id, other] of shown) {
    if (other === key) shown.set(id, null);
  }
}

/** Deletes a locked pair. */
async function removePair(key, pair) {
  known.delete(key);
  hide(key);
  await folder.remove(key, pair);
}

/**
 * Locks a pair and deletes it when mayGo accepts the record it then has.
 * Otherwise it hands the pair to keep. Returns whether the pair is gone.
 */
async function removeIf(key, mayGo, {create = false, keep = () => {}} = {}) {
  const pair = await folder.lock(key, create);
  if (!pair) {
    known.delete(key);
    hide(key);
    return true;
  }
  try {
    if (mayGo(pair.record)) {
      await removePair(key, pair);
      return true;
    }
    known.set(key, pair.record);
    keep(pair);
    return false;
  } finally {
    unlock(pair);
  }
}

function delay(milliseconds) {
  const {promise, resolve} = Promise.withResolvers();
  setTimeout(resolve, milliseconds);
  return promise;
}

const isUsed = (key) => [...items.values()].some((item) => item.files && item.key === key);

// Finished files

/**
 * Changes the record of a finished file of the given page and returns the new
 * one, or undefined when the file is not there or not of this page any more.
 */
async function changeFinished(key, owner, changes) {
  for (let tries = 1; ; tries++) {
    let json;
    try {
      json = await folder.openRecord(key);
      const record = readRecord(json);
      if (!record?.done || record.page !== owner) return undefined;
      const changed = {...record, ...changes};
      saveRecord(key, json, changed);
      return changed;
    } catch (error) {
      if (isMissing(error)) return undefined;
      // Another tab can hold it for a moment to see what it is.
      if (!isLocked(error) || tries === lockTries) throw error;
      await delay(lockDelay);
    } finally {
      json?.close();
    }
  }
}

/** Runs run while it holds the lock of a page that is not open any more. */
async function whenClosed(name, run) {
  // The wait is for a page that is just being reloaded. One that held its lock
  // for so long before is open unless the lock is free now.
  const options = openPages.has(name) ? {ifAvailable: true} : {signal: AbortSignal.timeout(pageLockLimit)};
  try {
    await navigator.locks.request(name, options, (held) => held && run());
  } catch {
    openPages.add(name);
  }
}

/** Makes this page the owner of the finished files whose page is gone. */
async function takeOver(keys) {
  const foreign = keys.filter((key) => known.get(key)?.done && known.get(key).page !== page);
  const pages = Map.groupBy(foreign, (key) => known.get(key).page);
  const takeAll = async ([owner, files]) => {
    await whenClosed(owner, async () => {
      for (const key of files) {
        // The time stays, so a file does not outlive its 7 days.
        const record = await changeFinished(key, owner, {page}).catch(() => undefined);
        if (!record) known.delete(key);
      }
    });
  };
  await Promise.all([...pages].map(takeAll));
}

const isOwn = (key) => known.get(key)?.done && known.get(key).page === page;

/** Makes a finished file belong to an item and returns what the page needs. */
function show(id, {key, file, record}) {
  shown.set(id, key);
  const {deviceId, name, size, mtime, head, crc, saved} = record;
  return {key, content: {deviceId, name, size, mtime, head}, crc, saved, file};
}

/** Shows a finished file if this page owns it or can take it over. */
async function claim(id, key) {
  await takeOver([key]);
  if (!isOwn(key)) return undefined;
  const pair = await folder.inspect(key);
  return pair.record?.done && pair.record.page === page ? show(id, pair) : undefined;
}

/** Deletes a finished file of this page and tells whether it did. */
async function removeOwn(key) {
  if (!isOwn(key)) return false;
  return removeIf(key, (record) => record?.done && record.page === page).catch(() => false);
}

// Unfinished files

async function keyOf(content) {
  const hash = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(contentId(content)));
  return Array.from(new Uint8Array(hash), (byte) => byte.toString(16).padStart(2, "0")).join("");
}

/**
 * Returns the pairs with this content that no open item uses, as they are now:
 * a finished one first, then the one with most bytes.
 */
async function pairsOf(content) {
  const base = await keyOf(content);
  const keys = [...known.keys()].filter((key) => key.startsWith(base) && !isUsed(key));
  const pairs = (await Promise.all(keys.map((key) => folder.inspect(key)))).filter((pair) => pair.exists);
  for (const pair of pairs) known.set(pair.key, pair.record);
  const rank = ({record}) => (record?.done ? Infinity : (record?.stored ?? 0));
  return pairs.sort((a, b) => (rank(a) === rank(b) ? 0 : rank(b) - rank(a)));
}

function saveCount(item, changes) {
  const {content, written, crc} = item;
  const {deviceId, name, size, mtime, head} = content;
  item.recorded = undefined;
  saveRecord(item.key, item.files.json, {
    deviceId, name, size, mtime, head,
    stored: written, crc, done: false, saved: 0, time: now, page, ...changes,
  });
  item.recorded = written;
}

function flushData(item) {
  // A flush after a failed one can succeed although bytes were lost.
  if (item.flushFailed) throw new ReasonError("write", "an earlier flush failed");
  item.flushFailed = true;
  item.files.data.flush();
  item.flushFailed = false;
}

/** Makes the written bytes durable, and only then the count of them. */
function checkpoint(item) {
  flushData(item);
  saveCount(item);
  item.files.json.flush();
  item.durable = item.written;
  item.durableCrc = item.crc;
}

/** Makes the bytes of all open items durable. Runs to its end without waiting. */
function checkpointAll() {
  for (const item of items.values()) {
    if (!item.files || item.failed || item.written === item.durable) continue;
    try {
      checkpoint(item);
    } catch (error) {
      item.failed = withReason(error); // the next step of the item reports it
    }
  }
}

/** Ends the use of an unfinished pair, which then takes only its durable bytes. */
async function release(item) {
  const {key, files, durable, durableCrc} = item;
  if (durable === 0) {
    item.files = undefined;
    await removePair(key, files);
    return;
  }
  try {
    // A failed checkpoint can leave a count above the durable one. It has to go
    // before the bytes it counts.
    if (item.recorded !== durable) {
      Object.assign(item, {written: durable, crc: durableCrc});
      saveCount(item);
      files.json.flush();
    }
    files.data.truncate(durable);
  } catch {
    // The clean-up cuts the data to what the record then says.
  } finally {
    item.files = undefined;
    unlock(files);
  }
}

/** Gives a locked pair to an item and reserves the space of the whole file. */
async function take(item, key, pair, record) {
  Object.assign(item, {key, files: pair});
  item.durable = item.written = record?.stored ?? 0;
  item.crc = item.durableCrc = record?.crc ?? 0;
  try {
    saveCount(item);
    // The old count must be gone before the bytes it counts are replaced.
    if (!record && pair.recordSize > 0) pair.json.flush();
    await reserve(item);
  } catch (error) {
    await release(item);
    throw error;
  }
}

/** Continues the pair at key. Returns false when it changed since it was read. */
async function resume(item, key) {
  const pair = await folder.lock(key, false);
  if (!pair) {
    known.delete(key);
    return false;
  }
  const {record} = pair;
  if (record?.done) {
    unlock(pair);
    known.set(key, record);
    return false;
  }
  const same = record && contentId(record) === contentId(item.content);
  await take(item, key, pair, same ? record : undefined);
  return true;
}

/** Opens the first free pair for an item that holds nothing. */
async function create(item) {
  const base = await keyOf(item.content);
  for (let n = 0; ; n++) {
    const key = n > 0 ? `${base}-${n}` : base;
    if (isUsed(key) || (await folder.inspect(key)).record?.done) continue;
    const pair = await folder.lock(key, true);
    if (pair.dataSize === 0 && pair.recordSize === 0) {
      await take(item, key, pair);
      return;
    }
    unlock(pair);
  }
}

// Space

function tryReserve(item, size) {
  try {
    item.files.data.truncate(Math.max(size, item.durable));
    return true;
  } catch (error) {
    if (!isFull(error)) throw error;
    return false;
  }
}

/**
 * What a browser takes from the quota for an open file. Chrome rounds up to a
 * power of two of MiB, and above 128 MiB to a multiple of it. Safari does the
 * same with one byte more, so it doubles a size that is such a step already.
 * Firefox does not round.
 */
function quotaOf(size) {
  if (size > quotaStep) return Math.ceil(size / quotaStep) * quotaStep;
  return 2 ** Math.ceil(Math.log2(Math.max(size, 1 << 20)));
}

/** Reserves the full size of an item, and removes saved copies only if that is enough. */
async function reserve(item) {
  const {size} = item.content;
  if (tryReserve(item, size)) return;
  const copies = await removableCopies();
  const removable = copies.reduce((sum, key) => sum + known.get(key).size, 0);
  // No browser tells how much is missing, so this finds out if it is enough.
  // The browser rounds the rest up too: near the limit this can refuse a file
  // that would fit, but it never removes copies in vain.
  const rest = (inMemory ? size : quotaOf(size + 1)) - removable;
  if (removable > 0 && tryReserve(item, rest)) {
    for (const key of copies) {
      if (await removeOwn(key)) self.postMessage({removed: [key]});
      if (tryReserve(item, size)) return;
    }
  }
  throw new ReasonError("space", `no space for ${size} bytes`);
}

/** Returns the saved copies that may go, the oldest first. */
async function removableCopies() {
  // In memory no download reads the copy: the page has the bytes itself.
  const mayGo = ({done, saved} = {}) => done && saved > 0 && (inMemory || now - saved > readingAge);
  const keys = [...known.keys()].filter((key) => mayGo(known.get(key)));
  await takeOver(keys);
  return keys.filter(isOwn).sort((a, b) => known.get(a).saved - known.get(b).saved);
}

// Clean-up

function isExpired({saved, time}) {
  return saved > 0 ? now - saved > savedAge : now - time > unsavedAge;
}

/** Gives back what a crash left reserved, and deletes an old unfinished pair. */
async function tidy({key, file, changed}) {
  const isOld = (record) => !record?.done && isExpired(record ?? {saved: 0, time: changed});
  await removeIf(key, isOld, {
    create: !file,
    keep({data, record}) {
      if (!record?.done) data.truncate(record?.stored ?? 0);
    },
  });
}

/**
 * Reads the whole folder again and deletes what is too old. Only at the start
 * it takes over all files of closed pages, because only then they are listed.
 */
async function clean({atStart = false} = {}) {
  if (!inMemory) {
    const pairs = await folder.inspectAll(await folder.keys());
    known = new Map(pairs.map(({key, record}) => [key, record]));
    await takeOver([...known.keys()].filter((key) => atStart || (known.get(key) && isExpired(known.get(key)))));
    for (const pair of pairs) {
      const {key, record, size} = pair;
      if (record?.done || isUsed(key)) continue;
      const old = isExpired(record ?? {saved: 0, time: pair.changed});
      // One that fails is received by another tab, or tried again next time.
      if (old || size !== (record?.stored ?? 0)) await tidy(pair).catch(() => {});
    }
  }
  const removed = [];
  for (const [key, record] of [...known]) {
    if (isOwn(key) && isExpired(record) && (await removeOwn(key))) removed.push(key);
  }
  if (removed.length > 0) self.postMessage({removed});
}

// Operations

function itemOf(id) {
  const item = items.get(id);
  if (!item) throw new ReasonError("write", `item ${id} is not open`);
  if (item.failed) throw item.failed;
  return item;
}

/** Runs a step of an open item. After an error nothing more is stored of it. */
async function step(item, run) {
  try {
    return await run();
  } catch (error) {
    item.failed = withReason(error);
    throw item.failed;
  }
}

const operations = {
  async start({name, disk, memoryLimit}) {
    page = name;
    try {
      if (!disk) throw new Error("the page has no private storage");
      const root = await navigator.storage.getDirectory();
      folder = new PairFolder(await root.getDirectoryHandle("received", {create: true}));
      await clean({atStart: true}).catch(() => {});
      await folder.test(`test-${page}`);
    } catch {
      inMemory = true;
      folder = new PairFolder(new MemoryFolder(memoryLimit));
      known = new Map();
    }
    const records = [...known.values()].filter(Boolean);
    return {inMemory, held: records.map((record) => [contentId(record), record.done ? 0 : record.stored])};
  },

  /** Forgets what the items showed, and shows the unsaved files under new ids. */
  async unsaved() {
    earlier = new Set(shown.keys());
    shown.clear();
    const keys = [...known.keys()].filter((key) => isOwn(key) && known.get(key).saved === 0);
    const pairs = await folder.inspectAll(keys);
    return pairs
      .filter(({record}) => record?.done)
      .sort((a, b) => a.record.time - b.record.time)
      .map((pair) => {
        const id = randomId();
        return [id, show(id, pair)];
      });
  },

  async find({id, content}) {
    let held = 0;
    for (const {key, record} of await pairsOf(content)) {
      const file = record?.done && (await claim(id, key));
      if (file) return {held: content.size, file};
      if (!record?.done) held = Math.max(held, record?.stored ?? 0);
    }
    shown.delete(id);
    earlier.delete(id);
    return {held};
  },

  async open({id, content}) {
    if (items.has(id)) throw new ReasonError("write", `item ${id} is already open`);
    const item = {id, content, written: 0, durable: 0, crc: 0};
    let busy;
    for (const {key, record} of await pairsOf(content)) {
      // A pair without bytes is no reason to give up those of a busy one.
      if (busy && !record?.done && !record?.stored) continue;
      try {
        if (!record?.done && (await resume(item, key))) break;
      } catch (error) {
        if (error.reason !== "inUse") throw error;
        busy ??= error;
        continue;
      }
      // Another tab can finish the file between reading and locking it.
      const file = known.get(key)?.done && (await claim(id, key));
      if (file) return {offset: content.size, file};
    }
    if (busy && !item.files) throw busy;
    // Without bytes a file is opened at its first frame: thousands of pulled
    // items must not need thousands of open files. Memory counts them now.
    if (inMemory && !item.files) await create(item);
    items.set(id, item);
    shown.delete(id);
    earlier.delete(id);
    return {offset: item.written};
  },

  async write({id, bytes}) {
    const item = itemOf(id);
    await step(item, async () => {
      if (bytes.length > item.content.size - item.written) {
        throw new ReasonError("size", "more bytes than offered");
      }
      if (!item.files) await create(item);
      // A browser can store less without an error when the space ends.
      if (item.files.data.write(bytes, {at: item.written}) !== bytes.length) {
        throw new ReasonError("space", "write cut short");
      }
      item.crc = crc32Update(item.crc, bytes);
      item.written += bytes.length;
      if (item.written - item.durable >= checkpointSize) checkpoint(item);
    });
  },

  async checkpoint() {
    checkpointAll();
  },

  async finish({id}) {
    const item = itemOf(id);
    await step(item, async () => {
      const {size} = item.content;
      if (item.written !== size) throw new ReasonError("size", "fewer bytes than offered");
      if (!item.files) await create(item);
      item.files.data.truncate(size);
      flushData(item);
      // Not flushed: if a power loss takes it, the file is received again.
      saveCount(item, {done: true});
    });
    unlock(item.files);
    items.delete(id);
    return show(id, await folder.inspect(item.key));
  },

  async suspend({id}) {
    const item = items.get(id);
    items.delete(id);
    if (!item?.files) return;
    try {
      if (item.written > item.durable) checkpoint(item);
    } catch {
      // What cannot be made durable is received again.
    }
    await release(item);
  },

  async discard({id, content}) {
    const item = items.get(id);
    items.delete(id);
    if (item) {
      // Without a file of its own, what is stored belongs to other items.
      if (item.files) await removePair(item.key, item.files);
      return;
    }
    if (shown.has(id)) {
      const key = shown.get(id);
      shown.set(id, null);
      if (!key) return;
      const {saved} = known.get(key) ?? {saved: 0};
      // The browser can still be reading a copy. It goes when it is old.
      const reading = !inMemory && saved > 0 && now - saved <= readingAge;
      if (!reading && ![...shown.values()].includes(key)) await removeOwn(key);
      return;
    }
    // Its copy is listed under a new id, and an unfinished file is not its own.
    if (earlier.has(id)) return;
    const pair = (await pairsOf(content)).find(({record}) => !record?.done);
    if (!pair) return;
    try {
      await removeIf(pair.key, (record) => !record?.done);
    } catch (error) {
      if (error.reason !== "inUse") throw error;
    }
  },

  async markSaved({ids}) {
    for (const key of new Set(ids.map((id) => shown.get(id)))) {
      if (isOwn(key)) await changeFinished(key, page, {saved: now});
    }
  },

  /** Takes the files that this page lost with its lock from their items. */
  async recheck() {
    const keys = [...new Set(shown.values())].filter((key) => key !== null);
    for (const {key, record} of await folder.inspectAll(keys)) known.set(key, record);
    await takeOver(keys);
    const lost = keys.filter((key) => !isOwn(key));
    lost.forEach(hide);
    if (lost.length > 0) self.postMessage({removed: lost});
  },

  clean: () => clean(),
};

// One operation runs at a time, in the order of the messages.
let queue = Promise.resolve();

async function answer({call, op, args, time}) {
  now = time;
  try {
    self.postMessage({call, value: await operations[op](args)});
  } catch (error) {
    const {reason, message} = withReason(error);
    self.postMessage({call, error: {reason, message}});
  }
}

self.onmessage = ({data}) => {
  // A hidden page can end at any time, and the running operation can wait for a
  // lock. What is written until now is made durable at once, the rest in turn.
  if (data.op === "checkpoint") checkpointAll();
  queue = queue.then(() => answer(data));
};
