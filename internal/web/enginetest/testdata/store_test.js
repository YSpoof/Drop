// The tests of store.js in one page. Several stores of a page have a worker and
// a page lock each, so here they stand in for tabs. store_tabs_test.go repeats
// the main cases with real ones.
import {equal, throws} from "../harness/assert.js";
import {crc32Update} from "../js/crc32.js";
import {memoryLimit, openStore} from "../js/store.js";
import {
  armFault, bytesOf, changeRecord, checkCopy, checkOf, contentOf, fastTimers, folder, generator, hour, keyOf, listFolder, lockFile, mib,
  openFaulty, openInMemory, putFile, readRecord, receive, removeAll, send, until, wait,
} from "./storeTools.js";

export const timeout = 60_000;

const day = 24 * hour;
const minute = hour / 60;
const never = () => {
  throw new Error("onWait was called");
};
const failsWith = async (run, reason) => equal((await throws(run)).reason, reason);
const sizes = async () => Object.entries(await listFolder()).filter(([name]) => name.endsWith(".data")).map(([, size]) => size);

/** Runs a test with an empty folder and closes the stores that it opened. */
function on(open, run) {
  return async () => {
    const stores = [];
    const start = async (config, how = open) => {
      const store = await how(config);
      stores.push(store);
      return store;
    };
    await removeAll();
    try {
      await run(start);
    } finally {
      for (const store of stores) store.close();
      await removeAll();
    }
  };
}

// The same on disk and in memory.
const everywhere = {
  async "random pieces with suspends"(start) {
    const store = await start();
    const content = contentOf("photos/ação.bin", 3 * mib + 12_345);
    const random = generator(7);
    let at = 0;
    for (let round = 0; at < content.size; round++) {
      // Later rounds use other ids, as after a restart of the sender.
      const id = `item${round % 3}`;
      const {offset, done} = await store.open(id, content, never);
      equal([offset, done], [at, false]);
      const end = Math.min(content.size, at + random(mib));
      await send(store, id, content, at, end, 1 + random(200_000));
      at = end;
      if (at === content.size) await store.finish(id);
      else store.suspend(id);
      if (at === content.size) await checkCopy(store, id, content);
    }
  },

  async "empty file"(start) {
    const store = await start();
    const content = contentOf("empty", 0);
    equal(await store.open("a", content, never), {offset: 0, done: false});
    await store.finish("a");
    await checkCopy(store, "a", content);
    equal(await store.find("b", content), {held: 0, done: true});
  },

  async "second item with the same key"(start) {
    const store = await start();
    const content = contentOf("twice", mib);
    equal(await store.open("a", content, never), {offset: 0, done: false});
    equal(await store.open("b", content, never), {offset: 0, done: false});
    await send(store, "a", content, 0, 300_000);
    await send(store, "b", content, 0, 500_000);
    store.suspend("a");
    store.suspend("b");
    equal(await store.find("a", content), {held: 500_000, done: false});
    // Each continues with the bytes of one of them.
    equal((await store.open("a", content, never)).offset, 500_000);
    equal((await store.open("b", content, never)).offset, 300_000);
    await send(store, "b", content, 300_000);
    await send(store, "a", content, 500_000);
    await store.finish("b");
    await store.finish("a");
    await checkCopy(store, "a", content);
    await checkCopy(store, "b", content);
    equal(store.file("a").key === store.file("b").key, false);
  },

  async "calls without waiting"(start) {
    const store = await start();
    const content = contentOf("order", 900_000);
    await store.open("a", content, never);
    const first = send(store, "a", content, 0, 400_000, 7_000);
    store.suspend("a");
    equal(await store.open("a", content, never), {offset: 400_000, done: false});
    const second = send(store, "a", content, 400_000, undefined, 9_000);
    const finished = store.finish("a");
    await Promise.all([first, second, finished]);
    await checkCopy(store, "a", content);
  },

  async "wrong size"(start) {
    const store = await start();
    const content = contentOf("size", 1000);
    await store.open("a", content, never);
    await send(store, "a", content, 0, 900);
    await failsWith(() => store.finish("a"), "size");
    await failsWith(() => store.write("a", new Uint8Array(1)), "size");
    store.discard("a", content);
    equal(await store.find("a", content), {held: 0, done: false});
    await store.open("a", content, never);
    await failsWith(() => store.write("a", new Uint8Array(1001)), "size");
    store.discard("a", content);
    await failsWith(() => store.write("a", new Uint8Array(1)), "write");
    equal(await receive(store, "a", content), 0);
    await checkCopy(store, "a", content);
  },

  async "discarded files"(start) {
    const store = await start();
    const [open, held] = [contentOf("open", 5000), contentOf("held", 5000)];
    for (const [id, content] of [["a", open], ["b", held]]) {
      await store.open(id, content, never);
      await send(store, id, content, 0, 3000);
    }
    store.suspend("b");
    equal(await store.find("x", held), {held: 3000, done: false});
    store.discard("a", open);
    store.discard("b", held);
    equal(await store.find("x", open), {held: 0, done: false});
    equal(await store.find("x", held), {held: 0, done: false});
    store.suspend("unknown");
    store.discard("unknown", held);
    if (!store.inMemory) equal(await listFolder(), {});
  },

  async "discarded item without a file"(start) {
    const store = await start();
    const content = contentOf("same", 5000);
    await store.open("a", content, never);
    await send(store, "a", content, 0, 3000);
    // The first is open: its bytes are in use.
    equal((await store.open("b", content, never)).offset, 0);
    store.discard("b", content);
    equal((await store.open("b", content, never)).offset, 0);
    // The first is suspended while the second is open without a write.
    store.suspend("a");
    equal(await store.find("x", content), {held: 3000, done: false});
    const before = store.inMemory ? undefined : await listFolder();
    store.discard("b", content);
    equal(await store.find("x", content), {held: 3000, done: false});
    if (before) equal(await listFolder(), before);
    equal(await receive(store, "a", content), 3000);
    await checkCopy(store, "a", content);
  },

  async "finished file of several items"(start) {
    const store = await start();
    const content = contentOf("shared", 70_000);
    await receive(store, "a", content);
    equal(await store.find("b", content), {held: 70_000, done: true});
    equal(await store.open("c", content, never), {offset: 70_000, done: true});
    equal(store.file("b").key, store.file("a").key);
    store.discard("a", content);
    store.discard("b", content);
    equal(store.file("a"), undefined);
    equal((await store.find("d", content)).done, true);
    store.discard("d", content);
    await checkCopy(store, "c", content);
    store.discard("c", content);
    equal(await store.find("e", content), {held: 0, done: false});
  },

  async "lists cleared"(start) {
    const store = await start();
    const contents = ["first", "saved", "last"].map((name) => contentOf(name, 10_000));
    for (const content of contents) {
      await receive(store, content.name, content);
      await wait(5);
    }
    await store.markSaved(["saved"]);
    const list = await store.listUnsaved();
    equal(list.map(({content}) => content), [contents[0], contents[2]]);
    for (const {id, content} of list) await checkCopy(store, id, content);
    equal(store.file("first"), undefined);
    store.discard(list[0].id, contents[0]);
    equal((await store.listUnsaved()).map(({content}) => content), [contents[2]]);
  },

  async "discard behind a cleared list"(start) {
    const store = await start();
    const content = contentOf("cleared", 5000);
    await store.open("a", content, never);
    await store.open("b", content, never);
    await send(store, "b", content, 0, 3000);
    await send(store, "a", content, 0);
    await store.finish("a");
    store.suspend("b");
    equal(await store.find("x", content), {held: 5000, done: true});
    const before = store.inMemory ? undefined : await listFolder();
    const listing = store.listUnsaved();
    store.discard("x", content);
    const [{id}] = await listing;
    store.discard("a", content);
    await store.clean();
    if (before) equal(await listFolder(), before);
    await checkCopy(store, id, content);
    store.discard(id, content);
    equal(await receive(store, "b", content), 3000);
    await checkCopy(store, "b", content);
    store.discard("b", content);
    // Used again, an id stands for the bytes that are there now.
    await store.open("a", content, never);
    await send(store, "a", content, 0, 1000);
    store.suspend("a");
    equal(await store.find("x", content), {held: 1000, done: false});
    store.discard("x", content);
    equal(await store.find("y", content), {held: 0, done: false});
  },

  async "old copies"(start) {
    let time = Date.now();
    const removed = [];
    const store = await start({now: () => time, onRemoved: (ids) => removed.push(...ids)});
    for (const name of ["saved", "again", "unsaved"]) await receive(store, name, contentOf(name, 1000));
    await store.markSaved(["saved", "again"]);
    time += 50 * minute;
    await store.markSaved(["again"]);
    time += 11 * minute;
    await store.clean();
    equal(removed, ["saved"]);
    equal(store.file("saved"), undefined);
    // Copy removed: the peer offers the file again.
    equal(await store.find("new", contentOf("saved", 1000)), {held: 0, done: false});
    time += 50 * minute;
    await store.clean();
    equal(removed, ["saved", "again"]);
    await checkCopy(store, "unsaved", contentOf("unsaved", 1000));
    time += 7 * day;
    await store.clean();
    equal(removed, ["saved", "again", "unsaved"]);
  },

  async "old item of a removed copy"(start) {
    let time = Date.now();
    const store = await start({now: () => time});
    const content = contentOf("again", 50_000);
    await receive(store, "old", content);
    await store.markSaved(["old"]);
    time += 2 * hour;
    await store.clean();
    equal(await store.find("new", content), {held: 0, done: false});
    equal(await store.open("new", content, never), {offset: 0, done: false});
    await send(store, "new", content, 0, 20_000);
    store.suspend("new");
    // The old item has nothing left that dismissing could delete.
    store.discard("old", content);
    store.discard("old", content);
    equal(await store.find("new", content), {held: 20_000, done: false});
    // Offered again, the same id stands for the bytes that are there now.
    equal((await store.open("old", content, never)).offset, 20_000);
    store.suspend("old");
    store.discard("old", content);
    equal(await store.find("new", content), {held: 0, done: false});
  },
};

const onDisk = {
  async "damaged record"(start) {
    const content = contentOf("damaged", 200_000);
    const key = await keyOf(content);
    const damages = {
      "no JSON": () => putFile(`${key}.json`, '{"deviceId":"d'),
      empty: () => putFile(`${key}.json`, ""),
      missing: async () => (await folder()).removeEntry(`${key}.json`),
      "more bytes than the file": () => changeRecord(content, {stored: 150_000}),
      "done without all bytes": () => changeRecord(content, {done: true}),
      "negative count": () => changeRecord(content, {stored: -1}),
    };
    for (const [name, damage] of Object.entries(damages)) {
      const first = await start();
      await first.open("a", content, never);
      await send(first, "a", content, 0, 100_000);
      first.suspend("a");
      equal(await first.find("a", content), {held: 100_000, done: false});
      first.close();
      await damage();
      const store = await start();
      equal([name, await store.find("a", content)], [name, {held: 0, done: false}]);
      equal([name, await receive(store, "a", content)], [name, 0]);
      await checkCopy(store, "a", content);
      store.discard("a", content);
      await store.clean();
      store.close();
      await removeAll();
    }
  },

  async "record behind the data"(start) {
    const store = await start();
    const content = contentOf("behind", 400_000);
    await store.open("a", content, never);
    await send(store, "a", content, 0, 100_000);
    store.suspend("a");
    await store.find("a", content);
    // Bytes that were written and never flushed are not trusted.
    const wrong = new Uint8Array(300_000);
    wrong.set(bytesOf(content).subarray(0, 100_000));
    await putFile(`${await keyOf(content)}.data`, wrong);
    equal(await receive(store, "a", content), 100_000);
    await checkCopy(store, "a", content);
  },

  async "record format"(start) {
    const store = await start({now: () => 1_766_680_000_000});
    const content = contentOf("photos/a.jpg", 5000);
    await store.open("a", content, never);
    await send(store, "a", content, 0, 2000);
    store.suspend("a");
    await store.find("a", content);
    const {page, check, ...record} = await readRecord(content);
    equal(check, checkOf({...record, page}));
    equal(/^[0-9a-f]{32}$/.test(page), true);
    const crc = (end) => crc32Update(0, bytesOf(content).subarray(0, end));
    equal(record, {...content, stored: 2000, crc: crc(2000), done: false, saved: 0, time: 1_766_680_000_000});
    await receive(store, "a", content);
    await store.markSaved(["a"]);
    const saved = {...record, stored: 5000, crc: crc(5000), done: true, saved: 1_766_680_000_000, page};
    equal(await readRecord(content), {...saved, check: checkOf(saved)});
  },

  async "stopped download"(start) {
    const store = await start();
    const content = contentOf("stopped", 90 * mib);
    await store.open("a", content, never);
    await send(store, "a", contentOf("stopped", mib), 0);
    equal(await sizes(), [90 * mib]);
    store.suspend("a");
    equal(await store.find("a", content), {held: mib, done: false});
    equal(await sizes(), [mib]);
  },

  async "space after a crash"(start) {
    const content = contentOf("crashed", 90 * mib);
    const first = await start();
    await first.open("a", content, never);
    await send(first, "a", contentOf("crashed", mib), 0);
    first.checkpoint();
    await first.find("a", content);
    first.close();
    const store = await start();
    // The browser can release the file later than the store starts.
    await until(async () => {
      await store.clean();
      return (await sizes())[0] === mib;
    });
    equal((await store.open("a", content, never)).offset, mib);
  },

  async "nothing stored"(start) {
    const store = await start();
    const content = contentOf("nothing", 5000);
    await store.open("a", content, never);
    equal(await listFolder(), {}); // opened at the first frame
    store.suspend("a");
    equal(await store.open("a", content, never), {offset: 0, done: false});
    store.discard("a", content);
    await store.clean();
    equal(await listFolder(), {});
  },

  async "order of a checkpoint"(start) {
    const steps = [];
    const channel = new BroadcastChannel("storeLog");
    channel.onmessage = ({data}) => steps.push(data);
    const store = await start({}, (config) => openFaulty("log", config));
    const forget = async () => {
      await wait(300);
      steps.length = 0;
    };
    const content = contentOf("checkpoint", 65 * mib);
    await store.open("a", content, never);
    // The content does not matter, so all frames are the same.
    for (let i = 0; i < 64; i++) {
      if (i === 63) await forget();
      await store.write("a", new Uint8Array(mib));
    }
    await wait(300);
    equal(steps, ["write data", "flush data", "write record", "flush record"]);
    equal((await readRecord(content)).stored, 64 * mib);
    await store.write("a", new Uint8Array(1000));
    await forget();
    store.checkpoint();
    await store.find("a", content);
    store.checkpoint(); // nothing new
    await store.find("a", content);
    await wait(300);
    equal(steps, ["flush data", "write record", "flush record"]);
    equal((await readRecord(content)).stored, 64 * mib + 1000);
    await store.write("a", new Uint8Array(1000));
    await forget();
    store.suspend("a");
    await store.find("a", content);
    await wait(300);
    equal(steps, ["flush data", "write record", "flush record", `truncate data ${64 * mib + 2000}`]);
    channel.close();
  },

  async "failed flush"(start) {
    const store = await start({}, (config) => openFaulty("", config));
    const content = contentOf("flush", 300_000);
    await store.open("a", content, never);
    await send(store, "a", content, 0, 100_000);
    store.checkpoint();
    await send(store, "a", content, 100_000, 200_000);
    await armFault({at: "flush data", how: "fail"});
    store.checkpoint();
    await failsWith(() => store.write("a", new Uint8Array(1)), "write");
    store.suspend("a");
    // A later flush can succeed, but the bytes of the failed one may be lost.
    equal((await store.open("a", content, never)).offset, 100_000);
    await send(store, "a", content, 100_000);
    await store.finish("a");
    await checkCopy(store, "a", content);
  },

  async "short write"(start) {
    const store = await start({}, (config) => openFaulty("shortAt=250000", config));
    const [content, small] = [contentOf("short", 400_000), contentOf("small", 100_000)];
    await store.open("a", content, never);
    await store.open("b", small, never);
    const results = await Promise.allSettled([
      send(store, "a", content, 0, 200_000),
      send(store, "a", content, 200_000, 300_000),
      send(store, "a", content, 300_000),
    ]);
    equal(results.map(({status, reason}) => reason?.reason ?? status), ["fulfilled", "space", "space"]);
    store.suspend("a");
    equal(await store.find("a", content), {held: 200_000, done: false});
    await send(store, "b", small, 0);
    await store.finish("b");
    await checkCopy(store, "b", small);
  },

  // Two tabs

  async "file in use before the pull"(start) {
    const content = contentOf("used", 200_000);
    const [first, second] = [await start(), await start({timers: fastTimers(5)})];
    await first.open("a", content, never);
    await send(first, "a", content, 0, 100_000);
    first.checkpoint();
    await first.find("a", content);
    const third = await start({timers: fastTimers(5)});
    let waits = 0;
    const other = contentOf("other", 1000);
    const failing = failsWith(() => third.open("a", content, () => waits++), "inUse");
    // Other items do not wait for it.
    await receive(third, "b", other);
    equal(waits, 1);
    await failing;
    equal(waits, 1);
    await send(first, "a", content, 100_000);
    await first.finish("a");
    await checkCopy(first, "a", content);
    equal(await second.find("x", content), {held: 0, done: false}); // started before
  },

  async "storage released late"(start) {
    const content = contentOf("late", 200_000);
    const first = await start();
    await first.open("a", content, never);
    await send(first, "a", content, 0, 100_000);
    first.suspend("a");
    await first.find("a", content);
    first.close();
    const release = await lockFile(content);
    const store = await start();
    setTimeout(release, 2000);
    const from = performance.now();
    equal(await store.open("a", content, () => {}), {offset: 100_000, done: false});
    const took = performance.now() - from;
    if (took < 1500 || took > 9000) throw new Error(`took ${took} ms`);
    await send(store, "a", content, 100_000);
    await store.finish("a");
    await checkCopy(store, "a", content);
  },

  async "ended while it waits"(start) {
    const content = contentOf("ended", 200_000);
    const first = await start();
    await first.open("a", content, never);
    await send(first, "a", content, 0, 100_000);
    first.checkpoint();
    await first.find("a", content);
    const second = await start();
    const waiting = Promise.withResolvers();
    const opening = failsWith(() => second.open("a", content, waiting.resolve), "ended");
    await waiting.promise;
    second.suspend("a");
    await opening;
    first.suspend("a");
    await first.find("a", content);
    equal((await second.open("a", content, never)).offset, 100_000);
  },

  async "lock met at the first frame"(start) {
    const content = contentOf("met", 200_000);
    const [first, second] = [await start(), await start()];
    equal((await second.open("a", content, never)).offset, 0);
    await first.open("a", content, never);
    await send(first, "a", content, 0, 100_000);
    const from = performance.now();
    await failsWith(() => second.write("a", bytesOf(content).slice(0, 1000)), "inUse");
    await failsWith(() => second.write("a", bytesOf(content).slice(1000, 2000)), "inUse");
    if (performance.now() - from > 5000) throw new Error("it waited");
    second.suspend("a");
    await receive(second, "b", contentOf("next", 1000));
    await send(first, "a", content, 100_000);
    await first.finish("a");
    await checkCopy(first, "a", content);
  },

  async "file stored by another tab after the start"(start) {
    const content = contentOf("after", 300_000);
    const [first, second] = [await start(), await start()];
    await first.open("a", content, never);
    await send(first, "a", content, 0, 100_000);
    first.suspend("a");
    await first.find("a", content);
    const before = await listFolder();
    equal(await receive(second, "a", content), 0);
    await checkCopy(second, "a", content);
    const after = await listFolder();
    for (const [name, value] of Object.entries(before)) equal(after[name], value);
    equal((await first.open("a", content, never)).offset, 100_000);
    await send(first, "a", content, 100_000);
    await first.finish("a");
    await checkCopy(first, "a", content);
    await checkCopy(second, "a", content);
  },

  async "more bytes than listed"(start) {
    const content = contentOf("more", 300_000);
    const first = await start();
    await first.open("a", content, never);
    await send(first, "a", content, 0, 64_000);
    first.suspend("a");
    await first.find("a", content);
    const second = await start();
    equal((await second.find("a", content)).held, 64_000);
    await first.open("a", content, never);
    await send(first, "a", content, 64_000, 128_000);
    first.suspend("a");
    await first.find("a", content);
    equal((await second.open("a", content, never)).offset, 128_000);
    await send(second, "a", content, 128_000);
    await second.finish("a");
    await checkCopy(second, "a", content);
  },

  async "finished file of another tab"(start) {
    const content = contentOf("theirs", 50_000);
    const first = await start();
    await receive(first, "a", content);
    await first.markSaved(["a"]);
    const second = await start();
    equal(await second.listUnsaved(), []);
    equal(await second.find("b", content), {held: 0, done: false});
    equal(await receive(second, "b", content), 0);
    await checkCopy(second, "b", content);
    second.discard("b", content);
    equal(await second.find("b", content), {held: 0, done: false});
    await checkCopy(first, "a", content);
    // The tab is closed now, so its file can be taken over.
    first.close();
    await until(async () => (await second.find("c", content)).done);
    await checkCopy(second, "c", content);
  },

  async "two tabs after a crash"(start) {
    const content = contentOf("orphan", 50_000);
    const first = await start();
    await receive(first, "a", content);
    first.close();
    const [second, third] = await Promise.all([start(), start()]);
    const lists = await Promise.all([second.listUnsaved(), third.listUnsaved()]);
    equal(lists.map((list) => list.length).sort(), [0, 1]);
    const [owner, other] = lists[0].length > 0 ? [second, third] : [third, second];
    equal((await other.find("b", content)).done, false);
    await checkCopy(owner, lists.flat()[0].id, content);
  },

  async "page lock released late"(start) {
    const content = contentOf("reloaded", 50_000);
    const first = await start();
    await receive(first, "a", content);
    first.close();
    const {page} = await readRecord(content);
    const released = Promise.withResolvers();
    await wait(200);
    void navigator.locks.request(page, () => released.promise);
    setTimeout(released.resolve, 500);
    const store = await start();
    equal((await store.listUnsaved()).map((item) => item.content), [content]);
  },

  // Clean-up

  async "clean-up at the start"(start) {
    const names = ["saved", "kept", "unfinished", "recent", "damaged", "unsaved"];
    const contents = Object.fromEntries(names.map((name) => [name, contentOf(name, 20_000)]));
    const first = await start();
    for (const name of ["saved", "kept", "unsaved"]) await receive(first, name, contents[name]);
    for (const name of ["unfinished", "recent", "damaged"]) {
      await first.open(name, contents[name], never);
      await send(first, name, contents[name], 0, 10_000);
      first.suspend(name);
    }
    await first.clean();
    first.close();
    const now = Date.now();
    await changeRecord(contents.saved, {saved: now - 2 * hour});
    await changeRecord(contents.kept, {saved: now - hour / 2});
    await changeRecord(contents.unsaved, {time: now - 3 * hour});
    await changeRecord(contents.unfinished, {time: now - 8 * day});
    await changeRecord(contents.recent, {time: now - 6 * day});
    await putFile(`${await keyOf(contents.damaged)}.json`, "{");
    const second = await start();
    const left = async () => {
      const files = Object.keys(await listFolder());
      const keys = await Promise.all(names.map((name) => keyOf(contents[name])));
      return names.filter((_, i) => files.includes(`${keys[i]}.data`));
    };
    equal(await left(), ["kept", "recent", "damaged", "unsaved"]);
    equal((await second.listUnsaved()).map(({content}) => content.name), ["unsaved"]);
    second.close();
    await start({now: () => now + 8 * day});
    equal(await listFolder(), {});
  },

  async "files of others are not cleaned"(start) {
    const [saved, running] = [contentOf("saved", 20_000), contentOf("running", 20_000)];
    const first = await start();
    await receive(first, "a", saved);
    await first.markSaved(["a"]);
    await first.open("b", running, never);
    await send(first, "b", running, 0, 10_000);
    await start({now: () => Date.now() + 30 * day});
    await checkCopy(first, "a", saved);
    await send(first, "b", running, 10_000);
    await first.finish("b");
    await checkCopy(first, "b", running);
  },

  async "take-over keeps the age"(start) {
    const content = contentOf("aging", 1000);
    const time = Date.now();
    const first = await start({now: () => time});
    await receive(first, "a", content);
    first.close();
    const second = await start({now: () => time + 5 * day});
    equal((await second.listUnsaved()).length, 1);
    equal((await readRecord(content)).time, time);
    second.close();
    const third = await start({now: () => time + 7 * day + 1});
    equal((await third.listUnsaved()).length, 0);
    equal(await listFolder(), {});
  },

  async "foreign names stay"(start) {
    await putFile("notes.txt", "mine");
    const store = await start({now: () => Date.now() + 30 * day});
    equal(await store.listUnsaved(), []);
    equal(Object.keys(await listFolder()), ["notes.txt"]);
  },

  async "dismissed after saving"(start) {
    let time = Date.now();
    const store = await start({now: () => time});
    const content = contentOf("reading", 1000);
    await receive(store, "a", content);
    await store.markSaved(["a"]);
    store.discard("a", content);
    await store.clean();
    equal(await sizes(), [1000]); // the browser can still be reading it
    equal(await store.listUnsaved(), []);
    time += 2 * hour;
    await store.clean();
    equal(await listFolder(), {});
  },

  // Persistent storage

  async "question for persistent storage"(start) {
    let questions = 0;
    const timers = fastTimers(100);
    const storage = {
      estimate: async () => ({quota: 100_000, usage: 40_000}),
      persist() {
        questions++;
        return Promise.withResolvers().promise; // the user does nothing
      },
    };
    const store = await start({storage, timers});
    const [first, second] = [contentOf("fits", 50_000), contentOf("fits not", 50_000)];
    await store.open("a", first, never);
    equal(questions, 0);
    const from = performance.now();
    // Together they need more than is free.
    const opening = store.open("b", second, never);
    equal(await opening, {offset: 0, done: false});
    const took = performance.now() - from;
    if (took < 550 || took > 30_000) throw new Error(`waited ${took} ms, want 600`);
    equal(questions, 1);
    await send(store, "a", first, 0);
    await send(store, "b", second, 0);
    await store.finish("a");
    await store.finish("b");
    await receive(store, "c", contentOf("later", 90_000));
    equal(questions, 1);
    await checkCopy(store, "b", second);
  },

  async "estimate missing"(start) {
    const storage = {estimate: () => Promise.reject(new Error("no")), persist: () => Promise.reject(new Error("no"))};
    const store = await start({storage});
    await receive(store, "a", contentOf("unknown", 1000));
  },

  // Private storage that fails in the worker only

  async "test write fails"(start) {
    const store = await start({}, (config) => openFaulty("noFiles", config));
    equal(store.inMemory, true);
    await receive(store, "a", contentOf("a", 1000));
    await checkCopy(store, "a", contentOf("a", 1000));
    equal(await listFolder(), {});
  },
};

const inMemory = {
  async "nothing on disk"(start) {
    const store = await start();
    equal(store.inMemory, true);
    const content = contentOf("private", 3 * mib);
    await store.open("a", content, never);
    await send(store, "a", content, 0, 2 * mib);
    store.suspend("a"); // the link is lost and returns
    equal(await receive(store, "a", content), 2 * mib);
    await checkCopy(store, "a", content);
    equal(await listFolder(), {});
  },

  async "file too large for memory"(start) {
    const store = await start();
    await failsWith(() => store.open("a", contentOf("large", 600 * mib), never), "space");
    equal(await store.open("b", contentOf("exact", memoryLimit), never), {offset: 0, done: false});
  },

  async "two files at once"(start) {
    const store = await start();
    const [first, second] = [contentOf("first", 300 * mib), contentOf("second", 300 * mib)];
    const results = await Promise.allSettled([store.open("a", first, never), store.open("b", second, never)]);
    equal(results.map(({value, reason}) => value?.offset ?? reason.reason), [0, "space"]);
    // A stopped file counts only with the bytes it holds.
    await store.write("a", new Uint8Array(1000));
    store.suspend("a");
    equal((await store.open("b", second, never)).offset, 0);
    await failsWith(() => store.open("a", first, never), "space");
    store.discard("b", second);
    equal((await store.open("a", first, never)).offset, 1000);
  },

  async "saved copies make room"(start) {
    const removed = [];
    let time = Date.now();
    const store = await start({now: () => time++, onRemoved: (ids) => removed.push(...ids)});
    for (const name of ["old", "new", "unsaved"]) await receive(store, name, contentOf(name, 2 * mib));
    await store.markSaved(["old"]);
    await store.markSaved(["new"]);
    await failsWith(() => store.open("a", contentOf("a", 511 * mib), never), "space");
    equal(removed, []);
    equal((await store.open("b", contentOf("b", 508 * mib), never)).offset, 0);
    equal(removed, ["old"]);
    await checkCopy(store, "new", contentOf("new", 2 * mib));
  },
};

const named = (prefix, open, tests) =>
  Object.fromEntries(Object.entries(tests).map(([name, run]) => [`${prefix}: ${name}`, on(open, run)]));

export const tests = {
  ...named("disk", openStore, {...everywhere, ...onDisk}),
  ...named("memory", openInMemory, {...everywhere, ...inMemory}),
};
