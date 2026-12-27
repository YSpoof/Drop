import {equal, throws} from "../harness/assert.js";
import {createGathering, planDownload, saveNames} from "../js/batch.js";
import {pullTests} from "./batchPulls.js";
import {createClock} from "./memLink.js";

const ids = (count, from = 0) => Array.from({length: count}, (_, i) => `f${from + i}`);

const now = new Date(2026, 11, 25, 15, 30).getTime();

// The gathering of automatic download, with its pulls.
function startGathering() {
  const {timers, pass} = createClock();
  const pulled = [];
  return {gathering: createGathering({timers, onPull: (list) => pulled.push(list)}), pulled, pass};
}

export const tests = {
  ...pullTests,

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

  async planOfADownload() {
    const fileOf = (name) => ({id: name, name, size: 9, mtime: now});
    const [first, second] = ["photos/a.jpg", "photos/trip/b.jpg"].map(fileOf);
    equal(planDownload([first], now), {name: "a.jpg", size: first.size, entries: null});
    const {name, size, entries} = planDownload([first, second], now);
    equal([name, entries.map((entry) => entry.name)], ["photos.zip", ["photos/a.jpg", "photos/trip/b.jpg"]]);
    equal(size > first.size + second.size, true);
    const loose = planDownload(["a.txt", "A.txt", "notes/ação.txt"].map(fileOf), now);
    equal(loose.name, "Drop-2026-12-25-1530.zip");
    equal(loose.entries.map((entry) => entry.name), ["a.txt", "A (1).txt", "notes/ação.txt"]);
    await throws(() => planDownload([{...first, size: Number.MAX_SAFE_INTEGER}, second], now), /RangeError/);
  },

  // Name of a single file, names inside a zip, name of a zip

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
