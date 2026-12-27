// The tests of batch.js. batch_test.go also calls pullZip, and reads what it
// returns with Go's archive/zip.
import {equal, throws} from "../harness/assert.js";
import {createBatches, createGathering, createPulls, planDownload, saveNames} from "../js/batch.js";
import {createDownloadDouble, namesIn} from "./downloadDouble.js";
import {createClock, settle} from "./memLink.js";

// Batches on a clock that the test moves, with the batches that ended.
function start() {
  let now = 0;
  let last = 0;
  const running = new Map();
  const ended = [];
  const batches = createBatches({
    timers: {
      setTimeout(run, milliseconds) {
        running.set(++last, {run, at: now + milliseconds});
        return last;
      },
      clearTimeout(timer) {
        running.delete(timer);
      },
    },
    onEnd: (ids) => ended.push(ids),
  });
  return {
    batches,
    ended,
    pass(milliseconds) {
      now += milliseconds;
      for (const [timer, {run, at}] of running) {
        if (at > now) continue;
        running.delete(timer);
        run();
      }
    },
  };
}

const ids = (count, from = 0) => Array.from({length: count}, (_, i) => `f${from + i}`);

const finish = (batches, list) => list.forEach((id) => batches.finish(id));

const now = new Date(2026, 11, 25, 15, 30).getTime();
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
  const pulls = createPulls({open: double.downloads.open, now: () => now, onEnd: (outcomes) => ended.push(outcomes)});
  const receive = (files) => files.map(({id, data}) => {
    const taken = pulls.write(id, data);
    pulls.end(id);
    return taken;
  });
  return {...double, pulls, ended, receive};
}

// The gathering of automatic download, with its pulls.
function startGathering() {
  const {timers, pass} = createClock();
  const pulled = [];
  return {gathering: createGathering({timers, onPull: (list) => pulled.push(list)}), pulled, pass};
}

const done = (id) => ({id, state: "done", begun: true});
const interrupted = (id, begun = true) => ({id, state: "available", reason: "interrupted", begun});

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

export const tests = {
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
    for (const byte of [1, 2, 3]) pulls.write("a", Uint8Array.of(byte)).then((value) => taken.push(value));
    await settle();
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
      pulls.abortAll();
      write();
      await settle();
      equal(taken, [false, false, false]);
      release(gate);
      await settle();
      equal(opened.map(({state}) => state), ["aborted"]);
    }
  },

  // Zip that fails

  // The first content of the next file can overtake the failure of one.
  async unreadableFileInAFolder() {
    const {pulls, opened, ended, receive} = startPulls();
    const files = folder(200);
    pulls.pull(files);
    receive(files.slice(0, 49));
    pulls.write("f49", files[49].data.subarray(0, 3));
    const late = receive(files.slice(50, 52));
    equal(await Promise.all(late), [false, false]);
    equal(ended, []);
    pulls.abort(["f49"], "failed", "read");
    const want = ids(200).map((id) => interrupted(id));
    want[49] = {id: "f49", state: "failed", reason: "read", begun: true};
    equal(ended, [want]);
    equal(opened[0].state, "aborted");
    pulls.abort(["f49"], "failed", "read");
    pulls.end("f49");
    await settle();
    equal([ended.length, opened.length], [1, 1]);
  },

  // A peer that goes on with a file after the next one has begun.
  async mixedFiles() {
    const {pulls, ended, receive} = startPulls();
    const files = folder(2);
    pulls.pull(files);
    pulls.write("f0", files[0].data.subarray(0, 3));
    receive(files.slice(1));
    equal(await pulls.write("f0", files[0].data.subarray(3)), false);
    equal(ended, [[{id: "f0", state: "failed", reason: "protocol", begun: true}, interrupted("f1")]]);
  },

  async contentOfAnotherLength() {
    const wrong = {id: "f1", state: "failed", reason: "size", begun: true};
    for (const length of [0, 8, 10]) {
      const {pulls, opened, ended, receive} = startPulls();
      const files = folder(3);
      pulls.pull(files);
      receive(files.slice(0, 1));
      const taken = pulls.write("f1", new Uint8Array(length));
      if (length < 9) pulls.end("f1");
      equal(ended, [[interrupted("f0"), wrong, interrupted("f2")]]);
      equal(await taken, false);
      equal(opened[0].state === "ended", false);
    }
    const {pulls, ended} = startPulls();
    pulls.pull([{id: "f1", name: "a", size: 9, mtime}]);
    pulls.write("f1", new Uint8Array(10));
    // Nothing was handed to the browser.
    equal(ended, [[{...wrong, begun: false}]]);
  },

  async linkLostDuringAZip() {
    const {pulls, opened, ended, receive} = startPulls();
    const files = folder(200);
    pulls.pull(files);
    pulls.pull([{id: "next", name: "next", size: 1, mtime}]);
    receive(files.slice(0, 50));
    await settle();
    pulls.abortAll();
    // The second download had not begun.
    equal(ended, [ids(200).map((id) => interrupted(id)), [interrupted("next", false)]]);
    equal(opened.map(({state}) => state), ["aborted"]);

    pulls.pull(files.slice(0, 1));
    pulls.abortAll("failed", "sessionEnded");
    equal(ended[2], [{id: "f0", state: "failed", reason: "sessionEnded", begun: false}]);
  },

  async linkLostAfterTheLastByte() {
    const {pulls, opened, ended, receive, hold, release} = startPulls();
    const files = folder(2);
    pulls.pull(files);
    equal(pulls.finishing("f0"), undefined);
    receive(files.slice(0, 1));
    equal(pulls.finishing("f0"), undefined);
    hold("end");
    receive(files.slice(1));
    const finishing = pulls.finishing("f0");
    pulls.abortAll();
    pulls.abort(["f0"], "available");
    pulls.abort(["f1"], "withdrawn");
    await settle();
    equal([ended, opened[0].state], [[], "open"]);
    release("end");
    await finishing;
    equal([ended, opened[0].state], [[[done("f0"), done("f1")]], "ended"]);
    equal(pulls.finishing("f0"), undefined);
    equal(pulls.pull(files), ids(2));
  },

  async wholeFolderStopped() {
    const {pulls, opened, ended, receive} = startPulls();
    const files = folder(4);
    pulls.pull(files.slice(0, 2));
    pulls.pull(files.slice(2));
    receive(files.slice(0, 1));
    await settle();
    // One command can stop files of several downloads.
    pulls.abort(ids(3), "available");
    equal(ended, [
      [{id: "f0", state: "available", begun: true}, {id: "f1", state: "available", begun: true}],
      [{id: "f2", state: "available", begun: false}, interrupted("f3", false)],
    ]);
    equal(opened.map(({state}) => state), ["aborted"]);
  },

  oneFileWithdrawnOrDismissed() {
    for (const state of ["withdrawn", "dismissed"]) {
      const {pulls, opened, ended, receive} = startPulls();
      pulls.pull(folder(2));
      pulls.abort(["f1", "unknown"], state);
      equal(ended, [[interrupted("f0", false), {id: "f1", state, begun: false}]]);
      receive(folder(2));
      equal(opened, []);
    }
  },

  async downloadThatEndsEarly() {
    for (const reason of ["canceled", "refused", "worker", "size", "memory"]) {
      const {pulls, opened, ended, receive} = startPulls();
      const files = folder(3);
      pulls.pull(files);
      receive(files.slice(0, 1));
      await settle();
      opened[0].fail(reason);
      equal(await pulls.write("f1", files[1].data), false);
      const shown = reason === "refused" ? "refused" : "interrupted";
      equal(ended, [ids(3).map((id) => ({...interrupted(id), reason: shown}))]);
      equal(opened[0].state, reason);
    }
    const {pulls, ended, refuse} = startPulls();
    const [file] = folder(1);
    pulls.pull([file]);
    refuse("memory");
    equal(await pulls.write("f0", file.data), false);
    equal(ended, [[interrupted("f0")]]);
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
    equal(ended, [ids(2).map((id) => interrupted(id))]);
  },

  // Automatic download as one pull

  async manySmallFilesAsOnePull() {
    const {gathering, pulled, pass} = startGathering();
    for (const id of ids(100)) {
      gathering.offered(id);
      await pass(20);
    }
    gathering.offersEnd();
    await pass(979);
    equal(pulled, []);
    await pass(1);
    equal(pulled, [ids(100)]);
    await pass(5000);
    // Offered while that download runs.
    gathering.offered("a");
    await pass(999);
    gathering.offered("b");
    await pass(999);
    equal(pulled.length, 1);
    await pass(1);
    equal(pulled, [ids(100), ["a", "b"]]);
  },

  // An offer that is not to be pulled, such as a text or refused content.
  async otherOffersProlongTheGathering() {
    const {gathering, pulled, pass} = startGathering();
    gathering.offersEnd();
    gathering.offered("a");
    await pass(900);
    gathering.offered();
    await pass(999);
    equal(pulled, []);
    await pass(1);
    equal(pulled, [["a"]]);
    gathering.offered();
    await pass(1000);
    equal(pulled.length, 1);
  },

  async automaticDownloadSwitchedOnAndOff() {
    const {gathering, pulled, pass} = startGathering();
    gathering.offersEnd();
    gathering.offered();
    await pass(1000);
    gathering.add(["a", "b"]);
    equal(pulled, [["a", "b"]]);
    gathering.offered("c");
    gathering.add(["d", "c", "e"]);
    gathering.remove(["d"]);
    await pass(1000);
    equal(pulled, [["a", "b"], ["c", "e"]]);
    gathering.offered("f");
    gathering.clear();
    await pass(1000);
    equal(pulled.length, 2);
  },

  async linkLostDuringTheGathering() {
    const {gathering, pulled, pass} = startGathering();
    gathering.offersEnd();
    gathering.offered("a");
    gathering.offered("b");
    gathering.linkLost();
    await pass(5000);
    gathering.offered("b");
    await pass(5000);
    equal(pulled, []);
    gathering.offersEnd();
    equal(pulled, [["b"]]);
  },

  // Names inside a zip, name of a zip

  async namesOfAPulledZip() {
    const {pulls, opened, receive} = startPulls();
    const files = filesOf(["a.txt", "A.txt", "notes/ação.txt"]);
    pulls.pull(files);
    receive(files);
    await settle();
    equal([opened[0].name, opened[0].state], ["Drop-2026-12-25-1530.zip", "ended"]);
    equal(namesIn(opened[0].bytes()), ["a.txt", "A (1).txt", "notes/ação.txt"]);
  },

  async planOfADownload() {
    const [first, second] = filesOf(["photos/a.jpg", "photos/trip/b.jpg"]);
    equal(planDownload([first], now), {name: "a.jpg", size: first.size, entries: null});
    const {name, size, entries} = planDownload([first, second], now);
    equal([name, entries.map((entry) => entry.name)], ["photos.zip", ["photos/a.jpg", "photos/trip/b.jpg"]]);
    equal(size > first.size + second.size, true);
    await throws(() => planDownload([{...first, size: Number.MAX_SAFE_INTEGER}, second], now), /RangeError/);
  },

  // Batches

  folderPulled() {
    const {batches, ended} = start();
    batches.pull(ids(200));
    batches.leave("f3");
    finish(batches, ids(200).filter((id) => id !== "f3" && id !== "f7" && id !== "f199"));
    batches.finish("f199");
    equal(ended, []);
    batches.leave("f7");
    equal(ended, [ids(200).filter((id) => id !== "f3" && id !== "f7")]);
  },

  commandsAreSeparateBatches() {
    const {batches, ended} = start();
    batches.pull(["a", "b"]);
    batches.pull(["c"]);
    batches.finish("a");
    batches.finish("c");
    equal(ended, [["c"]]);
    batches.finish("b");
    equal(ended, [["c"], ["a", "b"]]);
  },

  manySmallFilesAutomatically() {
    const {batches, ended, pass} = start();
    batches.offersEnd();
    for (const id of ids(100)) {
      batches.collect(id);
      batches.finish(id);
      pass(20);
    }
    pass(979);
    equal(ended, []);
    pass(1);
    equal(ended, [ids(100)]);
  },

  automaticBatchWaitsForOffersEnd() {
    const {batches, ended, pass} = start();
    batches.collect("a");
    batches.finish("a");
    pass(5000);
    batches.collect("b");
    batches.finish("b");
    batches.offersEnd();
    pass(999);
    equal(ended, []);
    pass(1);
    equal(ended, [["a", "b"]]);
  },

  quietTimeRestarts() {
    const {batches, ended, pass} = start();
    batches.offersEnd();
    batches.collect("a");
    batches.finish("a");
    pass(900);
    batches.collect("b");
    pass(5000);
    equal(ended, []);
    batches.finish("b");
    pass(999);
    equal(ended, []);
    pass(1);
    batches.collect("c");
    batches.finish("c");
    pass(1000);
    equal(ended, [["a", "b"], ["c"]]);
  },

  linkLostDuringCommand() {
    const {batches, ended, pass} = start();
    batches.offersEnd();
    batches.pull(ids(200));
    finish(batches, ids(50));
    batches.linkLost();
    pass(60_000);
    equal(ended, []);
    ids(150, 50).forEach((id) => batches.resume(id));
    batches.offersEnd();
    finish(batches, ids(149, 50));
    pass(5000);
    equal(ended, []);
    batches.finish("f199");
    equal(ended, [ids(200)]);
  },

  linkLostDuringAutomatic() {
    const {batches, ended, pass} = start();
    batches.offersEnd();
    ids(200).forEach((id) => batches.collect(id));
    finish(batches, ids(50));
    batches.linkLost();
    pass(60_000);
    batches.offersEnd();
    ids(150, 50).forEach((id) => batches.collect(id));
    finish(batches, ids(150, 50));
    pass(1000);
    equal(ended, [ids(200)]);
  },

  linkLostInTheQuietTime() {
    const {batches, ended, pass} = start();
    batches.offersEnd();
    batches.collect("a");
    batches.finish("a");
    pass(500);
    batches.linkLost();
    pass(60_000);
    equal(ended, []);
    batches.offersEnd();
    pass(1000);
    equal(ended, [["a"]]);
  },

  laterSessionIsANewBatch() {
    const {batches, ended, pass} = start();
    batches.pull(["a", "b"]);
    batches.finish("a");
    batches.sessionEnd();
    batches.resume("b");
    batches.finish("b");
    pass(5000);
    equal(ended, [["a"]]);
    batches.offersEnd();
    pass(1000);
    equal(ended, [["a"], ["b"]]);
  },

  continuedAndAutomaticAreSeparate() {
    const {batches, ended, pass} = start();
    batches.resume("large");
    batches.resume("small");
    batches.collect("new");
    batches.offersEnd();
    batches.finish("small");
    batches.finish("new");
    pass(1000);
    equal(ended, [["new"]]);
    batches.collect("newer");
    batches.finish("newer");
    pass(1000);
    equal(ended, [["new"], ["newer"]]);
    batches.finish("large");
    pass(1000);
    equal(ended, [["new"], ["newer"], ["large", "small"]]);
  },

  // The continued files are one batch, however fast each of them is.
  continuedFilesAreOneBatch() {
    const {batches, ended, pass} = start();
    for (const id of ids(3)) {
      batches.resume(id);
      batches.finish(id);
      pass(5000);
    }
    equal(ended, []);
    batches.offersEnd();
    pass(1000);
    equal(ended, [ids(3)]);
  },

  failedAndPulledAgainMoves() {
    const {batches, ended} = start();
    batches.pull(["a", "b"]);
    batches.leave("a");
    batches.pull(["a", "b"]);
    batches.finish("b");
    equal(ended, [["b"]]);
    batches.finish("a");
    equal(ended, [["b"], ["a"]]);
  },

  replacedItemKeepsItsPlace() {
    const {batches, ended} = start();
    batches.pull(["a", "b"]);
    batches.linkLost();
    batches.replace("a", "c");
    batches.resume("c");
    batches.finish("a");
    batches.finish("b");
    equal(ended, []);
    batches.finish("c");
    equal(ended, [["c", "b"]]);
  },

  // End of a batch

  sessionEndsDuringABatch() {
    const {batches, ended, pass} = start();
    batches.pull(ids(200));
    finish(batches, ids(50));
    batches.sessionEnd();
    equal(ended, [ids(50)]);
    finish(batches, ids(150, 50));
    pass(5000);
    equal(ended, [ids(50)]);
  },

  sessionEndsEveryBatch() {
    const {batches, ended, pass} = start();
    batches.offersEnd();
    batches.pull(["a", "b"]);
    batches.collect("c");
    batches.finish("c");
    batches.finish("a");
    batches.sessionEnd();
    pass(5000);
    equal(ended, [["a"], ["c"]]);
  },

  // A link with another device: the same call.
  anotherDevice() {
    const {batches, ended, pass} = start();
    batches.offersEnd();
    batches.pull(["a", "b"]);
    batches.collect("c");
    batches.resume("d");
    finish(batches, ["a", "c", "d"]);
    batches.sessionEnd();
    equal(ended, [["a"], ["c"], ["d"]]);
    batches.collect("e");
    batches.finish("e");
    pass(5000);
    equal(ended.length, 3);
    batches.offersEnd();
    pass(1000);
    equal(ended, [["a"], ["c"], ["d"], ["e"]]);
  },

  sessionEndsWithNothingFinished() {
    const {batches, ended} = start();
    batches.pull(["a", "b"]);
    batches.sessionEnd();
    equal(ended, []);
  },

  oneFileSavedEarlier() {
    const {batches, ended} = start();
    batches.pull(["a", "b", "c"]);
    batches.finish("a");
    batches.leave("a");
    batches.finish("b");
    batches.finish("c");
    equal(ended, [["b", "c"]]);
  },

  // The batch still ends later: its last file fails, gathers the quiet time or
  // is cut off by the end of the session.
  allFilesSavedEarlier() {
    const {batches, ended, pass} = start();
    const save = (id) => {
      batches.finish(id);
      batches.leave(id);
    };
    batches.offersEnd();
    batches.pull(["a", "b", "c"]);
    save("a");
    save("b");
    batches.leave("c");
    batches.collect("d");
    save("d");
    pass(5000);
    batches.pull(["e", "f"]);
    save("e");
    batches.sessionEnd();
    equal(ended, []);
  },

  // Saving one file, names inside a zip, name of a zip

  fileFromAFolder() {
    equal(saveNames(["photos/2026/a.jpg"], now), {name: "a.jpg", entries: null});
  },

  equalNames() {
    equal(saveNames(["a.txt", "A.txt"], now).entries, ["a.txt", "A (1).txt"]);
    equal(saveNames(["a.txt", "a (1).txt", "a.txt", "a.txt"], now).entries,
      ["a.txt", "a (1).txt", "a (2).txt", "a (3).txt"]);
    equal(saveNames(["p/.env", "P/.ENV", "v1.2/x", "v1.2/x", "b.tar.gz", "b.tar.gz"], now).entries,
      ["p/.env", "P/.ENV (1)", "v1.2/x", "v1.2/x (1)", "b.tar.gz", "b.tar (1).gz"]);
  },

  namesOfFolders() {
    equal(saveNames(["a", "A/b.txt"], now).entries, ["a (1)", "A/b.txt"]);
    equal(saveNames(["x/y.d/z", "X/Y.d", "a (1)/f", "a", "a"], now).entries,
      ["x/y.d/z", "X/Y (1).d", "a (1)/f", "a", "a (2)"]);
  },

  manyEqualNames() {
    const names = Array.from({length: 20_000}, (_, i) => (i % 2 ? "a.txt" : "A.TXT"));
    const before = performance.now();
    const {entries} = saveNames(names, now);
    const took = performance.now() - before;
    equal([entries[0], entries[1], entries[19_999]], ["A.TXT", "a (1).txt", "a (19999).txt"]);
    equal(new Set(entries.map((entry) => entry.toLowerCase())).size, 20_000);
    equal(took < 500, true);
  },

  manyDeepPaths() {
    const tail = `/${"a/".repeat(509)}f`;
    const names = Array.from({length: 5000}, (_, i) => `${String(i).padStart(4, "0")}${tail}`);
    equal(names[0].length, 1024);
    const before = performance.now();
    const {entries} = saveNames(names, now);
    const took = performance.now() - before;
    equal(entries, names);
    equal(took < 500, true);
  },

  // A folder deep inside counts, but not a name that only begins like one.
  deepFolders() {
    equal(saveNames(["p/q", "p/q-r/s", "P/Q/r/s", "p/q-"], now).entries,
      ["p/q (1)", "p/q-r/s", "P/Q/r/s", "p/q-"]);
  },

  oneFolder() {
    const names = ["photos/a.jpg", "photos/trip/b.jpg"];
    equal(saveNames(names, now), {name: "photos.zip", entries: names});
  },

  looseFiles() {
    equal(saveNames(["a.jpg", "notes.txt"], now).name, "Drop-2026-12-25-1530.zip");
    equal(saveNames(["a.jpg", "notes.txt"], new Date(2027, 0, 2, 3, 4).getTime()).name, "Drop-2027-01-02-0304.zip");
  },

  noCommonFolder() {
    for (const names of [["photos/a", "music/b"], ["photos/a", "photos"], ["a", "photos/b"], ["photos/a", "photos2/b"]]) {
      equal(saveNames(names, now).name, "Drop-2026-12-25-1530.zip");
    }
  },
};
