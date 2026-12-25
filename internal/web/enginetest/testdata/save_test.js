// Tests of save.js with a stand-in for the store, and the page side of the tests
// that compare real downloads of files in the real store.
import {release, releaseAll, save, saveByTap} from "../js/save.js";
import {openStore} from "../js/store.js";
import {equal} from "../harness/assert.js";

const type = "application/octet-stream";

/**
 * Stores finished files, each with its text or with `size` bytes that follow
 * from its name.
 *
 * @param {{id: string, name: string, mtime: number, size?: number, text?: string}[]} files
 */
export async function fill(files) {
  globalThis.store ??= await openStore();
  for (const {id, name, mtime, size, text} of files) {
    const bytes = text === undefined
      ? Uint8Array.from({length: size}, (_, i) => (i * 31 + name.length) % 251)
      : new TextEncoder().encode(text);
    const content = {deviceId: "d".repeat(32), name, size: bytes.length, mtime, head: "e".repeat(64)};
    await globalThis.store.open(id, content, () => {});
    if (bytes.length > 0) await globalThis.store.write(id, bytes);
    await globalThis.store.finish(id);
  }
}

/** Saves from the store that `fill` wrote. */
export const saveStored = (ids) => save(globalThis.store, ids);

/** The times of the last save in the store that `fill` wrote. */
export const savedTimes = (ids) => ids.map((id) => globalThis.store.file(id).saved);

export const discard = (id) => globalThis.store.discard(id, globalThis.store.file(id).content);

// A store with a copy for each name, whose id is the name.
function storeOf(...names) {
  const copies = new Map(names.map((name) => [name, {
    content: {name, size: name.length, mtime: 0},
    crc: 0,
    file: new Blob([name], {type: "text/html"}),
  }]));
  const marked = [];
  return {marked, file: (id) => copies.get(id), markSaved: async (ids) => void marked.push(ids)};
}

// Runs test with replaced properties of target, and puts the old ones back.
async function replaced(target, properties, test) {
  const own = Object.keys(properties).map((key) => [key, Object.getOwnPropertyDescriptor(target, key)]);
  for (const [key, value] of Object.entries(properties)) {
    Object.defineProperty(target, key, {value, configurable: true, writable: true});
  }
  try {
    await test();
  } finally {
    for (const [key, descriptor] of own) {
      if (descriptor) Object.defineProperty(target, key, descriptor);
      else delete target[key];
    }
  }
}

// Runs test with the revoked URLs only recorded.
async function revocations(test) {
  const revoked = [];
  await replaced(URL, {revokeObjectURL: (url) => revoked.push(url)}, () => test(revoked));
}

// Runs test with clicks on links only recorded.
async function clicks(test) {
  const clicked = [];
  await replaced(HTMLAnchorElement.prototype, {
    click() {
      clicked.push({url: this.href, name: this.download});
    },
  }, () => test(clicked));
}

// Runs test as in an app on the home screen of iOS, with what it shares.
async function homeScreen({canShare = () => true, share = async () => {}}, test) {
  const shared = [];
  const record = share && ((data) => {
    shared.push(...data.files);
    return share(data);
  });
  await clicks((clicked) => replaced(navigator, {standalone: true, canShare, share: record}, () => test(shared, clicked)));
}

export const tests = {
  "a download starts before save returns, as a type that is never shown": () =>
    clicks(async (clicked) => {
      const store = storeOf("photos/2026/a.html");
      const result = save(store, ["photos/2026/a.html"]);
      equal(clicked.map(({name}) => name), ["a.html"]);
      const response = await fetch(clicked[0].url);
      equal(response.headers.get("content-type"), type);
      equal(await response.text(), "photos/2026/a.html");
      equal(await result, {saved: ["photos/2026/a.html"], name: "a.html", gone: [], refused: false});
      equal(store.marked, [["photos/2026/a.html"]]);
      equal(saveByTap(), false);
    }),

  "a zip is of the same type": () =>
    clicks(async (clicked) => {
      const store = storeOf("a", "b");
      const result = await save(store, ["a", "b"], {now: () => new Date(2026, 11, 25, 15, 30).getTime()});
      equal(result.name, "Drop-2026-12-25-1530.zip");
      equal((await fetch(clicked[0].url)).headers.get("content-type"), type);
    }),

  "a copy that is gone is left out": () =>
    clicks(async (clicked) => {
      const store = storeOf("b.txt");
      equal(await save(store, ["a.txt", "b.txt"]), {
        saved: ["b.txt"], name: "b.txt", gone: ["a.txt"], refused: false,
      });
      equal(await save(store, ["a.txt"]), {saved: [], name: "", gone: ["a.txt"], refused: false});
      equal(clicked.length, 1);
      equal(store.marked, [["b.txt"]]);
    }),

  "a URL lives until a copy in it is removed, and a minute after its click": () =>
    clicks(async (clicked) => {
      const store = storeOf("one", "two", "three");
      const timers = [];
      await replaced(globalThis, {setTimeout: (run, milliseconds) => timers.push({run, milliseconds})}, async () => {
        await save(store, ["one"]);
        await save(store, ["two", "three"]);
      });
      equal(timers.map(({milliseconds}) => milliseconds), [60_000, 60_000]);
      await revocations(async (revoked) => {
        release(["other"]);
        release(["three"]);
        await null;
        equal(revoked, []);
        timers[1].run();
        await null;
        equal(revoked, [clicked[1].url]);
        // A minute old already, so at once.
        timers[0].run();
        await null;
        equal(revoked, [clicked[1].url]);
        release(["one", "three"]);
        await null;
        equal(revoked, [clicked[1].url, clicked[0].url]);
      });
    }),

  "all URLs can be released": () =>
    clicks(async (clicked) => {
      releaseAll();
      const timers = [];
      await replaced(globalThis, {setTimeout: (run) => timers.push(run)}, async () => {
        await save(storeOf("four"), ["four"]);
        await save(storeOf("five"), ["five"]);
      });
      await revocations(async (revoked) => {
        releaseAll();
        for (const run of timers) run();
        await null;
        equal(revoked, clicked.map(({url}) => url));
        releaseAll();
        await null;
        equal(revoked.length, 2);
      });
    }),

  "a home-screen app opens the share sheet before save returns": () =>
    homeScreen({}, async (shared, clicked) => {
      const store = storeOf("photos/a.jpg");
      equal(saveByTap(), true);
      const result = save(store, ["photos/a.jpg"]);
      equal(shared.map((file) => [file.name, file.type]), [["a.jpg", type]]);
      equal(await shared[0].text(), "photos/a.jpg");
      equal(await result, {saved: ["photos/a.jpg"], name: "a.jpg", gone: [], refused: false});
      equal(store.marked, [["photos/a.jpg"]]);
      equal(clicked, []);
    }),

  "a home-screen app shares several files as one zip": () =>
    homeScreen({}, async (shared) => {
      await save(storeOf("p/a", "p/b"), ["p/a", "p/b"]);
      equal(shared.map((file) => [file.name, file.type]), [["p.zip", type]]);
    }),

  "a closed share sheet leaves the copy, and save works again": async () => {
    let close = true;
    const share = async () => {
      if (close) throw new DOMException("Abort due to cancellation of share.", "AbortError");
    };
    await homeScreen({share}, async (shared, clicked) => {
      const store = storeOf("a");
      equal(await save(store, ["a"]), {saved: [], name: "", gone: [], refused: false});
      equal(store.marked, []);
      close = false;
      equal((await save(store, ["a"])).saved, ["a"]);
      equal(store.marked, [["a"]]);
      equal(clicked, []);
    });
  },

  "a save while a share is pending does nothing": async () => {
    const sheet = Promise.withResolvers();
    await homeScreen({share: () => sheet.promise}, async (shared, clicked) => {
      const store = storeOf("a", "b");
      const first = save(store, ["a"]);
      equal(await save(store, ["b", "x"]), {saved: [], name: "", gone: ["x"], refused: false});
      equal(shared.length, 1);
      sheet.resolve();
      equal((await first).saved, ["a"]);
      equal((await save(store, ["b"])).saved, ["b"]);
      equal(shared.length, 2);
      equal(store.marked, [["a"], ["b"]]);
      equal(clicked, []);
    });
  },

  "a refused share sheet starts no download": async () => {
    const fail = (name, message = "no") => async () => {
      throw new DOMException(message, name);
    };
    const cases = [
      {canShare: () => false},
      {canShare: null},
      {share: null},
      {share: fail("NotAllowedError")},
      {share: fail("DataError")},
      {share: fail("AbortError", "Abort due to error while reading files.")},
    ];
    for (const browser of cases) {
      await homeScreen(browser, async (shared, clicked) => {
        const store = storeOf("a", "b");
        equal(await save(store, ["a", "b"]), {saved: [], name: "", gone: [], refused: true});
        equal(store.marked, []);
        equal(clicked, []);
        if (!browser.share) equal(shared, []);
      });
    }
  },
};
