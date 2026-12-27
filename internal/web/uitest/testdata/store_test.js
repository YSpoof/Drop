import {createStore} from "../ui/store.js";
import {equal} from "../harness/assert.js";

// A storage in memory, which can be told to throw.
function memory(initial) {
  const items = new Map(initial === undefined ? [] : [["interface", initial]]);
  const storage = {
    items,
    refuses: new Set(),
    getItem(name) {
      if (storage.refuses.has("read")) throw new DOMException("blocked", "SecurityError");
      return items.get(name) ?? null;
    },
    setItem(name, value) {
      if (storage.refuses.has("write")) throw new DOMException("full", "QuotaExceededError");
      items.set(name, value);
    },
  };
  return storage;
}

// One load of a page with this storage.
const load = (storage, events = new EventTarget()) => createStore({storage, events});

const stored = (storage) => JSON.parse(storage.items.get("interface"));

// Loads the page until the storage has counted this many visits.
function visit(storage, count) {
  let store;
  do store = load(storage);
  while (store.values().visits < count);
  return store;
}

const fresh = {
  setupDone: false,
  visits: 1,
  donationAnchor: 0,
  notify: false,
  notifyOffered: false,
  developer: false,
  sentFiles: 0,
  sentBytes: 0,
  receivedFiles: 0,
  receivedBytes: 0,
};

// What holds for a store whose values end with the page.
function memoryOnly(store) {
  store.countFiles(false, 7);
  store.save({developer: true});
  const {developer, receivedFiles} = store.values();
  equal([developer, receivedFiles, store.firstRunDue()], [true, 1, false]);
}

export const tests = {
  firstVisit() {
    const storage = memory();
    const store = load(storage);
    equal(store.values(), fresh);
    equal(store.firstRunDue(), true);
    store.save({setupDone: true});
    equal(store.firstRunDue(), false);
    equal(load(storage).firstRunDue(), false);
    equal(stored(storage).version, 1);
  },

  firstVisitThroughAShareLink() {
    const storage = memory();
    load(storage);
    equal(load(storage).firstRunDue(), true);
  },

  firstReminder() {
    const storage = memory();
    equal(visit(storage, 24).donationDue(), false);
    equal(visit(storage, 25).donationDue(), true);
    equal(visit(storage, 30).donationDue(), true);
  },

  nextInterval() {
    const storage = memory();
    const store = visit(storage, 30);
    store.closeDonation();
    equal([store.donationDue(), store.values().donationAnchor], [false, 30]);
    equal(visit(storage, 54).donationDue(), false);
    equal(visit(storage, 55).donationDue(), true);
  },

  oneReminderAfterSeveralIntervals() {
    const store = visit(memory(), 60);
    equal(store.donationDue(), true);
    store.closeDonation();
    equal(store.donationDue(), false);
  },

  statisticsCountAndReset() {
    const storage = memory();
    const store = load(storage);
    store.countFiles(true, 100);
    store.countFiles(true, 20);
    store.countFiles(false, 3);
    store.countFiles(false, 0);
    const counted = {...fresh, sentFiles: 2, sentBytes: 120, receivedFiles: 2, receivedBytes: 3};
    equal(store.values(), counted);
    equal(load(storage).values(), {...counted, visits: 2});
    store.resetStats();
    equal(store.values(), {...fresh, visits: 2});
  },

  subscribersGetEveryChange() {
    const store = load(memory());
    const seen = [];
    const stop = store.subscribe((values) => seen.push(values));
    store.save({notify: true});
    store.countFiles(true, 5);
    equal(seen.map(({notify, sentFiles}) => [notify, sentFiles]), [[true, 0], [true, 1]]);
    // What a listener gets is its own copy.
    seen.at(-1).notify = false;
    equal(store.values().notify, true);
    stop();
    store.save({developer: true});
    equal(seen.length, 2);
  },

  storageEventOfAnotherTab() {
    const storage = memory();
    const events = new EventTarget();
    const store = load(storage, events);
    const seen = [];
    store.subscribe(({developer}) => seen.push(developer));
    load(storage).save({developer: true});
    const send = (name) => events.dispatchEvent(new StorageEvent("storage", {key: name}));
    send("deviceId");
    equal(seen, []);
    send("interface");
    equal([seen, store.values().developer, store.values().visits], [[true], true, 2]);
    storage.items.clear();
    send(null);
    equal(seen, [true, false]);
  },

  changesOfTwoStoresAreBothKept() {
    const storage = memory();
    const first = load(storage);
    const second = load(storage);
    first.save({developer: true});
    second.save({notify: true});
    first.countFiles(true, 1);
    second.countFiles(true, 2);
    const {developer, notify, sentFiles, sentBytes, visits} = stored(storage);
    equal([developer, notify, sentFiles, sentBytes, visits], [true, true, 2, 3, 2]);
  },

  valueOfANewerVersion() {
    const newer = JSON.stringify({version: 2, setupDone: "yes", visits: 90, sentFiles: {total: 4}});
    const storage = memory(newer);
    const store = load(storage);
    equal(store.values(), fresh);
    memoryOnly(store);
    store.resetStats();
    equal(storage.items.get("interface"), newer);
  },

  newerVersionWhileThePageIsOpen() {
    const storage = memory();
    const store = load(storage);
    store.countFiles(true, 4);
    const newer = JSON.stringify({version: 2});
    storage.items.set("interface", newer);
    memoryOnly(store);
    equal([store.values().sentBytes, storage.items.get("interface")], [4, newer]);
  },

  storageThatThrowsOnRead() {
    const storage = memory(JSON.stringify({visits: 40}));
    storage.refuses.add("read");
    const store = load(storage);
    equal(store.values(), fresh);
    memoryOnly(store);
    equal(storage.items.get("interface"), JSON.stringify({visits: 40}));
  },

  storageThatThrowsOnWrite() {
    const storage = memory(JSON.stringify({visits: 40, sentFiles: 3}));
    storage.refuses.add("write");
    const store = load(storage);
    equal([store.values().visits, store.values().sentFiles], [41, 3]);
    equal(store.donationDue(), false);
    memoryOnly(store);
    // Once refused, the storage no longer replaces what the page holds.
    storage.refuses.clear();
    store.countFiles(false, 1);
    equal(store.values().receivedFiles, 2);
    equal(stored(storage).visits, 40);
  },

  brokenValueStartsAgain() {
    for (const text of ["{", "null", "7", ""]) {
      const storage = memory(text);
      equal(load(storage).values().visits, 1);
      equal(stored(storage), {...fresh, version: 1});
    }
  },

  numbersThatAreNoCountGetTheDefault() {
    for (const number of ["-5", "1.5", "1e400", "9007199254740992"]) {
      const storage = memory(`{"sentBytes":${number},"visits":${number},"receivedFiles":2}`);
      const {sentBytes, visits, receivedFiles} = load(storage).values();
      equal([sentBytes, visits, receivedFiles], [0, 1, 2]);
    }
  },

  storedStringOrArray() {
    for (const text of ['"abc"', "[1,2]"]) {
      const storage = memory(text);
      equal(load(storage).values(), fresh);
      equal(stored(storage), {...fresh, version: 1});
    }
  },

  // The other tab wrote a newer version, and this one had written over it before it heard of that.
  newerVersionAlreadyWrittenOver() {
    const storage = memory();
    const events = new EventTarget();
    const store = load(storage, events);
    const older = storage.items.get("interface");
    const newValue = JSON.stringify({version: 2});
    events.dispatchEvent(new StorageEvent("storage", {key: "interface", newValue}));
    memoryOnly(store);
    equal(storage.items.get("interface"), older);
  },

  membersOfAnotherTypeGetTheDefault() {
    const storage = memory(JSON.stringify({version: 1, visits: "9", notify: 1, sentFiles: 2, later: "kept"}));
    const {visits, notify, sentFiles} = load(storage).values();
    equal([visits, notify, sentFiles, stored(storage).later], [1, false, 2, "kept"]);
  },
};
