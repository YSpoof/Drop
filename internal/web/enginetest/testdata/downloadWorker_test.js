// worker/downloads.js in a page, joined with js/download.js. The test is the
// browser that asks for the addresses.
import {equal, throws} from "../harness/assert.js";
import {createDownloads} from "../../../worker/downloads.js";
import {content, createPage, kib, mib, pause, until, watch} from "./downloadDoubles.js";

function join() {
  const worker = {
    postMessage(message, [port] = []) {
      if (message.type === "download") answers.announce(message, port);
      else answers.answerKeepalive();
    },
  };
  const page = createPage(worker);
  const answers = createDownloads({timers: page.timers});
  return {page, answers, open: (size, more) => page.downloads.open({name: "a.bin", size, ...more})};
}

// Reads the stream as a browser does, one chunk at a time.
function readerOf({page, answers}) {
  return answers.answer(page.opened.at(-1)).body.getReader();
}

// The chunks up to the end, and how the browser would see it.
async function readAll(reader) {
  const parts = [];
  try {
    for (;;) {
      const {done, value} = await reader.read();
      if (done) return {parts, end: "closed"};
      parts.push(value);
    }
  } catch (error) {
    return {parts, end: `error: ${error.message}`};
  }
}

// The worker's side of one download, which the test speaks to without a page.
async function announce(size, more) {
  const answers = createDownloads();
  const {port1: port, port2} = new MessageChannel();
  const messages = [];
  port.onmessage = ({data}) => messages.push(data);
  const over = Promise.withResolvers();
  const lock = `dropDownload-${crypto.randomUUID()}`;
  const held = Promise.withResolvers();
  void navigator.locks.request(lock, () => {
    held.resolve();
    return over.promise;
  });
  await held.promise;
  answers.announce({name: "a", size, lock, ...more}, port2);
  await until(() => messages.length === 1);
  return {answers, port, messages, leave: over.resolve};
}

const bytesOf = async (parts) => new Uint8Array(await new Blob(parts).arrayBuffer());

export const tests = {
  async wholeFile() {
    const site = join();
    const sink = await site.open(mib);
    await sink.write(content(0, mib / 2));
    const reading = readAll(readerOf(site));
    await sink.write(content(mib / 2, mib));
    await sink.end();
    const {parts, end} = await reading;
    equal([end, parts.length], ["closed", 4]);
    equal(await bytesOf(parts), content(0, mib));
  },

  async emptyFile() {
    const site = join();
    const sink = await site.open(0);
    const end = watch(sink.end());
    await pause(30);
    equal(end.state, "pending"); // no browser has asked for it
    equal(await readAll(readerOf(site)), {parts: [], end: "closed"});
    await until(() => end.state === "done");
  },

  async emptyFileThatIsNeverFetched() {
    const site = join();
    const sink = await site.open(0);
    const end = watch(sink.end());
    await pause(20);
    await site.page.pass(59_999);
    equal(end.state, "pending");
    await site.page.pass(1);
    await until(() => end.state === "refused");
  },

  // A page that is told of the end before the browser has asked for more than the
  // last chunk would call a download done that the browser can still give up.
  async nothingMovesBeforeTheBrowserReads() {
    const site = join();
    const sink = await site.open(8);
    await sink.write(content(0, 8));
    const end = watch(sink.end());
    const reader = readerOf(site);
    await pause(30);
    equal(end.state, "pending");
    await reader.read();
    await pause(30);
    equal(end.state, "pending");
    equal((await reader.read()).done, true);
    await until(() => end.state === "done");
  },

  async unreadBytesHoldThePageBack() {
    const site = join();
    const sink = await site.open(8 * mib);
    const write = watch(sink.write(content(0, 4 * mib)));
    const reader = readerOf(site);
    await pause(30);
    equal(write.state, "pending");
    equal((await reader.read()).value.length, 256 * kib);
    await until(() => write.state === "done");
    sink.abort();
  },

  async endTooEarly() {
    const site = join();
    const sink = await site.open(12);
    await sink.write(content(0, 8));
    const reader = readerOf(site);
    await reader.read();
    const end = watch(sink.end());
    equal(await readAll(reader), {parts: [], end: "error: size"});
    await until(() => end.state === "size");
  },

  async tooManyBytes() {
    const site = join();
    const sink = await site.open(12);
    await sink.write(content(0, 8));
    const reading = readAll(readerOf(site));
    await sink.write(content(0, 8));
    const end = watch(sink.end());
    equal((await reading).end, "error: size");
    await until(() => end.state === "size");
  },

  // Every comparison with such a size is false, also the one that finds a cut file.
  async sizeIsNoNumber() {
    for (const size of [NaN, undefined, -1, 1.5, "8", Infinity]) {
      const {messages, leave} = await announce(size);
      equal(messages, [{failed: "size"}]);
      leave();
      const site = join();
      equal((await throws(() => site.open(size))).reason, "size");
    }
  },

  async partThatIsNoArrayBuffer() {
    for (const part of [content(0, 8), "text", null, 8, {byteLength: 8}]) {
      const {answers, port, messages, leave} = await announce(8);
      const reading = readAll(answers.answer(messages[0].address).body.getReader());
      port.postMessage(part);
      port.postMessage("end");
      equal(await reading, {parts: [], end: "error: size"});
      await until(() => messages.length > 1);
      equal(messages.slice(1), [{failed: "size"}]);
      leave();
    }
  },

  async abortOfThePage() {
    const site = join();
    const sink = await site.open(12);
    await sink.write(content(0, 8));
    const reading = readAll(readerOf(site));
    await pause(30);
    sink.abort();
    equal((await reading).end, "error: aborted");
  },

  async abortAfterTheEnd() {
    const site = join();
    const sink = await site.open(8);
    await sink.write(content(0, 8));
    const end = watch(sink.end());
    const reader = readerOf(site);
    await reader.read(); // all bytes, but not the end
    sink.abort();
    await pause(30);
    equal(await readAll(reader), {parts: [], end: "error: aborted"});
    equal(end.state, "aborted");
  },

  // Only the lock tells it: the page says nothing.
  async pageIsGone() {
    const {answers, port, messages, leave} = await announce(12);
    port.postMessage(content(0, 8).buffer);
    const reading = readAll(answers.answer(messages[0].address).body.getReader());
    await until(() => messages.length === 2);
    leave();
    equal((await reading).end, "error: aborted");
  },

  async canceledByTheUser() {
    const site = join();
    const sink = await site.open(8 * mib);
    const write = watch(sink.write(content(0, 5 * mib)));
    const reader = readerOf(site);
    await reader.read();
    await reader.cancel();
    await until(() => write.state === "canceled");
  },

  // Firefox runs cancel only at the next part, so there has to be one after "end".
  async lastPartWaitsForTheEnd() {
    const {answers, port, messages, leave} = await announce(12);
    const reader = answers.answer(messages[0].address).body.getReader();
    port.postMessage(content(0, 8).buffer);
    port.postMessage(content(8, 12).buffer);
    equal((await reader.read()).value, content(0, 8));
    const last = reader.read();
    const read = watch(last);
    await pause(30);
    equal([read.state, messages.slice(1)], ["pending", [{ack: 8}]]);
    port.postMessage("end");
    equal((await last).value, content(8, 12));
    equal((await reader.read()).done, true);
    await until(() => messages.at(-1) === "done");
    leave();
  },

  async canceledBeforeTheEnd() {
    const site = join();
    const sink = await site.open(12);
    await sink.write(content(0, 8));
    await sink.write(content(8, 12));
    const reader = readerOf(site);
    await reader.read();
    await reader.cancel();
    equal((await throws(() => sink.end())).reason, "canceled");
  },

  async neverFetched() {
    const site = join();
    const sink = await site.open(8);
    await site.page.pass(300_000); // the page has no bytes yet
    await sink.write(content(0, 4));
    await pause(20);
    await site.page.pass(59_999);
    const end = watch(sink.write(content(4, 8)).then(() => sink.end()));
    await pause(20);
    equal(end.state, "pending");
    await site.page.pass(1);
    await until(() => end.state === "refused");
    equal(site.answers.answer(site.page.opened[0]).status, 404);
  },

  // The page opens the address only when the browser can get a part of the file.
  async onePartWaitsForTheEnd() {
    const site = join();
    const sink = await site.open(8);
    await sink.write(content(0, 8));
    await pause(20);
    await site.page.pass(300_000);
    const end = watch(sink.end());
    await pause(20);
    await site.page.pass(59_999);
    equal(end.state, "pending");
    await site.page.pass(1);
    await until(() => end.state === "refused");
  },

  // The browser asked, and then waits for the user.
  async fetchedAndNotRead() {
    const site = join();
    const sink = await site.open(8);
    await sink.write(content(0, 8));
    const end = watch(sink.end());
    const reader = readerOf(site);
    await site.page.pass(600_000);
    equal(end.state, "pending");
    await readAll(reader);
    await until(() => end.state === "done");
  },

  async addressServesOnce() {
    const site = join();
    const sink = await site.open(8);
    await sink.write(content(0, 4));
    const [address] = site.page.opened;
    equal(site.answers.isDownload(address), true);
    equal(site.answers.answer(address).status, 200);
    equal(site.answers.answer(address).status, 404);
    equal(site.answers.answer("/__download__/unknown").status, 404);
    sink.abort();
  },

  async headers() {
    const site = join();
    const headersOf = async (name) => {
      const sink = await site.open(8, {name});
      await sink.write(content(0, 4));
      const {headers} = site.answers.answer(site.page.opened.at(-1));
      sink.abort();
      return Object.fromEntries(headers);
    };
    equal(await headersOf(`ação "1" 🎉 it's (a).pdf`), {
      "cache-control": "no-store",
      "content-disposition": `attachment; filename="a_o _1_ _ it's (a).pdf"; ` +
        "filename*=UTF-8''a%C3%A7%C3%A3o%20%221%22%20%F0%9F%8E%89%20it%27s%20%28a%29.pdf",
      "content-length": "8",
      "content-security-policy": "default-src 'none'",
      "content-type": "application/octet-stream",
      "x-content-type-options": "nosniff",
    });
    // Half of an emoji and a line break are no reason to fail.
    equal((await headersOf("\ud83c\n"))["content-disposition"], `attachment; filename="_"; filename*=UTF-8''%EF%BF%BD%0A`);
  },

  // The answer is in a frame of the site, and the other device would choose its type.
  async typeOfThePeer() {
    for (const mime of ["text/html", "multipart/x-mixed-replace; boundary=a"]) {
      const {answers, messages, leave} = await announce(8, {mime});
      equal(answers.answer(messages[0].address).headers.get("Content-Type"), "application/octet-stream");
      leave();
    }
  },
};
