// js/download.js with a worker that the test speaks for, and without one.
import {equal, throws} from "../harness/assert.js";
import {createPulls} from "../js/batch.js";
import {createDownloads, memoryLimit} from "../js/download.js";
import {content, createPage, kib, mib, pause, until, watch} from "./downloadDoubles.js";

const file = (size) => ({name: "a.bin", size});

// A worker that announces an address and otherwise only records.
class ScriptWorker {
  messages = [];
  /** What came through the ports, by the order of the downloads. */
  received = [];
  ports = [];
  /** Whether it answers keepalives, as a worker does that has the streams. */
  alive = true;
  silent = false;

  postMessage(message, [port] = []) {
    this.messages.push(message);
    if (this.silent) return;
    if (message.type === "keepalive" && this.alive) this.say("alive");
    if (message.type !== "download") return;
    const received = [];
    port.onmessage = ({data}) => received.push(data);
    this.received.push(received);
    this.ports.push(port);
    port.postMessage({address: `/__download__/${this.ports.length}`});
  }

  say(message) {
    for (const port of this.ports) port.postMessage(message);
  }
}

async function openStream(size) {
  const worker = new ScriptWorker();
  const page = createPage(worker);
  const sink = await page.downloads.open(file(size));
  const [received] = worker.received;
  return {worker, page, sink, received};
}

const lengths = (received) => received.map((data) => data.byteLength ?? data);

// Every pending call and every later one ends with the reason, each once.
async function failsWith(reason, cause) {
  const {worker, page, sink, received} = await openStream(20 * mib);
  const calls = [watch(sink.write(content(0, 5 * mib))), watch(sink.write(content(0, 4))), watch(sink.end())];
  await until(() => received.includes("end"));
  await cause({worker, page, sink});
  await until(() => calls.every(({ends}) => ends > 0));
  sink.abort();
  worker.say({failed: "size"});
  await pause(20);
  equal(calls, calls.map(() => ({state: reason, ends: 1})));
  for (const call of [() => sink.write(content(0, 4)), () => sink.end()]) {
    equal((await throws(call)).reason, reason);
  }
  equal(page.frames, 0);
  const {held} = await navigator.locks.query();
  equal(held.filter(({name}) => name.startsWith("dropDownload")), []);
}

// A page without a worker, and sinks that hold all of their content.
async function openInMemory(count) {
  const page = createPage(null);
  const opening = Array.from({length: count}, (_, i) => page.downloads.open({name: `${i}.bin`, size: 8}));
  await page.pass(10_000);
  const sinks = await Promise.all(opening);
  for (const sink of sinks) await sink.write(content(0, 8));
  return {page, sinks, clicked: () => page.links.map(({download}) => Number.parseInt(download))};
}

// What the user would get from the memory path.
async function handedOver({href}) {
  return new Uint8Array(await (await fetch(href)).arrayBuffer());
}

// Stands for so many bytes without holding them: a Blob takes it for a short text.
const bulk = (length) => ({length, subarray: () => bulk(length)});

// A page without a worker that has just handed over a file of 300 MiB.
async function withALargeFile() {
  const page = createPage(null);
  const opening = page.downloads.open(file(300 * mib));
  await page.pass(10_000);
  const sink = await opening;
  await sink.write(bulk(300 * mib));
  await sink.end();
  return page;
}

export const tests = {
  async announcement() {
    const worker = new ScriptWorker();
    const page = createPage(worker);
    equal(page.downloads.mode, undefined);
    const sink = await page.downloads.open({name: "a.txt", size: 5});
    equal([page.downloads.mode, page.modes], ["stream", ["stream"]]);
    const [{lock, ...message}] = worker.messages;
    equal(message, {type: "download", name: "a.txt", size: 5});
    const held = async () => (await navigator.locks.query()).held.map(({name, mode}) => [name, mode]);
    equal(new Map(await held()), new Map([[lock, "exclusive"], ["dropDownloads", "shared"]]));
    sink.abort();
    await pause(20);
    equal(await held(), []);
  },

  async limitOfUnreadBytes() {
    const {worker, page, sink} = await openStream(20 * mib);
    await sink.write(content(0, 4 * mib - 4));
    const full = watch(sink.write(content(0, 4)));
    const more = watch(sink.write(content(0, 4)));
    await pause(20);
    equal([full.state, more.state], ["pending", "pending"]);
    worker.say({ack: 4}); // exactly 4 MiB are left
    await pause(20);
    equal(full.state, "pending");
    worker.say({ack: 4});
    await until(() => full.state === "done" && more.state === "done");
    page.downloads.close();
  },

  // Many tiny parts cost more than their bytes.
  async limitOfUnreadParts() {
    const {worker, page, sink, received} = await openStream(20 * mib);
    const writes = Array.from({length: 5000}, () => watch(sink.write(new Uint8Array(1))));
    const done = () => writes.filter(({state}) => state === "done").length;
    await until(() => received.length === 5000);
    equal(done(), 1024);
    for (let left = 5000; left > 1025; left--) worker.say({ack: 1});
    await pause(20);
    equal(done(), 1024);
    worker.say({ack: 1}); // exactly 1,024 are left
    await until(() => done() === 5000);
    const next = watch(sink.write(new Uint8Array(1)));
    await pause(20);
    equal(next.state, "pending");
    worker.say({ack: 1});
    await until(() => next.state === "done");
    page.downloads.close();
  },

  async chunksAreCut() {
    const {page, sink, received} = await openStream(20 * mib);
    const chunk = content(0, 600 * kib);
    await sink.write(chunk);
    await sink.write(chunk.subarray(4, 12)); // a view of a larger buffer
    await until(() => received.length === 4);
    equal(lengths(received), [256 * kib, 256 * kib, 88 * kib, 8]);
    equal(new Uint8Array(await new Blob(received).arrayBuffer()), new Uint8Array(await new Blob([chunk, chunk.subarray(4, 12)]).arrayBuffer()));
    equal(chunk.length, 600 * kib);
    page.downloads.close();
  },

  // As behind an open dialog: everything is sent, and nothing is read.
  async abortAfterTheEnd() {
    const {page, sink, received} = await openStream(8);
    await sink.write(content(0, 8));
    const end = watch(sink.end());
    await until(() => received.length === 2);
    sink.abort();
    await until(() => received.length === 3 && end.state === "aborted");
    equal([received[2], page.frames], ["abort", 0]);
  },

  async frameComesWithTheFirstChunk() {
    const {worker, page, sink} = await openStream(8);
    await sink.write(new Uint8Array(0));
    equal(page.opened, []);
    await sink.write(content(0, 4));
    await sink.write(content(4, 8));
    equal(page.opened, ["/__download__/1"]);
    const end = watch(sink.end());
    await pause(20);
    equal([end.state, page.frames], ["pending", 1]);
    worker.say("done");
    await until(() => end.state === "done");
    // The browser may still need the frame.
    await page.pass(599_999);
    equal([page.opened.length, page.frames], [1, 1]);
    await page.pass(1);
    equal(page.frames, 0);
  },

  // The worker holds the last part back until the end, so the browser would wait for
  // its first byte, and an abort would then make Firefox show a dialog.
  async frameOfAFileWithOnePart() {
    const {page, sink} = await openStream(8);
    await sink.write(content(0, 8));
    equal(page.opened, []);
    void sink.end().catch(() => {});
    equal(page.opened, ["/__download__/1"]);
    page.downloads.close();
  },

  async emptyFile() {
    const {worker, page, sink, received} = await openStream(0);
    const end = watch(sink.end());
    equal(page.opened, ["/__download__/1"]);
    await until(() => received.length === 1);
    equal(received, ["end"]);
    worker.say("done");
    await until(() => end.state === "done");
  },

  // The worker fails it before its first byte, and Firefox would show a dialog.
  async noFrameForAFileThatIsKnownToBeCut() {
    for (const bytes of [0, 12]) {
      const {worker, page, sink, received} = await openStream(8);
      if (bytes) await sink.write(content(0, bytes));
      const end = watch(sink.end());
      await until(() => received.includes("end"));
      worker.say({failed: "size"});
      await until(() => end.state !== "pending");
      equal([page.opened, end.state, await sink.closed, page.modes], [[], "size", "size", ["stream"]]);
    }
  },

  // The browser may wait for the user for as long as it likes.
  async endWaitsForDone() {
    const {worker, page, sink} = await openStream(4);
    await sink.write(content(0, 4));
    const end = watch(sink.end());
    worker.say({ack: 4});
    await page.pass(600_000);
    equal(end.state, "pending");
    worker.say("done");
    await until(() => end.state === "done");
    await sink.end();
    sink.abort();
    await sink.end();
    await throws(() => sink.write(content(0, 4)), /TypeError/);
  },

  canceled: () => failsWith("canceled", ({worker}) => worker.say({failed: "canceled"})),
  refused: () => failsWith("refused", ({worker}) => worker.say({failed: "refused"})),
  size: () => failsWith("size", ({worker}) => worker.say({failed: "size"})),
  aborted: () => failsWith("aborted", ({sink}) => sink.abort()),
  pageIsHidden: () => failsWith("aborted", ({page}) => page.hide()),
  closed: () => failsWith("aborted", ({page}) => page.downloads.close()),
  workerIsReplaced: () => failsWith("worker", ({page}) => page.control(new ScriptWorker())),
  workerDies: () => failsWith("worker", async ({worker, page}) => {
    worker.alive = false;
    await page.pass(30_000);
  }),

  // While the sender is silent, nothing else would tell of the end.
  async closedWithoutACall() {
    for (const [reason, cause] of [
      ["canceled", ({worker}) => worker.say({failed: "canceled"})],
      ["refused", ({worker}) => worker.say({failed: "refused"})],
      ["size", ({worker}) => worker.say({failed: "size"})],
      ["worker", ({page}) => page.control(new ScriptWorker())],
      ["worker", async ({worker, page}) => {
        worker.alive = false;
        await page.pass(30_000);
      }],
      ["aborted", ({page}) => page.hide()],
    ]) {
      const stream = await openStream(8);
      await stream.sink.write(content(0, 4));
      const closed = watch(stream.sink.closed);
      await pause(20);
      equal(closed.state, "pending");
      await cause(stream);
      equal(await stream.sink.closed, reason);
      equal(closed, {state: "done", ends: 1});
    }
  },

  async closedAfterTheEnd() {
    const {worker, sink} = await openStream(4);
    await sink.write(content(0, 4));
    const end = watch(sink.end());
    const closed = watch(sink.closed);
    await pause(20);
    equal(closed.state, "pending");
    worker.say("done");
    equal(await sink.closed, undefined);
    sink.abort();
    await pause(20);
    equal([await sink.closed, end.state], [undefined, "done"]);
  },

  async closedByTheFirstReason() {
    const {worker, sink} = await openStream(8);
    worker.say({failed: "canceled"});
    sink.abort();
    await pause(20);
    equal(await sink.closed, "aborted"); // the message was still on its way
    const other = await openStream(8);
    other.worker.say({failed: "canceled"});
    await pause(20);
    other.sink.abort();
    equal(await other.sink.closed, "canceled");
  },

  async closedInMemory() {
    const downloads = createDownloads({serviceWorker: null, document: {createElement: () => ({click() {}})}});
    const open = () => downloads.open(file(8));
    const [whole, aborted, long, short] = [await open(), await open(), await open(), await open()];
    await whole.write(content(0, 8));
    await whole.end();
    aborted.abort();
    await Promise.allSettled([long.write(content(0, 12)), short.end()]);
    equal(await Promise.all([whole, aborted, long, short].map(({closed}) => closed)), [undefined, "aborted", "size", "size"]);
    downloads.close();
  },

  async abortReachesTheWorker() {
    const {sink, received} = await openStream(8);
    await sink.write(content(0, 4));
    sink.abort();
    await until(() => received.length === 2);
    equal(received[1], "abort");
  },

  // At most 30 seconds after the last sign, and not much earlier.
  async silenceOfTheWorker() {
    const {worker, page, sink} = await openStream(8);
    await page.pass(35_000);
    worker.alive = false; // the last sign was at 30 seconds
    const write = watch(sink.write(content(0, 8)));
    const end = watch(sink.end());
    await page.pass(24_000);
    equal(end.state, "pending");
    await page.pass(1000);
    equal([write.state, end.state], ["done", "worker"]);
  },

  // A timer of a hidden page runs once a minute, and the one of a sleeping computer
  // hours late: then the worker had no time to answer. So only questions count.
  async lateTimers() {
    const worker = new ScriptWorker();
    let next;
    const downloads = createDownloads({
      serviceWorker: createPage(worker).serviceWorker,
      window: new EventTarget(),
      document: {createElement: () => ({remove() {}}), body: {append() {}}},
      timers: {setTimeout: (run) => void (next = run), clearTimeout() {}},
    });
    const sink = await downloads.open(file(8));
    const end = watch(sink.end());
    const passes = async (alive) => {
      worker.alive = alive;
      next();
      await pause(30);
      return end.state;
    };
    equal(await passes(false), "pending");
    equal(await passes(true), "pending");
    equal(await passes(false), "pending");
    equal(await passes(false), "pending");
    equal(await passes(false), "worker");
  },

  async keepalive() {
    const {worker, page, sink} = await openStream(8);
    const count = () => worker.messages.filter(({type}) => type === "keepalive").length;
    await page.pass(60_000);
    equal(count(), 6);
    sink.abort();
    await page.pass(60_000);
    equal(count(), 6);
  },

  // As after a reload with Shift in Firefox: the server answers in place of the
  // worker, and its policy lets no page read the answer in a frame.
  async frameLoadsTheAnswerOfTheServer() {
    for (const answer of [null, {body: {textContent: "404 page not found\n"}}]) {
      const {worker, page, sink} = await openStream(8);
      await sink.write(content(0, 4));
      const [write, end] = [watch(sink.write(content(4, 8))), watch(sink.end())];
      page.load(answer);
      equal([page.modes, page.frames], [["stream", "memory"], 0]);
      equal(await sink.closed, "refused");
      await until(() => end.state !== "pending");
      equal([write.state, end.state], ["done", "refused"]);

      const small = await page.downloads.open(file(8));
      await small.write(content(0, 8));
      await small.end();
      equal(await handedOver(page.links[0]), content(0, 8));
      equal((await throws(() => page.downloads.open(file(memoryLimit + 1)))).reason, "memory");
      equal([worker.ports.length, page.opened.length], [1, 1]);

      page.control(new ScriptWorker());
      equal(page.modes, ["stream", "memory", "stream"]);
      (await page.downloads.open(file(memoryLimit + 1))).abort();
    }
  },

  // The worker itself answers 404 without content for an address that it has
  // dropped, and a browser could tell of the empty document before the download.
  async frameWithoutAnAnswerOfTheServer() {
    for (const load of [() => {}, (page) => page.load({body: {textContent: ""}})]) {
      const {worker, page, sink} = await openStream(8);
      await sink.write(content(0, 4));
      load(page);
      await sink.write(content(4, 8));
      const end = watch(sink.end());
      await pause(20);
      equal([end.state, page.frames, page.modes], ["pending", 1, ["stream"]]);
      worker.say("done");
      await until(() => end.state === "done");
      page.load(null); // nothing that happens to the frame later counts
      equal([page.downloads.mode, await sink.closed], ["stream", undefined]);
    }
  },

  // The worker for version 1 does not know downloads, and ours replaces it.
  async workerThatDoesNotAnswer() {
    const old = new ScriptWorker();
    old.silent = true;
    const page = createPage(old);
    const sink = page.downloads.open(file(8));
    await until(() => old.messages.length === 1);
    const worker = new ScriptWorker();
    page.control(worker);
    await (await sink).write(content(0, 8));
    equal([page.downloads.mode, worker.received.length], ["stream", 1]);
    page.downloads.close();
  },

  // A new worker holds the lock of the streams until it has taken over. What the
  // old one is told then would be lost.
  async workerThatIsAboutToChange() {
    const [old, worker] = [new ScriptWorker(), new ScriptWorker()];
    const page = createPage(old);
    const activated = Promise.withResolvers();
    const held = Promise.withResolvers();
    void navigator.locks.request("dropDownloads", () => {
      held.resolve();
      return activated.promise;
    });
    await held.promise;
    const open = watch(page.downloads.open(file(8)));
    await pause(30);
    equal([open.state, old.messages], ["pending", []]);
    page.control(worker);
    activated.resolve();
    await until(() => open.state === "done");
    equal([old.messages.length, worker.received.length], [0, 1]);
    page.downloads.close();
  },

  // As after a sleep of the computer: the timer is due before the answer is read.
  async workerThatAnswersLate() {
    const worker = new ScriptWorker();
    const page = createPage(worker);
    for (let i = 0; i < 3; i++) {
      worker.silent = true;
      const silent = page.downloads.open(file(memoryLimit + 1));
      const [small, large] = [watch(page.downloads.open(file(8))), watch(silent)];
      await until(() => worker.messages.length === 3 * i + 2);
      await page.pass(9999);
      equal([small.state, large.state], ["pending", "pending"]);
      await page.pass(1);
      // The first is in memory now, the second too large for that.
      equal([small.state, large.state], ["done", "memory"]);
      worker.silent = false;
      (await page.downloads.open(file(memoryLimit + 1))).abort();
      equal([worker.received.length, page.modes], [i + 1, ["stream"]]);
    }
    page.downloads.close();
  },

  async workerThatNeverAnswers() {
    const worker = new ScriptWorker();
    worker.silent = true;
    const page = createPage(worker);
    for (const modes of [["stream"], ["stream", "memory"]]) {
      const asked = worker.messages.length;
      const open = watch(page.downloads.open(file(8)));
      await until(() => worker.messages.length === asked + 1);
      await page.pass(10_000);
      equal([open.state, page.modes], ["done", modes]);
    }
    await page.downloads.open(file(8));
    equal(worker.messages.length, 2); // it is not asked again
    page.control(new ScriptWorker());
    equal(page.downloads.mode, "stream");
  },

  async workerThatComesLate() {
    const page = createPage(null);
    const open = watch(page.downloads.open(file(8)));
    await page.pass(3000);
    equal(open.state, "pending");
    equal(page.modes, []);
    page.control(new ScriptWorker());
    await until(() => open.state === "done");
    equal(page.modes, ["stream"]);
    page.downloads.close();
  },

  async workerThatComesTooLate() {
    const page = createPage(null);
    const first = watch(page.downloads.open(file(8)));
    await page.pass(9999);
    equal([first.state, page.modes], ["pending", []]);
    await page.pass(1);
    equal([first.state, page.modes], ["done", ["memory"]]);
    await page.downloads.open(file(8)); // without another wait
    await page.pass(2000);
    page.control(new ScriptWorker());
    equal(page.modes, ["memory", "stream"]);
    await page.downloads.open(file(8));
    equal(page.serviceWorker.controller.received.length, 1);
    page.downloads.close();
  },

  async noServiceWorkers() {
    const downloads = createDownloads({serviceWorker: null});
    await downloads.open(file(8));
    equal(downloads.mode, "memory");
    downloads.close();
  },

  async closeWhileOpening() {
    const page = createPage(null);
    const open = watch(page.downloads.open(file(8)));
    page.downloads.close();
    await page.pass(10_000);
    equal(open.state, "aborted");
    equal((await throws(() => page.downloads.open(file(8)))).reason, "aborted");
  },

  async memory() {
    const page = createPage(null);
    const opening = page.downloads.open({name: "ação.html", size: mib});
    await page.pass(10_000);
    const sink = await opening;
    const chunk = content(0, mib / 2);
    await sink.write(chunk);
    chunk.set(content(mib / 2, mib)); // the sink has its own copy
    await sink.write(chunk);
    equal(page.links, []);
    await sink.end();
    await sink.end();
    equal(page.links.length, 1);
    const [link] = page.links;
    equal(link.download, "ação.html");
    equal((await (await fetch(link.href)).blob()).type, "application/octet-stream");
    equal(await handedOver(link), content(0, mib));
    await page.pass(59_999);
    await handedOver(link);
    const revoked = [];
    const {revokeObjectURL} = URL;
    URL.revokeObjectURL = (url) => revoked.push(url);
    await page.pass(1);
    Object.assign(URL, {revokeObjectURL});
    equal(revoked, [link.href]);
    await throws(() => sink.write(chunk), /TypeError/);
  },

  async memoryOfTinyChunks() {
    // Tiny ones alone, more than a buffer of them, and large ones between them.
    const single = Array(100_000).fill(1);
    for (const [lengths, most] of [
      [single, 1],
      [[...single, ...Array(50).fill(60 * kib)], 14],
      [[1, 2, 64 * kib, 3, mib, 64 * kib - 1, 2], 5],
    ]) {
      const size = lengths.reduce((sum, length) => sum + length, 0);
      const whole = content(0, Math.ceil(size / 4) * 4).subarray(0, size);
      const page = createPage(null);
      const opening = page.downloads.open(file(size));
      await page.pass(10_000);
      const sink = await opening;
      const pieces = [];
      const {Blob} = globalThis;
      globalThis.Blob = class extends Blob {
        constructor(parts, options) {
          super(parts, options);
          pieces.push(parts.length);
        }
      };
      try {
        let at = 0;
        for (const length of lengths) {
          await sink.write(whole.subarray(at, at + length));
          at += length;
        }
        await sink.end();
      } finally {
        globalThis.Blob = Blob;
      }
      const held = pieces.pop();
      equal([held <= most, pieces.length], [true, held]);
      equal(await handedOver(page.links[0]), whole);
    }
  },

  // Chrome takes ten clicks within a second and drops the others without a word.
  async memoryHandsOverOneAtATime() {
    const {page, sinks, clicked} = await openInMemory(13);
    const ends = sinks.map((sink) => watch(sink.end()));
    const closed = sinks.map((sink) => watch(sink.closed));
    const seen = (list) => list.filter(({state}) => state === "done").length;
    for (let count = 1; count <= 13; count++) {
      await pause();
      equal([clicked().length, seen(ends), seen(closed)], [count, count, count]);
      await page.pass(199);
      equal([clicked().length, seen(ends), seen(closed)], [count, count, count]);
      await page.pass(1);
    }
    equal(clicked(), sinks.map((_, i) => i));
    for (const link of page.links) equal(await handedOver(link), content(0, 8));
    equal(await Promise.all(sinks.map((sink) => sink.closed)), sinks.map(() => undefined));
  },

  async memoryPauseAfterTheLastClick() {
    const {page, sinks: [first, second, third], clicked} = await openInMemory(3);
    await first.end();
    await page.pass(150);
    const end = watch(second.end());
    await page.pass(49);
    equal([clicked(), end.state], [[0], "pending"]);
    await page.pass(1);
    equal([clicked(), end.state], [[0, 1], "done"]);
    await page.pass(200);
    void third.end();
    equal(clicked(), [0, 1, 2]); // nothing was handed over for 200 ms
  },

  async abortInTheQueue() {
    const {page, sinks, clicked} = await openInMemory(4);
    const ends = sinks.map((sink) => watch(sink.end()));
    const again = watch(sinks[1].end());
    sinks[1].abort();
    sinks[0].abort(); // it was handed over
    equal(await sinks[1].closed, "aborted");
    await pause();
    equal([again, ends[1]], Array(2).fill({state: "aborted", ends: 1}));
    equal((await throws(() => sinks[1].end())).reason, "aborted");
    await page.pass(200);
    equal(clicked(), [0, 2]); // the next one does not wait for the gap
    await page.pass(200);
    equal([clicked(), ends.map(({state}) => state)], [[0, 2, 3], ["done", "aborted", "done", "done"]]);
  },

  async closeWithAQueue() {
    for (const act of [(page) => page.downloads.close(), (page) => page.hide()]) {
      const {page, sinks, clicked} = await openInMemory(3);
      const ends = sinks.map((sink) => watch(sink.end()));
      act(page);
      equal(await Promise.all(sinks.map((sink) => sink.closed)), [undefined, "aborted", "aborted"]);
      await page.pass(1000);
      equal([clicked(), ends.map(({state}) => state)], [[0], ["done", "aborted", "aborted"]]);
    }
  },

  async memoryOfAnEmptyFile() {
    const page = createPage(null);
    const opening = page.downloads.open(file(0));
    await page.pass(10_000);
    await (await opening).end();
    equal((await handedOver(page.links[0])).length, 0);
  },

  async memoryLimit() {
    equal(memoryLimit, 512 * mib);
    const page = createPage(null);
    const large = watch(page.downloads.open(file(memoryLimit + 1)));
    await page.pass(10_000);
    equal(large.state, "memory");
    await page.downloads.open(file(memoryLimit));
  },

  // The browser holds what was handed over until its address is revoked.
  async memoryWaitsForRoom() {
    const page = await withALargeFile();
    const large = watch(page.downloads.open(file(212 * mib + 1)));
    // These fit, up to exactly the limit, and do not wait behind the large one.
    for (const size of [8, 8, 8, 212 * mib - 24]) {
      const sink = await page.downloads.open(file(size));
      await sink.write(bulk(size));
      void sink.end();
      await page.pass(200);
    }
    await page.pass(59_199);
    equal([large.state, page.links.length], ["pending", 5]);
    await page.pass(1); // the first address is revoked
    equal(large.state, "done");
    page.downloads.close();
  },

  async closeWhileWaitingForRoom() {
    for (const act of [(page) => page.downloads.close(), (page) => page.hide()]) {
      const page = await withALargeFile();
      const open = watch(page.downloads.open(file(300 * mib)));
      await page.pass(1000);
      equal(open.state, "pending");
      act(page);
      await pause();
      equal(open, {state: "aborted", ends: 1});
      await page.pass(60_000);
      equal([open.ends, page.links.length], [1, 1]);
    }
  },

  // What was pulled next begins at once, and nothing counts for the one that ended.
  async endWhileWaitingForRoom() {
    for (const act of [(pulls) => pulls.abort(["large"], "available"), (pulls) => pulls.linkLost()]) {
      const page = await withALargeFile();
      const ended = [];
      const pulls = createPulls({open: page.downloads.open, now: () => 0, onEnd: ([{id, state}]) => ended.push([id, state])});
      const send = (id, size) => {
        pulls.pull([{id, name: id, size, mtime: 0}]);
        return watch(pulls.write(id, bulk(size)));
      };
      const isTaken = send("large", 300 * mib);
      await page.pass(1000);
      equal([isTaken.state, ended], ["pending", []]);
      act(pulls);
      await pause();
      equal([isTaken.state, ended], ["done", [["large", "available"]]]);
      send("small", 212 * mib);
      pulls.end("small");
      await until(() => ended.length === 2);
      equal([ended[1], page.links.length], [["small", "done"], 2]);
      await page.pass(60_000);
      send("next", memoryLimit);
      pulls.end("next");
      await until(() => ended.length === 3);
      equal([ended[2], page.links.length], [["next", "done"], 3]);
      page.downloads.close();
    }
  },

  async memoryHandsNothingOver() {
    const page = createPage(null);
    const opening = page.downloads.open(file(8));
    await page.pass(10_000);
    const open = () => page.downloads.open(file(8));
    for (const [reason, act] of [
      ["aborted", (sink) => sink.abort()],
      ["aborted", () => page.hide()],
      ["size", (sink) => sink.end()],
      ["size", (sink) => sink.write(content(0, 8))],
    ]) {
      const sink = await open();
      await sink.write(content(0, 4));
      await Promise.allSettled([act(sink)]);
      equal((await throws(() => sink.write(content(4, 8)))).reason, reason);
      equal((await throws(() => sink.end())).reason, reason);
    }
    await opening;
    page.downloads.close();
    equal(page.links, []);
  },
};
