// What store.js keeps when the browser stops or fails in the middle of its
// work, runs out of space, or takes a lock away.
import {equal, throws} from "../harness/assert.js";
import {openStore} from "../js/store.js";
import {readRecord as parse} from "../js/storeFiles.js";
import {
  armFault, bytesOf, changeRecord, checkCopy, contentOf, folder, hour, keyOf, listFolder, lockFile, losableLocks, mib,
  openFaulty, putFile, readRecord, receive, removeAll, send, until, wait,
} from "./storeTools.js";

export const timeout = 60_000;

const never = () => {
  throw new Error("onWait was called");
};
const failsWith = async (run, reason) => equal((await throws(run)).reason, reason);
const faulty = (faults) => (config) => openFaulty(faults, config);
const sizeOf = async (content, number) => (await listFolder())[`${await keyOf(content, number)}.data`];
const isHeld = async (page) => (await navigator.locks.query()).held.some(({name}) => name === page);
const isOneOf = (value, allowed) => {
  if (!allowed.includes(value)) throw new Error(`got ${value}, want one of ${allowed}`);
};

/** Runs a test with an empty folder and closes the stores that it opened. */
function on(run) {
  return async () => {
    const stores = [];
    const start = async (config, how = openStore) => {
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

/**
 * Ends the worker before each step of run in turn, and calls check for what is
 * left. Returns the steps, in order.
 */
async function crashEverywhere({prepare, run, check}) {
  const steps = [];
  for (let skip = 0; ; skip++) {
    await removeAll();
    const store = await prepare(skip);
    if (run) {
      await armFault({how: "stop", skip});
      await run(store);
    }
    const [hit] = await armFault();
    store.close();
    await check(hit);
    if (!hit) return steps;
    steps.push(hit);
  }
}

/** Continues a file as a new page does, and compares the result. */
async function complete(start, content, offsets) {
  const store = await start();
  equal(store.inMemory, false);
  const {offset, done} = await store.open("again", content, () => {});
  if (!done) {
    isOneOf(offset, offsets);
    await send(store, "again", content, offset);
    await store.finish("again");
  }
  await checkCopy(store, "again", content);
  store.close();
  return done;
}

/** Writes 60,000 durable bytes and more that are not. */
async function begin(start, content, end) {
  const store = await start({}, faulty(""));
  await store.open("a", content, never);
  await send(store, "a", content, 0, 60_000);
  store.checkpoint();
  await store.find("a", content);
  await send(store, "a", content, 60_000, end);
  return store;
}

const checkpointSteps = ["flush data", "write record", "flush record"];

const all = {
  // Crashes

  async "crash in a checkpoint"(start) {
    const content = contentOf("checkpoint", 100_000);
    const steps = await crashEverywhere({
      prepare: () => begin(start, content, 90_000),
      async run(store) {
        store.checkpoint();
        await store.find("x", content).catch(() => {});
      },
      check: () => complete(start, content, [60_000, 90_000]),
    });
    equal(steps, checkpointSteps);
  },

  async "crash in the first checkpoint"(start) {
    const content = contentOf("first", 100_000);
    const steps = await crashEverywhere({
      async prepare() {
        const store = await start({}, faulty(""));
        await store.open("a", content, never);
        return store;
      },
      async run(store) {
        await send(store, "a", content, 0, 90_000).catch(() => {});
        store.suspend("a");
        await store.find("x", content).catch(() => {});
      },
      check: () => complete(start, content, [0, 90_000]),
    });
    equal(steps, ["write record", "truncate data", "write data", ...checkpointSteps, "truncate data"]);
  },

  async "crash in a finish"(start) {
    const content = contentOf("finish", 100_000);
    const done = [];
    const steps = await crashEverywhere({
      prepare: () => begin(start, content, content.size),
      run: (store) => store.finish("a").catch(() => {}),
      check: async () => done.push(await complete(start, content, [60_000])),
    });
    equal(steps, ["truncate data", "flush data", "write record"]);
    equal(done, [false, false, false, true]);
  },

  async "crash in a take-over"(start) {
    const contents = [contentOf("one", 50_000), contentOf("two", 50_000)];
    const steps = await crashEverywhere({
      async prepare(skip) {
        const first = await start();
        for (const content of contents) await receive(first, content.name, content);
        first.close();
        return start({}, faulty(`stop=${skip}`));
      },
      async check() {
        const [second, third] = await Promise.all([start(), start()]);
        const lists = await Promise.all([second.listUnsaved(), third.listUnsaved()]);
        equal(lists.flat().map(({content}) => content.name).sort(), ["one", "two"]);
        for (const [i, store] of [second, third].entries()) {
          for (const {id, content} of lists[i]) await checkCopy(store, id, content);
          store.close();
        }
      },
    });
    equal(steps.slice(0, 2), ["write record", "write record"]);
  },

  async "crash in a clean-up"(start) {
    const [saved, old, reserved, unsaved] = ["saved", "old", "reserved", "unsaved"].map((n) => contentOf(n, 30_000));
    const now = Date.now();
    const steps = await crashEverywhere({
      async prepare(skip) {
        const first = await start();
        for (const content of [saved, unsaved]) await receive(first, content.name, content);
        for (const content of [old, reserved]) {
          await first.open(content.name, content, never);
          await send(first, content.name, content, 0, 10_000);
          first.suspend(content.name);
        }
        await first.clean();
        first.close();
        await changeRecord(saved, {saved: now - 2 * hour});
        await changeRecord(old, {time: now - 8 * 24 * hour});
        const data = new Uint8Array(30_000);
        data.set(bytesOf(reserved).subarray(0, 10_000));
        await putFile(`${await keyOf(reserved)}.data`, data);
        return start({}, faulty(`stop=${skip}`));
      },
      async check() {
        const store = await start();
        equal((await store.listUnsaved()).map(({content}) => content.name), ["unsaved"]);
        // The browser can release the files of the crashed page late.
        await until(async () => {
          await store.clean();
          return (await sizeOf(reserved)) === 10_000 && !(await sizeOf(saved)) && !(await sizeOf(old));
        });
        for (const content of [saved, old]) {
          equal((await store.find("x", content)).done, false);
          equal(await receive(store, content.name, content), 0);
          await checkCopy(store, content.name, content);
        }
        equal(await receive(store, "reserved", reserved), 10_000);
        await checkCopy(store, "reserved", reserved);
        store.close();
      },
    });
    for (const step of ["truncate record", "truncate data", "remove record", "remove data"]) {
      equal([step, steps.includes(step)], [step, true]);
    }
  },

  // Records

  async "torn record"(start) {
    const store = await start();
    const content = contentOf("torn", 400_000);
    const texts = [];
    for (const [from, to] of [[0, 134_217], [134_217, 201_326]]) {
      equal((await store.open("a", content, never)).offset, from);
      await send(store, "a", content, from, to);
      store.suspend("a");
      await store.find("a", content);
      const handle = await (await folder()).getFileHandle(`${await keyOf(content)}.json`);
      texts.push(new Uint8Array(await (await handle.getFile()).arrayBuffer()));
    }
    store.close();
    const [before, after] = texts;
    equal(before.length, after.length);
    const read = (bytes) => parse({getSize: () => bytes.length, read: (to) => to.set(bytes)}, content.size);
    const intact = [undefined, 134_217, 201_326];
    equal([read(before).stored, read(after).stored], intact.slice(1));
    let mixed;
    for (let at = 0; at <= before.length; at++) {
      const torn = after.slice();
      torn.set(before.subarray(at), at);
      isOneOf(read(torn)?.stored, intact);
      if (new TextDecoder().decode(torn).includes('"stored":234217,')) mixed = torn;
    }
    // Valid JSON with a count that was never written, in a reserved file.
    equal(JSON.parse(new TextDecoder().decode(mixed)).stored, 234_217);
    const data = new Uint8Array(content.size);
    data.set(bytesOf(content).subarray(0, 134_217));
    await putFile(`${await keyOf(content)}.data`, data);
    await putFile(`${await keyOf(content)}.json`, mixed);
    await complete(start, content, [0]);
  },

  async "record cut in a write"(start) {
    const content = contentOf("cut", 100_000);
    for (let bytes = 0; bytes < 500; bytes += 61) {
      await removeAll();
      const store = await begin(start, content, 90_000);
      await armFault({at: "write record", how: "tear", bytes});
      store.checkpoint();
      await store.find("x", content).catch(() => {});
      equal(await armFault(), ["write record"]);
      store.close();
      await complete(start, content, [0, 60_000, 90_000]);
    }
  },

  async "failed flush of the record"(start) {
    const content = contentOf("record", 100_000);
    const store = await begin(start, content, 90_000);
    await armFault({at: "flush record", how: "fail", times: 10});
    store.checkpoint();
    store.suspend("a");
    await store.find("x", content);
    equal((await armFault()).length >= 2, true);
    equal((await readRecord(content)).stored, 60_000);
    store.close();
    await complete(start, content, [60_000]);
  },

  async "failed write of the record"(start) {
    const content = contentOf("unwritten", 100_000);
    const store = await begin(start, content, 90_000);
    await armFault({at: "write record", how: "fail", times: 10});
    store.checkpoint();
    store.suspend("a");
    await store.find("x", content);
    equal((await armFault()).length >= 2, true);
    store.close();
    await complete(start, content, [60_000]);
  },

  async "failed read after the lock"(start) {
    const store = await start({}, faulty(""));
    const content = contentOf("read", 100_000);
    await store.open("a", content, never);
    await send(store, "a", content, 0, 60_000);
    store.suspend("a");
    await store.find("a", content);
    await armFault({at: "read record", how: "fail"});
    await failsWith(() => store.open("a", content, never), "write");
    equal(await armFault(), ["read record"]);
    equal((await store.open("a", content, never)).offset, 60_000);
  },

  // The start

  async "start that cannot clean up"(start) {
    const content = contentOf("kept", 1000);
    const store = await start({}, faulty("noKeys"));
    equal(store.inMemory, false);
    await receive(store, "a", content);
    await checkCopy(store, "a", content);
    equal(await sizeOf(content), 1000);
  },

  async "start without space for the test"(start) {
    const content = contentOf("kept", 1000);
    const first = await start();
    await receive(first, "a", content);
    first.close();
    const store = await start({}, faulty("shortTest"));
    equal(store.inMemory, false);
    equal((await store.listUnsaved()).map((item) => item.content), [content]);
  },

  // The receiver finishes a file before its last writes are answered.

  async "finish behind a failed write"(start) {
    const store = await start({}, faulty("shortAt=250000"));
    const content = contentOf("short", 400_000);
    await store.open("a", content, never);
    const writes = send(store, "a", content, 0, content.size, 100_000);
    const results = await Promise.allSettled([writes, store.finish("a")]);
    equal(results.map(({reason}) => reason?.reason), ["space", "space"]);
    equal(store.file("a"), undefined);
    store.suspend("a");
    equal(await store.find("a", content), {held: 200_000, done: false});
    equal(await sizeOf(content), 200_000);
    store.close();
    // Nothing holds the pair any more.
    await complete(start, content, [200_000]);
  },

  async "discard behind a failed first write"(start) {
    const store = await start({}, faulty(""));
    const content = contentOf("failed", 1000);
    await store.open("a", content, never);
    await send(store, "a", content, 0, 600);
    await store.open("b", content, never);
    store.suspend("a");
    await store.find("x", content);
    const before = await listFolder();
    await armFault({at: "write record", how: "fail"});
    const write = failsWith(() => store.write("b", new Uint8Array(1)), "write");
    store.discard("b", content);
    await write;
    equal((await store.find("x", content)).held, 600);
    equal(await armFault(), ["write record"]);
    equal(await listFolder(), before);
  },

  async "finish behind a file in use"(start) {
    const store = await start();
    const content = contentOf("used", 1000);
    await store.open("a", content, never);
    const release = await lockFile(content);
    try {
      const results = await Promise.allSettled([send(store, "a", content, 0), store.finish("a")]);
      equal(results.map(({reason}) => reason?.reason), ["inUse", "inUse"]);
      store.suspend("a");
      equal(await store.find("a", content), {held: 0, done: false});
    } finally {
      release();
    }
  },

  // Space

  async "full disk in Firefox"(start) {
    let time = Date.now();
    const removed = [];
    const config = {now: () => time, onRemoved: (ids) => removed.push(...ids)};
    const store = await start(config, faulty(`quota=${3 * mib}&full=NS_ERROR_FILE_NO_DEVICE_SPACE`));
    await receive(store, "saved", contentOf("saved", 2 * mib));
    await store.markSaved(["saved"]);
    await store.open("b", contentOf("large", 6 * mib), never);
    await failsWith(() => store.write("b", new Uint8Array(1)), "space");
    store.suspend("b");
    time += hour / 2;
    await receive(store, "c", contentOf("next", 1_900_000));
    equal(removed, ["saved"]);
  },

  async "rounded space in Safari"(start) {
    // The copies take 4 MiB each, and a file of 8 MiB takes 16 while it is open.
    for (const [quota, names, result, gone] of [
      [15, ["one", "two"], "space", []],
      [20, ["one", "two", "three", "four"], "stored", ["one", "two", "three"]],
    ]) {
      let time = Date.now();
      const removed = [];
      const config = {now: () => time, onRemoved: (ids) => removed.push(...ids)};
      const store = await start(config, faulty(`safari&quota=${quota * mib}`));
      for (const name of names) {
        await receive(store, name, contentOf(name, 4 * mib));
        await store.markSaved([name]);
        time++;
      }
      time += hour / 2;
      await store.open("a", contentOf("large", 8 * mib), never);
      const got = await store.write("a", new Uint8Array(1)).then(() => "stored", ({reason}) => reason);
      equal([quota, got, removed], [quota, result, gone]);
      store.close();
      await removeAll();
    }
  },

  async "resumed file and the question for space"(start) {
    let questions = 0;
    const storage = {
      estimate: async () => ({quota: 100_000, usage: 40_000}),
      persist: async () => questions++,
    };
    const store = await start({storage});
    const content = contentOf("resumed", 90_000);
    await store.open("a", content, never);
    questions = 0;
    await send(store, "a", content, 0, 50_000);
    store.suspend("a");
    await store.find("a", content);
    store.close();
    const again = await start({storage});
    equal((await again.open("a", content, never)).offset, 50_000);
    // The 40,000 bytes of the first are reserved, so 30,000 more fit.
    await again.open("b", contentOf("second", 30_000), never);
    equal(questions, 0);
  },

  // Other tabs

  async "busy pair beside a free one"(start) {
    const first = await start();
    const content = contentOf("pairs", 100_000);
    for (const [id, end] of [["a", 60_000], ["b", 40_000]]) {
      await first.open(id, content, never);
      await send(first, id, content, 0, end);
    }
    for (const id of ["a", "b"]) first.suspend(id);
    await first.find("a", content);
    first.close();
    const store = await start();
    const release = await lockFile(content);
    try {
      equal((await store.open("a", content, never)).offset, 40_000);
      await send(store, "a", content, 40_000);
      await store.finish("a");
      await checkCopy(store, "a", content);
    } finally {
      release();
    }
  },

  async "clean-up of a running tab"(start) {
    const content = contentOf("closed", 50_000);
    const running = await start();
    const first = await start();
    await receive(first, "a", content);
    const {page} = await readRecord(content);
    first.close();
    await until(async () => !(await isHeld(page)));
    await running.clean();
    equal((await readRecord(content)).page, page);
    // A tab that is opened now lists it.
    const next = await start();
    equal((await next.listUnsaved()).map((item) => item.content), [content]);
    // The running tab still takes over what it is asked for.
    const owner = (await readRecord(content)).page;
    next.close();
    await until(async () => !(await isHeld(owner)));
    equal((await running.open("b", content, never)).done, true);
    await checkCopy(running, "b", content);
  },

  async "clean-up of what expired in a closed tab"(start) {
    let time = Date.now();
    const running = await start({now: () => time});
    const first = await start();
    await receive(first, "a", contentOf("expired", 1000));
    first.close();
    time += 8 * 24 * hour;
    await until(async () => {
      await running.clean();
      return Object.keys(await listFolder()).length === 0;
    });
  },

  async "checkpoint during a wait"(start) {
    let time = Date.now();
    const store = await start({now: () => time});
    const content = contentOf("hidden", 100_000);
    await store.open("a", content, never);
    await send(store, "a", content, 0, 60_000);
    // The clean-up waits for the lock of the other page.
    const other = await start();
    await receive(other, "b", contentOf("other", 1000));
    time += 8 * 24 * hour;
    let cleaned = false;
    const cleaning = store.clean().then(() => (cleaned = true));
    store.checkpoint();
    await until(async () => (await readRecord(content).catch(() => ({}))).stored === 60_000);
    equal(cleaned, false);
    await cleaning;
    await checkCopy(other, "b", contentOf("other", 1000));
  },

  // The page lock

  async "lost page lock"(start) {
    for (const silent of [false, true]) {
      const locks = losableLocks();
      try {
        const removed = [];
        const first = await start({onRemoved: (ids) => removed.push(...ids)});
        const contents = [contentOf("one", 1000), contentOf("two", 1000)];
        for (const content of contents) await receive(first, content.name, content);
        const {page} = await readRecord(contents[0]);
        // Nobody else wanted it: the page takes the lock again and loses nothing.
        locks.restore();
        locks.lose(silent);
        if (!silent) await wait(1000);
        if (silent) {
          await until(async () => !(await isHeld(page)));
          dispatchEvent(new PageTransitionEvent("pageshow", {persisted: true}));
        }
        await until(() => isHeld(page));
        await first.clean();
        equal(removed, []);
        await checkCopy(first, "one", contents[0]);
        const second = await start();
        equal(await second.listUnsaved(), []);
        second.close();
        first.close();
        await removeAll();
      } finally {
        locks.restore();
      }
    }
  },

  async "files taken over during a lost page lock"(start) {
    const locks = losableLocks();
    try {
      const removed = [];
      const first = await start({onRemoved: (ids) => removed.push(...ids)});
      const content = contentOf("taken", 1000);
      await receive(first, "a", content);
      const {page} = await readRecord(content);
      locks.restore();
      // The other tab waits for the lock when the page loses it.
      const opening = start();
      await until(async () => (await navigator.locks.query()).pending.some(({name}) => name === page));
      locks.lose();
      const second = await opening;
      const list = await second.listUnsaved();
      equal(list.map((item) => item.content), [content]);
      await until(() => removed.length > 0);
      equal(removed, ["a"]);
      equal(first.file("a"), undefined);
      // The page must not delete what is not its own any more.
      first.discard("a", content);
      await first.clean();
      await checkCopy(second, list[0].id, content);
      equal((await readRecord(content)).done, true);
    } finally {
      locks.restore();
    }
  },
};

export const tests = Object.fromEntries(Object.entries(all).map(([name, run]) => [name, on(run)]));
