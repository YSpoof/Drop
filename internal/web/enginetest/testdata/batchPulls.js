// The cases of batch_test.js for the files of one pull. batch_test.go also calls
// pullZip, and reads what it returns with Go's archive/zip.
import {equal} from "../harness/assert.js";
import {createPulls, planDownload} from "../js/batch.js";
import {createDownloadDouble, namesIn} from "./downloadDouble.js";
import {settle} from "./memLink.js";

const now = new Date(2026, 11, 25, 15, 30).getTime();
const ids = (count) => Array.from({length: count}, (_, i) => `f${i}`);
const mtime = new Date(2019, 0, 2, 3, 4, 6).getTime();

const encoder = new TextEncoder();

// Offered files with a content of their own, by their names.
const filesOf = (names) => names.map((name, i) => {
  const data = encoder.encode(`content ${i}`);
  return {id: `f${i}`, name, size: data.length, mtime, data};
});
const folder = (count) => filesOf(Array.from({length: count}, (_, i) => `photos/${i}.jpg`));

// Pulls into the double, with the outcomes of the downloads that are over.
function startPulls() {
  const double = createDownloadDouble();
  const ended = [];
  const causes = [];
  const pulls = createPulls({
    open: double.downloads.open,
    now: () => now,
    onEnd(outcomes, cause) {
      ended.push(outcomes);
      causes.push(cause);
    },
  });
  const receive = (files) => files.map(({id, data}) => {
    const taken = pulls.write(id, data);
    pulls.end(id);
    return taken;
  });
  return {...double, pulls, ended, causes, receive};
}

const done = (id) => ({id, state: "done"});
const available = (id) => ({id, state: "available"});
const interrupted = (id) => ({id, state: "available", reason: "interrupted"});

function base64(data) {
  let text = "";
  for (const byte of data) text += String.fromCharCode(byte);
  return btoa(text);
}

/** A zip that a pull wrote in uneven chunks, and what Go has to find in it. */
export async function pullZip() {
  const files = filesOf(["photos/a.txt", "photos/A.txt", "photos/férias/é.txt", "photos/empty"]);
  files[2].data = Uint8Array.from({length: 70_000}, (_, i) => i * 7);
  files[3].data = new Uint8Array(0);
  for (const file of files) file.size = file.data.length;
  const {pulls, opened, ended} = startPulls();
  pulls.pull(files);
  for (const {id, data} of files) {
    for (let at = 0; at < data.length; at += 999) pulls.write(id, data.subarray(at, at + 999));
    pulls.end(id);
  }
  await settle();
  equal(ended, [files.map(({id}) => done(id))]);
  const names = ["photos/a.txt", "photos/A (1).txt", "photos/férias/é.txt", "photos/empty"];
  return {
    zip: base64(opened[0].bytes()),
    end64: false,
    files: files.map(({data}, i) => (
      {name: names[i], data: base64(data), stamp: "2019-01-02 03:04:06", zip64: 0, deflated: true}
    )),
  };
}

export const pullTests = {
  // One pull, one download

  async singleFile() {
    const {pulls, opened, ended} = startPulls();
    const [file] = filesOf(["photos/2026/Relatório 📈.pdf"]);
    equal(pulls.pull([file]), ["f0"]);
    await settle();
    // It begins with its first content.
    equal(opened.length, 0);
    equal(await pulls.write("f0", file.data.subarray(0, 4)), true);
    equal(await pulls.write("f0", file.data.subarray(4)), true);
    equal(ended, []);
    pulls.end("f0");
    await settle();
    const [{name, size, mime, state, bytes}] = opened;
    equal([name, size, mime, state], ["Relatório 📈.pdf", file.size, "application/octet-stream", "ended"]);
    equal(bytes(), file.data);
    equal(ended, [[done("f0")]]);
  },

  async folderPulledAsOneZip() {
    const {pulls, opened, ended, receive} = startPulls();
    const files = folder(200);
    equal(pulls.pull(files), ids(200));
    receive(files.slice(0, 1));
    receive(files.slice(1, 199));
    await settle();
    equal([opened.length, opened[0].name, opened[0].state], [1, "photos.zip", "open"]);
    equal(ended, []);
    receive(files.slice(199));
    await settle();
    equal([opened.length, opened[0].state], [1, "ended"]);
    equal(opened[0].size, planDownload(files, now).size);
    equal(namesIn(opened[0].bytes()), files.map(({name}) => name));
    equal(ended, [ids(200).map(done)]);
  },

  // They have no content, so their end opens the download.
  async emptyFiles() {
    const {pulls, opened, ended} = startPulls();
    pulls.pull([{id: "a", name: "empty", size: 0, mtime}]);
    pulls.end("a");
    await settle();
    equal([opened[0].name, opened[0].size, opened[0].state], ["empty", 0, "ended"]);
    pulls.pull(["x", "y"].map((id) => ({id, name: id, size: 0, mtime})));
    pulls.end("x");
    await settle();
    equal(opened.length, 2);
    pulls.end("y");
    await settle();
    equal(namesIn(opened[1].bytes()), ["x", "y"]);
    equal(ended, [[done("a")], [done("x"), done("y")]]);
  },

  async fileAddedDuringTheDownload() {
    const {pulls, opened, ended, receive} = startPulls();
    const files = folder(3);
    equal(pulls.pull(files.slice(0, 2)), ["f0", "f1"]);
    receive(files.slice(0, 1));
    // A file of a running download is left out, and one that is named twice counts once.
    equal(pulls.pull([files[1], files[2], files[2]]), ["f2"]);
    equal(pulls.pull(files), []);
    receive(files.slice(1, 2));
    await settle();
    receive(files.slice(2));
    await settle();
    equal(opened.map(({name, state}) => [name, state]), [["photos.zip", "ended"], ["2.jpg", "ended"]]);
    equal(namesIn(opened[0].bytes()), ["photos/0.jpg", "photos/1.jpg"]);
    equal(ended, [[done("f0"), done("f1")], [done("f2")]]);
  },

  // Credit

  async contentCountsWhenThereIsRoom() {
    const {pulls, opened, hold, release} = startPulls();
    pulls.pull([{id: "a", name: "a", size: 4, mtime}]);
    hold("write");
    const taken = [];
    for (const byte of [1, 2, 3]) {
      pulls.write("a", Uint8Array.of(byte)).then((value) => taken.push(value));
      await settle(); // Each one arrives on its own.
    }
    equal(taken, []);
    // What there is no room for waits in the page.
    equal(opened[0].bytes(), Uint8Array.of(1));
    release("write");
    await settle();
    equal(taken, [true, true, true]);
    equal(opened[0].bytes(), Uint8Array.of(1, 2, 3));
  },

  async waitingContentCountsAsDropped() {
    for (const gate of ["open", "write"]) {
      const {pulls, opened, hold, release} = startPulls();
      const files = folder(2);
      pulls.pull(files);
      hold(gate);
      const taken = [];
      const write = () => pulls.write("f0", files[0].data.subarray(0, 1)).then((value) => taken.push(value));
      write();
      write();
      await settle();
      equal(taken, []);
      equal(await pulls.write("unknown", files[0].data), false);
      pulls.linkLost();
      write();
      await settle();
      equal(taken, [false, false, false]);
      release(gate);
      await settle();
      equal(opened.map(({state}) => state), ["aborted"]);
    }
  },

  // Content that waits is held in few buffers

  async tinyChunksThatWait() {
    const size = 100_000;
    const data = Uint8Array.from({length: size}, (_, i) => i * 7);
    const waits = {
      // for the download before it
      turn: ({pulls}) => {
        pulls.pull([{id: "first", name: "first", size: 0, mtime}]);
        return () => pulls.end("first");
      },
      // for room in the sink
      room: ({hold, release}) => {
        hold("write");
        return () => release("write");
      },
    };
    for (const wait of Object.values(waits)) {
      const all = startPulls();
      const {pulls, opened, ended} = all;
      const go = wait(all);
      pulls.pull([{id: "a", name: "a", size, mtime}]);
      const answers = [];
      for (let i = 0; i < size; i++) {
        answers.push(pulls.write("a", data.subarray(i, i + 1)));
        if (i === 0) await settle(); // With room, it would be on its way now.
      }
      pulls.end("a");
      // Chunks in one buffer share its answer.
      equal(new Set(answers).size <= 3, true);
      go();
      equal(new Set(await Promise.all(answers)), new Set([true]));
      await settle();
      equal(ended.at(-1), [done("a")]);
      equal(opened.at(-1).writes <= 3, true);
      equal(opened.at(-1).bytes().every((byte, i) => byte === data[i]), true);
    }
  },

  // In a zip, for the file before it. A buffer that is full is not extended.
  async smallChunksOfALaterFile() {
    const small = 1000;
    const count = 2000;
    for (const isDropped of [false, true]) {
      const {pulls, opened, ended} = startPulls();
      const data = Uint8Array.from({length: small * count}, (_, i) => i >> 8);
      pulls.pull([{id: "a", name: "a", size: 1, mtime}, {id: "b", name: "b", size: data.length, mtime}]);
      const answers = [];
      for (let at = 0; at < data.length; at += small) answers.push(pulls.write("b", data.subarray(at, at + small)));
      equal(new Set(answers).size <= data.length / 2 ** 18 + 1, true);
      if (isDropped) {
        pulls.linkLost();
      } else {
        pulls.write("a", Uint8Array.of(1));
        pulls.end("a");
        pulls.end("b");
      }
      equal(new Set(await Promise.all(answers)), new Set([!isDropped]));
      await settle();
      equal(ended[0].map(({state}) => state), Array(2).fill(isDropped ? "available" : "done"));
      equal(opened.map(({state}) => state), isDropped ? [] : ["ended"]);
    }
  },

  async largeChunksAreNotCopied() {
    const {pulls, opened, hold, release} = startPulls();
    const sizes = [2 ** 18, 5, 2 ** 16, 5, 5, 2 ** 18];
    const chunks = sizes.map((size, i) => new Uint8Array(size).fill(i + 1));
    pulls.pull([{id: "a", name: "a", size: 2 ** 20, mtime}]);
    await pulls.write("a", chunks[0]);
    equal(opened[0].last === chunks[0].buffer, true);
    hold("write");
    const answers = chunks.slice(1).map((chunk) => pulls.write("a", chunk));
    // Only the two small ones that follow each other share a buffer.
    equal(new Set(answers).size, 4);
    release("write");
    await Promise.all(answers);
    equal([opened[0].writes, opened[0].last === chunks.at(-1).buffer], [5, true]);
    const wanted = new Uint8Array(await new Blob(chunks).arrayBuffer());
    equal(opened[0].bytes().every((byte, i) => byte === wanted[i]), true);
    // What was handed over is not changed by the next chunk.
    equal(chunks.map((chunk) => new Set(chunk).size), sizes.map(() => 1));
  },

  // Zip that fails

  // Content of the next files can overtake the message about one that failed.
  async unreadableFileInAFolder() {
    const {pulls, opened, ended, receive} = startPulls();
    const files = folder(200);
    pulls.pull(files);
    receive(files.slice(0, 49));
    pulls.write("f49", files[49].data.subarray(0, 3));
    const taken = [];
    for (const early of receive(files.slice(50, 52))) early.then((value) => taken.push(value));
    await settle();
    equal([taken, ended], [[], []]);
    pulls.fail("f49", "failed", "read");
    const want = ids(200).map(interrupted);
    want[49] = {id: "f49", state: "failed", reason: "read"};
    equal([ended, opened[0].state], [[want], "aborted"]);
    pulls.fail("f49", "failed", "read");
    pulls.end("f49");
    await settle();
    equal([taken, ended.length, opened.length], [[false, false], 1, 1]);
  },

  // Content before its turn

  async earlyContentInAZip() {
    const {pulls, opened, ended, receive} = startPulls();
    const files = folder(3);
    pulls.pull(files);
    pulls.write("f0", files[0].data.subarray(0, 3));
    const early = receive(files.slice(1).reverse());
    pulls.write("f1", Uint8Array.of(1));
    await settle();
    equal(opened[0].size > opened[0].bytes().length + 60, true);
    pulls.write("f0", files[0].data.subarray(3));
    pulls.end("f0");
    equal(await Promise.all(early), [true, true]);
    await settle();
    equal([ended, opened[0].state], [[ids(3).map(done)], "ended"]);
    equal(namesIn(opened[0].bytes()), files.map(({name}) => name));
  },

  // The third of three single files arrives before the message about the second.
  async earlyContentOfTheNextDownload() {
    for (const [state, reason] of [["failed", "read"], ["withdrawn"]]) {
      const {pulls, opened, ended, receive} = startPulls();
      const files = folder(3);
      for (const file of files) pulls.pull([file]);
      receive(files.slice(0, 1));
      const [early] = receive(files.slice(2));
      await settle();
      equal([opened.length, ended], [1, [[done("f0")]]]);
      pulls.fail("f1", state, reason);
      equal(await early, true);
      await settle();
      equal(ended, [[done("f0")], [{id: "f1", state, ...(reason && {reason})}], [done("f2")]]);
      equal(opened.map(({name}) => name), ["0.jpg", "2.jpg"]);
      equal(opened[1].bytes(), files[2].data);
    }
  },

  // One that stands still holds up what was pulled after it, also when one between them is stopped.
  async downloadsOneAfterTheOther() {
    const {pulls, opened, ended, receive, hold, release} = startPulls();
    const files = folder(3);
    for (const file of files) pulls.pull([file]);
    hold("end");
    receive(files);
    pulls.abort(["f1"], "available");
    await settle();
    equal([opened.length, ended], [1, [[available("f1")]]]);
    release("end");
    await settle();
    equal(ended, [[available("f1")], [done("f0")], [done("f2")]]);
  },

  async contentOfAnotherLength() {
    for (const length of [0, 8, 10]) {
      const {pulls, opened, ended, receive} = startPulls();
      const files = folder(3);
      pulls.pull(files);
      receive(files.slice(0, 1));
      const taken = pulls.write("f1", new Uint8Array(length));
      if (length < 9) pulls.end("f1");
      equal(ended, [[interrupted("f0"), {id: "f1", state: "failed", reason: "size"}, interrupted("f2")]]);
      equal(await taken, false);
      await settle();
      equal(opened.some(({state}) => state === "ended"), false);
    }
  },

  async linkLostDuringAZip() {
    const {pulls, opened, ended, receive} = startPulls();
    const files = folder(200);
    pulls.pull(files);
    pulls.pull([{id: "next", name: "next", size: 1, mtime}]);
    receive(files.slice(0, 50));
    await settle();
    pulls.linkLost();
    // The second download had not begun.
    equal(ended, [ids(200).map(interrupted), [interrupted("next")]]);
    equal(opened.map(({state}) => state), ["aborted"]);
  },

  // The second download has all its content too, and waits for the first one.
  async linkLostAfterTheLastByte() {
    const {pulls, opened, ended, receive, hold, release} = startPulls();
    const files = folder(3);
    pulls.pull(files.slice(0, 2));
    pulls.pull(files.slice(2));
    receive(files.slice(0, 1));
    equal(pulls.finishing("f0"), undefined);
    hold("end");
    receive(files.slice(1));
    const finishing = pulls.finishing("f0");
    pulls.linkLost();
    pulls.fail("f1", "withdrawn");
    pulls.fail("f2", "withdrawn");
    await settle();
    equal([ended, opened.map(({state}) => state)], [[], ["open"]]);
    release("end");
    await finishing;
    equal(ended, [[done("f0"), done("f1")]]);
    equal(pulls.finishing("f0"), undefined);
    await settle();
    equal(ended[1], [done("f2")]);
    equal(pulls.pull(files), ids(3));
  },

  // Ending a download on request

  async stoppedAfterTheLastContent() {
    const ends = [
      [(pulls) => pulls.abort(["f0"], "available"), [available("f0"), interrupted("f1")]],
      [(pulls) => pulls.abort(["f1"], "dismissed"), [interrupted("f0"), {id: "f1", state: "dismissed"}]],
      [(pulls) => pulls.sessionEnded(), ids(2).map((id) => ({id, state: "failed", reason: "sessionEnded"}))],
    ];
    for (const gate of ["open", "write", "end"]) {
      for (const [stop, want] of ends) {
        const {pulls, opened, ended, receive, hold, release} = startPulls();
        const files = folder(2);
        pulls.pull(files);
        hold(gate);
        receive(files);
        await settle();
        stop(pulls);
        equal(ended, [want]);
        release(gate);
        await settle();
        equal([ended.length, opened[0].state], [1, "aborted"]);
        const next = {id: "next", name: "next", size: 0, mtime};
        pulls.pull([next]);
        pulls.end("next");
        await settle();
        equal(ended[1], [done("next")]);
      }
    }
  },

  async wholeFolderStopped() {
    const {pulls, opened, ended, receive} = startPulls();
    const files = folder(4);
    pulls.pull(files.slice(0, 2));
    pulls.pull(files.slice(2));
    receive(files.slice(0, 1));
    await settle();
    // One command can stop files of several downloads.
    pulls.abort([...ids(3), "unknown"], "available");
    equal(ended, [[available("f0"), available("f1")], [available("f2"), interrupted("f3")]]);
    receive(files);
    await settle();
    equal(opened.map(({state}) => state), ["aborted"]);
  },

  async downloadThatEndsEarly() {
    for (const reason of ["canceled", "refused", "worker", "size"]) {
      const {pulls, opened, ended, causes, receive} = startPulls();
      const files = folder(3);
      pulls.pull(files);
      receive(files.slice(0, 1));
      await settle();
      opened[0].fail(reason);
      equal(await pulls.write("f1", files[1].data), false);
      const shown = reason === "refused" ? "refused" : "interrupted";
      equal([ended, causes], [[ids(3).map((id) => ({...interrupted(id), reason: shown}))], [reason]]);
    }
  },

  // Nothing is written then, so no call of the sink can tell it.
  async downloadThatEndsWhileTheSenderIsSilent() {
    for (const reason of ["canceled", "refused", "worker"]) {
      for (const count of [1, 3]) {
        const {pulls, opened, ended, causes, receive} = startPulls();
        const files = folder(count);
        pulls.pull(files);
        pulls.pull([{id: "next", name: "next", size: 0, mtime}]);
        await pulls.write("f0", files[0].data.subarray(0, 1));
        await settle();
        opened[0].fail(reason);
        await settle();
        const shown = reason === "refused" ? "refused" : "interrupted";
        equal([ended, causes], [[ids(count).map((id) => ({...interrupted(id), reason: shown}))], [reason]]);
        // It has one end, and what was pulled after it goes on.
        receive(files);
        pulls.end("next");
        await settle();
        equal(ended.slice(1), [[done("next")]]);
      }
    }
  },

  async pendingWriteOfADownloadThatEndsEarly() {
    const {pulls, opened, ended, hold} = startPulls();
    const files = folder(2);
    pulls.pull(files);
    hold("write");
    const taken = pulls.write("f0", files[0].data);
    await settle();
    opened[0].fail("canceled");
    equal(await taken, false);
    await settle();
    equal(ended, [ids(2).map(interrupted)]);
  },

  // The worker is silent only at open, and the size is above the limit without one.
  async downloadTooLargeAtItsOpening() {
    const {pulls, opened, ended, causes, receive, refuse} = startPulls();
    const files = folder(4);
    pulls.pull(files.slice(0, 2));
    pulls.pull([{...files[2], size: 1000}]);
    pulls.pull(files.slice(3));
    refuse("memory");
    const [taken] = receive(files.slice(0, 1));
    equal(await taken, false);
    equal([ended, causes], [[[available("f0"), available("f1")]], ["memory"]]);
    pulls.limit(999);
    equal([ended[1], causes[1]], [[available("f2")], "memory"]);
    receive(files.slice(3));
    await settle();
    equal([ended[2], opened.at(-1).name], [[done("f3")], "3.jpg"]);
  },

  async downloadThatEndsEarlyInItsLastStep() {
    const {pulls, opened, ended, receive, hold} = startPulls();
    const files = folder(2);
    pulls.pull(files);
    hold("end");
    receive(files);
    await settle();
    const finishing = pulls.finishing("f1");
    opened[0].fail("canceled");
    await finishing;
    equal(ended, [ids(2).map(interrupted)]);
  },
};
