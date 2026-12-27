import {createTrayModel} from "../ui/trayModel.js";
import {equal} from "../harness/assert.js";
import {createClock} from "./clock.js";
import {events} from "./events.js";
import {
  checkConsistency, offer, own, ownState, progress, range, received, reset, resetEnd, session, sessionEnded, start, text,
  withdrawn,
} from "./trayFeed.js";

const sampleEvents = () => range(5000).map((index) =>
  offer(`r${index}`, `Fotos/${index % 10}/${index % 50}/IMG_${index}.jpg`, 1000));

// A generator of numbers below 1 that repeats for a seed (mulberry32).
function randomNumbers(seed) {
  let state = seed;
  return () => {
    state = (state + 0x6d2b79f5) | 0;
    let mixed = Math.imul(state ^ (state >>> 15), state | 1);
    mixed ^= mixed + Math.imul(mixed ^ (mixed >>> 7), mixed | 61);
    return ((mixed ^ (mixed >>> 14)) >>> 0) / 2 ** 32;
  };
}

export const timeout = 60_000;

export const tests = {
  receivedStates() {
    const test = start(offer("r1", "a.zip"));
    for (const [state, status, actions] of [
      ["available", "offered", ["download", "remove"]],
      ["pulled", "waiting", ["cancel"]],
      ["receiving", "running", ["cancel"]],
      ["interrupted", "waiting", ["cancel"]],
      ["done", "finished", ["remove"]],
    ]) {
      test.apply(received("r1", state));
      equal([test.model.row("received", "r1").state, test.status("r1"), test.actions("r1")], [state, status, actions]);
    }
  },
  receivedFailure() {
    const test = start(offer("r1", "a.zip"), received("r1", "pulled"), received("r1", "failed", {reason: "space"}));
    equal([test.model.row("received", "r1").reason, test.actions("r1")], ["space", ["retry", "remove"]]);
    test.model.act("received", "r1", "retry");
    test.sent({type: "pull", ids: ["r1"]});
    test.apply(received("r1", "pulled"));
    equal(test.model.row("received", "r1").reason, undefined);
  },
  sessionEndedDuringDownload() {
    const test = start(offer("r1", "a"), offer("r2", "b"), received("r1", "receiving"),
      received("r1", "failed", {reason: "sessionEnded"}), sessionEnded);
    equal([test.actions("r1"), test.actions("r2"), test.actions("")], [["remove"], ["remove"], ["remove"]]);
    test.model.act("received", "r2", "download");
    test.sent();
  },

  ownStates() {
    const test = start(own("o1", "a.zip"));
    for (const [state, status, actions] of [
      ["offered", "offered", ["remove"]],
      ["queued", "waiting", ["cancel"]],
      ["sending", "running", ["cancel"]],
      ["sent", "running", ["cancel"]],
      ["delivered", "finished", ["remove"]],
      ["declined", "declined", ["remove"]],
      ["failed", "failed", ["remove"]],
    ]) {
      test.apply(ownState("o1", state, state === "failed" ? "changed" : undefined));
      equal([test.status("o1", "own"), test.actions("o1", "own")], [status, actions]);
    }
    equal(test.model.row("own", "o1").reason, "changed");
  },

  folders() {
    const test = start(...range(240).map((index) => offer(`r${index}`, `Fotos Viagem/${index}.jpg`, 10)), offer("x", "x.pdf"));
    equal(test.keys(), ["Fotos Viagem/", "x"]);
    const {name} = test.model.row("received", "Fotos Viagem/");
    equal(name, "Fotos Viagem");
    test.totals({files: 240, size: 2400, offered: 240}, "Fotos Viagem/");
  },
  folderStatus() {
    const test = start(...range(5).map((index) => offer(`r${index}`, `f/g/${index}`)));
    const folder = () => [test.status("f/"), test.status("f/g/")];
    equal(folder(), ["offered", "offered"]);
    test.apply(...range(5).map((index) => received(`r${index}`, "done")));
    equal(folder(), ["finished", "finished"]);
    test.apply(received("r0", "available"));
    equal(folder(), ["offered", "offered"]);
    test.apply(received("r1", "failed", {reason: "read"}));
    equal(folder(), ["failed", "failed"]);
    test.apply(received("r2", "interrupted"));
    equal(folder(), ["waiting", "waiting"]);
    test.apply(received("r3", "receiving"));
    equal(folder(), ["running", "running"]);
    test.totals({finished: 1, files: 5}, "f/");
  },
  foldersFirstInside() {
    const test = start(offer("r1", "f/a"), offer("r2", "b"), offer("r3", "f/g/c"), offer("r4", "h/d"), offer("r5", "f/i"));
    equal([test.keys(), test.keys("received", "f/")], [["f/", "r2", "h/"], ["f/g/", "r1", "r5"]]);
  },
  openedFolderDisappears() {
    const test = start(offer("r1", "f/g/h/a"), offer("r2", "f/b"));
    const shown = () => test.model.level("received", "f/g/h/").folder.key;
    equal(shown(), "f/g/h/");
    const undo = test.model.act("received", "r1", "remove");
    equal(shown(), "f/");
    undo();
    equal(shown(), "f/g/h/");
    test.apply(withdrawn("r1"));
    equal(shown(), "f/");
    test.apply(withdrawn("r2"));
    equal([shown(), test.keys()], ["", []]);
  },
  strangeNames() {
    const test = start(offer("r1", "__proto__/a"), offer("r2", "constructor/__proto__"), offer("r3", "constructor"));
    equal(test.keys(), ["__proto__/", "constructor/", "r3"]);
    checkConsistency(test.model);
  },

  summary() {
    const ids = range(248).map((index) => `r${index}`);
    const test = start(...ids.map((id) => offer(id, id, 10)), ...text("t"),
      ...ids.slice(0, 97).map((id) => received(id, "done")), ...ids.slice(97, 240).map((id) => received(id, "pulled")));
    test.totals({files: 248, finished: 97, waiting: 143, offered: 8, texts: 1, offeredSize: 80, wantedSize: 2400, bytes: 970});
    test.apply(received("r97", "receiving"), progress("r97", 5, 10)).totals({running: 1, waiting: 142, bytes: 975});
  },
  async bytes() {
    const test = start(offer("r1", "a", 1000, {held: 300}), received("r1", "pulled")).totals({bytes: 300});
    const moved = (side = "received", key = "") => test.model.row(side, key).moved;
    // The pull went on at more than the offer said: done, but not moved.
    test.apply(received("r1", "receiving"), progress("r1", 600, 1000)).totals({bytes: 600});
    equal(moved(), 0);
    test.apply(progress("r1", 700, 1000));
    equal(moved(), 100);
    test.apply(received("r1", "failed", {reason: "hash"}), received("r1", "pulled"), received("r1", "receiving"),
      progress("r1", 0, 1000), progress("r1", 50, 1000)).totals({bytes: 50});
    equal(moved(), 150);
    test.apply(received("r1", "done")).totals({bytes: 1000});
    await test.counted();
    equal(moved(), 1100);
    test.apply(own("o1", "f/b", 1000), ownState("o1", "queued"), ownState("o1", "sending"), progress("o1", 300, 1000, true));
    equal([moved("own"), test.model.row("own", "f/").totals.bytes], [0, 300]);
    test.apply(progress("o1", 500, 1000, true));
    equal([moved("own"), moved("own", "f/")], [200, 200]);
    test.apply(ownState("o1", "offered")).totals({bytes: 0, offeredSize: 1000}, "", "own");
    // The first progress of a resumed file can be its last one.
    test.apply(ownState("o1", "queued"), ownState("o1", "sending"), progress("o1", 1000, 1000, true), ownState("o1", "sent"));
    equal(moved("own"), 200);
    // A small file is done before its first progress.
    test.apply(own("o2", "small", 10), ownState("o2", "queued"), ownState("o2", "sending"), ownState("o2", "delivered"));
    equal(moved("own"), 210);
  },

  storedPartOfAnOffer() {
    const test = start(offer("r1", "a", 1000, {held: 450}));
    const shows = (status, bytes, totals) => {
      equal([test.status("r1"), test.model.row("received", "r1").bytes], [status, bytes]);
      // The tray counts what a download brought, not what is stored of an offer.
      test.totals(totals, "r1").totals(totals);
    };
    shows("offered", 450, {held: 450, bytes: 0, wantedSize: 0, offeredSize: 1000});
    test.apply(received("r1", "pulled"));
    shows("waiting", 450, {held: 0, bytes: 450, wantedSize: 1000});
    test.apply(received("r1", "receiving"), progress("r1", 600, 1000));
    shows("running", 600, {held: 0, bytes: 600, wantedSize: 1000});
    test.apply(received("r1", "available"));
    shows("offered", 600, {held: 600, bytes: 0, wantedSize: 0, offeredSize: 1000});
    checkConsistency(test.model);
  },
  storedPartsOfAFolder() {
    const test = start(offer("r1", "f/a", 1000, {held: 450}), offer("r2", "f/b", 1000, {held: 100}), offer("r3", "f/c", 1000));
    test.totals({held: 550, bytes: 0, size: 3000}, "f/").totals({held: 550, bytes: 0});
    test.apply(received("r1", "pulled")).totals({held: 100, bytes: 450}, "f/");
    test.model.act("received", "f/", "cancel");
    test.apply(received("r1", "available")).totals({held: 550, bytes: 0}, "f/");
    test.apply(withdrawn("r1")).totals({held: 100}, "f/").totals({held: 100});
    checkConsistency(test.model);
  },

  texts() {
    const test = start(...text("t"), {type: "ownItem", id: "o", addedId: "a", kind: "text", text: "oi"}, ownState("o", "sent"));
    equal([test.keys(), test.status("t"), test.actions("t"), test.actions("o", "own")],
      [["t"], undefined, ["copy", "remove"], ["copy", "remove"]]);
    test.totals({files: 0, texts: 1}).totals({files: 0, texts: 1}, "", "own");
    equal(test.model.row("received", "t").text, "olá");
    equal(test.model.act("received", "t", "copy"), undefined);
    test.sent();
    equal(test.finished, []);
  },

  undo() {
    const test = start(offer("r1", "a"), offer("r2", "b"), offer("r3", "c"));
    const undo = test.model.act("received", "r2", "remove");
    equal(test.keys(), ["r1", "r3"]);
    test.totals({files: 2}).clock.pass(5999);
    undo();
    equal(test.keys(), ["r1", "r2", "r3"]);
    test.clock.pass(10_000);
    undo();
    test.sent().totals({files: 3});
  },
  noUndo() {
    const test = start(offer("r1", "a"), offer("r2", "b"));
    const undo = test.model.act("received", "r1", "remove");
    test.clock.pass(6000);
    test.sent({type: "dismiss", ids: ["r1"]});
    undo();
    equal(test.keys(), ["r2"]);
    test.apply(received("r1", "dismissed"));
    equal(test.model.row("received", "").children.size, 1);
  },
  removalOnTheWayHome() {
    const test = start(offer("r1", "a"), own("o1", "b"));
    test.model.act("received", "r1", "remove");
    test.model.act("own", "o1", "remove");
    test.model.flush();
    test.sent({type: "dismiss", ids: ["r1"]}, {type: "remove", ids: ["added-o1"]});
    equal(test.clock.pending, 0);
  },
  removedOwnFolder() {
    const test = start(own("o1", "f/a", 1, "A"), own("o2", "f/g/b", 1, "A"), own("o3", "f/c", 1, "B"));
    test.model.act("own", "f/g/", "remove");
    test.model.flush();
    test.sent({type: "remove", ids: ["o2"]});
    test.apply({type: "ownItemRemoved", id: "o2", addedId: "A"});
    test.model.act("own", "f/", "remove");
    // A watched folder can bring a file while the removal waits.
    test.apply(own("o4", "f/d", 1, "A"));
    equal(test.keys("own"), []);
    test.model.flush();
    test.sent({type: "remove", ids: ["A", "B"]});
  },
  removeAll() {
    const test = start(own("o1", "a"), own("o2", "f/b"));
    test.model.act("own", "", "remove");
    test.model.flush();
    test.sent({type: "remove", ids: ["added-o1", "added-o2"]});
  },

  removedOfferReturns() {
    const test = start(offer("r1", "a"), offer("r2", "b"));
    test.model.act("received", "r1", "remove");
    test.apply(withdrawn("r1"), offer("r1", "a"));
    equal(test.keys(), ["r2"]);
    test.clock.pass(6000);
    test.sent({type: "dismiss", ids: ["r1"]});

    const undo = test.model.act("received", "r2", "remove");
    test.apply(withdrawn("r2"), offer("n2", "b", 100, {replaces: "r2"}));
    equal(test.keys(), []);
    undo();
    equal(test.keys(), ["n2"]);
    test.model.act("received", "n2", "remove");
    test.apply(withdrawn("n2"));
    test.clock.pass(6000);
    test.sent();
  },
  removalDuringAReplay() {
    const test = start(offer("r1", "a"), offer("r2", "b"));
    const undo = test.model.act("received", "r1", "remove");
    test.model.act("received", "r2", "remove");
    test.apply(reset, offer("r1", "a"), offer("r2", "b"));
    undo();
    test.model.flush();
    test.sent({type: "dismiss", ids: ["r2"]}).apply(resetEnd);
    equal(test.keys(), ["r1"]);
  },
  undoneInsideARemovedFolder() {
    const test = start(own("o1", "f/a", 1, "A"), own("o2", "f/g/b", 1, "A"), own("o3", "f/c", 1, "B"));
    const undo = test.model.act("own", "f/g/", "remove");
    test.model.act("own", "f/", "remove");
    undo();
    equal(test.keys("own", "f/g/"), ["o2"]);
    test.apply(reset, own("o1", "f/a", 1, "A"), own("o2", "f/g/b", 1, "A"), own("o3", "f/c", 1, "B"), resetEnd);
    equal([test.keys("own", "f/"), test.keys("own", "f/g/")], [["f/g/"], ["o2"]]);
    test.clock.pass(6000);
    test.sent({type: "remove", ids: ["B", "o1"]});
  },
  commitIsReported() {
    const test = start(offer("r1", "a"), offer("r2", "b"), offer("r3", "c"));
    const committed = [];
    const act = (key) => test.model.act("received", key, "remove", () => committed.push(key));
    const undo = act("r1");
    test.clock.pass(1000);
    act("r2");
    undo();
    test.clock.pass(5999);
    equal(committed, []);
    test.clock.pass(1);
    equal(committed, ["r2"]);
    act("r3");
    test.model.flush();
    equal(committed, ["r2", "r3"]);
  },

  oldIdOfferedAgain() {
    const test = start(offer("r1", "a"), received("r1", "interrupted"), offer("n1", "a", 100, {replaces: "r1"}), offer("r1", "b"));
    const {rows} = test.model.level("received", "");
    equal(rows.map(({id}) => id), ["n1", "r1"]);
    equal(new Set(rows.map(({key}) => key)).size, 2);
    test.model.act("received", rows[0].key, "download");
    test.model.act("received", rows[1].key, "download");
    test.sent({type: "pull", ids: ["n1"]}, {type: "pull", ids: ["r1"]});
    test.apply(withdrawn("r1"));
    equal(test.keys(), [rows[0].key]);
    checkConsistency(test.model);
  },
  deepNames() {
    const test = start(offer("r1", `${"a/".repeat(511)}b`), offer("r2", `${"c/".repeat(32)}d`));
    const {name, parent} = test.model.row("received", "r1");
    equal([name, parent.key], [`${"a/".repeat(479)}b`, "a/".repeat(32)]);
    equal(test.model.row("received", "r2").name, "d");
    test.apply(withdrawn("r1"), withdrawn("r2"));
    equal(test.model.row("received", "").children.size, 0);
  },

  replacedOffer() {
    const test = start(offer("r1", "f/a"), offer("r2", "f/b"), received("r1", "interrupted"), offer("n1", "f/a", 100, {held: 40, replaces: "r1"}));
    equal(test.keys("received", "f/"), ["r1", "r2"]);
    const row = test.model.row("received", "r1");
    equal([row.id, row.state, row.bytes], ["n1", "available", 40]);
    test.apply(received("n1", "pulled"), received("r1", "failed")).totals({files: 2, waiting: 1});
    test.model.act("received", "r1", "cancel");
    test.sent({type: "stop", ids: ["n1"]});
  },

  attachedAgain() {
    const list = [session, offer("r1", "f/a"), received("r1", "receiving"), progress("r1", 50), offer("r2", "b"), own("o1", "c")];
    const test = start(...list);
    test.model.row("received", "r2").height = 90;
    const undo = test.model.act("own", "o1", "remove");
    test.model.takeChanges();
    const {notices} = test;
    test.apply(reset, ...list);
    equal([test.notices, test.keys(), test.keys("own")], [notices, ["f/", "r2"], []]);
    test.apply(resetEnd).totals({files: 2, running: 1, bytes: 50});
    equal([test.notices, test.model.takeChanges().all, test.keys()], [notices + 1, true, ["f/", "r2"]]);
    equal([test.model.row("received", "r2").height, test.keys("own")], [90, []]);
    undo();
    equal(test.keys("own"), ["o1"]);
    test.apply(reset, resetEnd);
    equal([test.keys(), test.keys("own")], [[], []]);
  },

  changes() {
    const test = start(offer("r1", "f/g/a"), offer("r2", "f/g/b"), offer("r3", "c"));
    test.model.takeChanges();
    const {notices} = test;
    const take = () => {
      const {all, own: ownChanges, received: {levels, rows}} = test.model.takeChanges();
      equal([all, ownChanges.rows.size, ownChanges.levels.size], [false, 0, 0]);
      return [[...levels].sort(), [...rows].sort()];
    };
    test.apply(received("r1", "receiving"), progress("r1", 10), progress("r1", 20));
    equal(test.notices, notices + 1);
    equal(take(), [[], ["", "f/", "f/g/", "r1"]]);
    test.apply(withdrawn("r2"));
    equal(take(), [["f/g/"], ["", "f/", "f/g/", "r2"]]);
    test.apply(received("r1", "dismissed"));
    equal(take(), [["", "f/", "f/g/"], ["", "f/", "f/g/", "r1"]]);
    test.apply({type: "settings", autoDownload: true, name: ""}, received("unknown", "done"));
    equal(take(), [[], []]);
  },

  everyEvent() {
    const test = start();
    for (const event of events) test.apply(JSON.parse(JSON.stringify(event)));
    checkConsistency(test.model);
    test.totals({files: 1, again: 1});
  },

  manyItems() {
    const test = start();
    const list = sampleEvents();
    const begin = performance.now();
    test.apply(...list, ...list.map(({id}) => received(id, "receiving")));

    // The number of changed rows is what a progress event costs.
    test.model.takeChanges();
    for (const index of range(1000)) {
      test.apply(progress(`r${index}`, 500, 1000));
      const {rows, levels} = test.model.takeChanges().received;
      const [first, second] = [index % 10, index % 50];
      equal([[...rows], levels.size], [[`r${index}`, `Fotos/${first}/${second}/`, `Fotos/${first}/`, "Fotos/", ""], 0]);
    }

    test.model.act("received", "Fotos/", "cancel");
    test.apply(...list.map(({id}) => received(id, "available")));
    test.model.act("received", "Fotos/", "remove")();
    checkConsistency(test.model);
    // Far above the 0.2 seconds it needs, against work that grows with the square of the items.
    const time = performance.now() - begin;
    if (time > 10_000) throw new Error(`took ${time} ms`);
  },

  randomEvents() {
    const seed = Math.floor(Math.random() * 2 ** 32);
    try {
      runRandomEngine(randomNumbers(seed));
    } catch (error) {
      throw new Error(`seed ${seed}: ${error.stack}`);
    }
  },
};

// Plays an engine that knows its items, and a user, and checks after each step
// that the rows are the items of the engine without those the user removed.
function runRandomEngine(random) {
  const receivedStates = [
    ["available"], ["pulled"], ["receiving"], ["interrupted"], ["done"], ["failed"], ["done", {again: true}],
    ...["interrupted", "refused"].flatMap((reason) => [["available", {reason}], ["done", {reason}], ["done", {again: true, reason}]]),
  ];
  const pick = (list) => list[Math.floor(random() * list.length)];
  const chance = (part) => random() < part;
  const clock = createClock();
  // The items by id: the first event, the last state and the last progress.
  const items = {own: new Map(), received: new Map()};
  // Failed rows that the engine has forgotten.
  const forgotten = new Set();
  // Ids that the peer can offer again.
  const dropped = [];
  // The removals of the user that were not undone, until the feed confirms them.
  const removals = new Set();
  const events = [];
  let cancelling = false;
  let lastId = 0;

  const removalOf = (side, id, addedId) =>
    [...removals].find((removal) => removal.side === side && removal.ids.has(id)) ??
    [...removals].find((removal) => removal.side === side && removal.addedIds.has(addedId));
  const isHidden = (side, id) => removalOf(side, id) !== undefined;
  const check = (right, what) => {
    if (!right) throw new Error(what);
  };

  function send({type, ids}) {
    check(ids.length > 0 && new Set(ids).size === ids.length, `${type} with ${ids}`);
    if (type === "remove") {
      for (const [id, {first}] of [...items.own]) {
        if (!ids.includes(id) && !ids.includes(first.addedId)) continue;
        check(cancelling || isHidden("own", id), `remove takes the visible ${id}`);
        items.own.delete(id);
        events.push({type: "ownItemRemoved", id, addedId: first.addedId});
      }
      return;
    }
    for (const id of ids) {
      const item = items.received.get(id);
      check(item, `${type} of ${id}, which is not listed`);
      check(isHidden("received", id) === (type === "dismiss"), `${type} of ${id}`);
      if (type === "dismiss") {
        items.received.delete(id);
        events.push(received(id, "dismissed"));
      }
      if (type === "pull") change(item, received(id, "pulled"));
      if (type === "stop") change(item, received(id, "available"));
    }
  }

  const model = createTrayModel({timers: clock.timers, send, onChange() {}, onFinished() {}});

  function change(item, event) {
    if (event.type === "progress") item.progress = event;
    else item.state = event;
    events.push(event);
  }

  function list(side, first) {
    items[side].set(first.id, {first});
    forgotten.delete(first.id);
    const removal = removalOf(side, first.id, first.addedId) ?? removalOf(side, first.replaces);
    removal?.ids.add(first.id);
    events.push(first);
  }

  const name = () => [...range(Math.floor(random() * 4)).map(() => pick(["a", "b", "c"])), `${lastId}`].join("/");
  const some = (side) => pick([...items[side]]) ?? [];

  function withdrawSome() {
    const [id, item] = some("received");
    if (!item) return;
    items.received.delete(id);
    dropped.push(id);
    const {state = "available", reason} = item.state ?? {};
    if (state !== "done" && (state !== "available" || reason)) forgotten.add(id);
    // A finished item is never withdrawn.
    events.push(state === "done" ? received(id, "dismissed") : withdrawn(id));
  }

  function replaceSome() {
    const [id, item] = some("received");
    if (!item) return;
    items.received.delete(id);
    dropped.push(id);
    list("received", {...item.first, id: `r${++lastId}`, replaces: id});
  }

  function offerAgain() {
    const id = pick(dropped);
    if (!id || items.received.has(id)) return;
    list("received", offer(id, name(), 100));
  }

  function changeSome(side) {
    const [id, item] = some(side);
    if (!item) return;
    if (chance(0.4) && item.first.kind === "file") change(item, progress(id, Math.floor(random() * 101), 100, side === "own"));
    else if (side === "own") change(item, ownState(id, pick(["offered", "queued", "sending", "sent", "delivered", "declined", "failed"])));
    else change(item, received(id, ...pick(receivedStates)));
  }

  // The visible items below a row.
  const itemsBelow = (row) => {
    if (row.children) return [...row.children].flatMap(itemsBelow);
    return row.totals ? [row] : [];
  };

  function act() {
    const side = pick(["own", "received"]);
    const row = pick(model.level(side, pick(["", "", "a/", "a/b/", "c/"])).rows);
    if (!row) return;
    const action = pick(model.actionsOf(row));
    if (action !== "remove") {
      cancelling = side === "own";
      model.act(side, row.key, action);
      cancelling = false;
      return;
    }
    const below = itemsBelow(row);
    const whole = side === "own" && !row.parent.parent;
    const removal = {
      side, ids: new Set(below.map(({id}) => id)), addedIds: new Set(whole ? below.map(({addedId}) => addedId) : []),
      committed: false,
    };
    removal.undo = model.act(side, row.key, "remove", () => {
      removal.committed = true;
    });
    removals.add(removal);
  }

  function undo() {
    const removal = pick([...removals]);
    if (!removal) return;
    removal.undo();
    if (!removal.committed) removals.delete(removal);
  }

  function deliver() {
    while (events.length > 0) model.apply(events.shift());
  }

  // Attaches again, while the user goes on.
  function replay() {
    model.apply(reset);
    model.apply(session);
    // Commands count for later: the state that is sent is that of the start.
    const state = ["own", "received"].flatMap((side) => [...items[side].values()].map((item) => ({...item})));
    for (const item of state) {
      for (const event of [item.first, item.state, item.progress]) if (event) model.apply(event);
      if (chance(0.02)) undo();
      if (chance(0.02)) clock.pass(random() * 3000);
    }
    model.apply(resetEnd);
    forgotten.clear();
  }

  function checkRows() {
    for (const removal of removals) {
      if (!removal.committed) continue;
      for (const id of removal.ids) check(!items[removal.side].has(id), `${id} was removed and is still listed`);
      for (const id of removal.ids) forgotten.delete(id);
      removals.delete(removal);
    }
    for (const side of ["own", "received"]) {
      const hidden = new Set([...removals].filter((removal) => removal.side === side).flatMap(({ids}) => [...ids]));
      const listed = new Set([...items[side].keys(), ...(side === "own" ? [] : forgotten)]);
      const want = listed.difference(hidden);
      const rows = itemsBelow(model.row(side, "")).map(({id}) => id);
      const got = new Set(rows);
      const differences = [...want.symmetricDifference(got)];
      check(differences.length === 0 && rows.length === got.size, `${side}: ${differences} should be hidden or shown`);
    }
  }

  const steps = [
    () => list("own", own(`o${++lastId}`, name(), 100, `added${lastId % 30}`)),
    () => list("received", offer(`r${++lastId}`, name(), 100, {held: Math.floor(random() * 100)})),
    () => list("received", {type: "offerReceived", id: `r${++lastId}`, kind: "text", text: "olá"}),
    () => changeSome("own"),
    () => changeSome("received"),
    () => changeSome("received"),
    withdrawSome,
    replaceSome,
    offerAgain,
    act,
    act,
    undo,
    () => clock.pass(random() * 3000),
    () => chance(0.05) && model.flush(),
    () => chance(0.1) && replay(),
  ];
  model.apply(session);
  for (const step of range(6000)) {
    pick(steps)();
    deliver();
    checkRows();
    if (step % 20 === 0) checkConsistency(model);
  }
  model.flush();
  deliver();
  checkRows();
  checkConsistency(model);
}
