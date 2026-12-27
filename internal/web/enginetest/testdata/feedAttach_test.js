// Interfaces that attach to the feed and detach from it, with a test for each
// scenario of session-feed about it, under its name.

import {equal} from "../harness/assert.js";
import {code, FeedPage, find, Interface, link, lost, noName, peerFile, typesOf} from "./feedDoubles.js";
import {brokenFile, repeatId} from "./scriptPeer.js";

export const timeout = 60_000;

// A repeatable stream of numbers below n.
function generator(seed) {
  let state = seed;
  return (n) => {
    state = (Math.imul(state, 1664525) + 1013904223) >>> 0;
    return (state >>> 8) % n;
  };
}

// What an interface shows after these events: the lists in their order, the last
// progress of what moves, the session and the limit of a download.
function shownAfter(events) {
  const moving = ["sending", "sent", "pulled", "receiving"];
  let items = [];
  let session = {};
  let settings;
  let info;
  let linked = false;
  const at = (id) => items.findIndex((item) => item.first.id === id);
  for (const event of events) {
    const {type, id, state, replaces, ...rest} = event;
    switch (type) {
      case "reset":
        [items, session, linked] = [[], {}, false];
        break;
      case "browserInfo":
        info = event;
        break;
      case "settings":
        settings = event;
        break;
      case "ownItem":
      case "offerReceived": {
        const place = at(replaces);
        items.splice(place < 0 ? items.length : place, place < 0 ? 0 : 1, {first: {type, id, ...rest}});
        break;
      }
      case "ownState":
      case "receivedState":
        if (state === "dismissed") {
          items.splice(at(id), 1);
          break;
        }
        items[at(id)].state = event;
        if (!moving.includes(state)) delete items[at(id)].progress;
        break;
      case "progress":
        items[at(id)].progress = event;
        break;
      case "ownItemRemoved":
      case "offerRemoved":
        items.splice(at(id), 1);
        break;
      case "sessionStarted":
        linked ||= rest.linked ?? false;
        session = {role: rest.role, code: rest.code};
        break;
      case "linkState":
        linked ||= state === "connected" || state === "reconnecting";
        session[type] = event;
        break;
      case "server":
      case "code":
      case "sessionEnded":
        session[type] = event;
        break;
    }
  }
  return {items, session, settings, info, linked};
}

// Lets both sides do anything, also what does not fit the state, and attaches
// after each step.
async function playRandomly(seed) {
  const random = generator(seed);
  const page = await FeedPage.load({keepsStart: true});
  const all = [];
  const pick = (list) => list[random(list.length)];
  const digits = [..."123456789abc"];
  const names = new Map(); // of the files of the peer, by digit
  const files = () => [...names].map(([digit, content]) => ({...content, digit, id: repeatId(digit)}));
  const itemIds = (type) => {
    const {items} = shownAfter(all);
    return items.filter(({first}) => first.type === type).map(({first}) => first.id);
  };
  const some = (list) => list.filter(() => random(3) === 0);
  const received = () => some(itemIds("offerReceived"));

  const steps = [
    () => page.send({type: "pull", ids: received()}),
    () => page.send({type: "pull", ids: received()}),
    () => page.send({type: "stop", ids: received()}),
    () => page.send({type: "dismiss", ids: received().slice(0, 1)}),
    () => page.send({type: "remove", ids: some(itemIds("ownItem")).slice(0, 1)}),
    () => page.send({type: "setAutoDownload", on: random(2) === 0}),
    () => page.send({type: "addText", text: `text ${random(100)}`}),
    () => page.feed.addFiles([new File(["0123456789"], `own ${random(100)}`)]),
    () => page.pass(100 + random(1000)),
    () => page.pass(100),
    async () => {
      if (names.size === digits.length) return;
      const digit = digits[names.size];
      names.set(digit, peerFile(pick(digits), `folder/${digit}`));
      await page.peer.offer(files().at(-1));
    },
    async () => {
      const file = pick(files().filter(({id}) => page.peer.pulls.has(id)));
      if (!file) return;
      await page.peer.send([file], random(3) === 0 ? undefined : 500);
      if (random(4) > 0) await page.pass(100);
    },
    () => page.peer.pull(...some(itemIds("ownItem"))),
    () => page.peer.tell(...some(itemIds("ownItem")).map((id) => ({type: pick(["ack", "decline", "stop"]), id}))),
    () => page.peer.tell({type: "credit", bytes: 10}),
    () => page.peer.tell(...some(files()).slice(0, 1).map(({id}) => ({type: "withdraw", id}))),
    () => page.peer.tell({type: "offersEnd"}),
    () => page.downloads.opened.at(-1)?.fail(pick(["canceled", "worker"])),
    () => page.downloads.refuse(pick(["refused", "memory"])),
    () => page.changeMode(pick(["stream", "memory"])),
    // The link is lost. A restarted peer offers the same content under new ids.
    async () => {
      const isRestarted = random(2) === 0;
      if (isRestarted) {
        const contents = [...names.values()];
        const unused = digits.filter((digit) => !names.has(digit));
        names.clear();
        for (const content of contents.slice(0, unused.length)) names.set(unused.shift(), content);
      }
      await page.relinked({sessionId: repeatId(isRestarted ? pick(digits) : "a")});
      await page.peer.offer(...files());
      await page.peer.tell({type: "offersEnd"});
    },
    async () => {
      if (random(3) > 0) return;
      await page.send({type: "end"});
      if (random(2) === 0) await page.send({type: "clear"});
      await page.linkedGuest();
      await page.peer.offer(...files());
    },
  ];
  await page.linkedGuest();
  for (let n = 0; n < 60; n++) {
    await pick(steps)();
    all.push(...(await page.ui.take()));
    const replayed = await page.attach(true);
    equal(shownAfter(replayed), shownAfter(all));
    // A progress of an item that does not move is nowhere in the replay.
    const kept = shownAfter(replayed).items.filter(({progress}) => progress).length;
    equal(replayed.filter(({type}) => type === "progress").length, kept);
  }
}

export const tests = {
  async commandInsideAnEvent() {
    const page = await FeedPage.load();
    const first = new Interface(page.feed, ({type, id}) => {
      if (type === "offerReceived") page.feed.send({type: "pull", ids: [id]});
    });
    const second = new Interface(page.feed);
    await page.linkedGuest();
    await Promise.all([first.take(), second.take()]);
    await page.peer.offer(peerFile("1", "a"));
    for (const ui of [first, second]) {
      equal(typesOf(await ui.take()), ["offerReceived", "receivedState"]);
    }
  },

  async commandsKeepTheirOrder() {
    const page = await FeedPage.load();
    const inner = new Interface(page.feed, ({type, name}) => {
      if (type === "settings" && name === "1") page.feed.send({type: "setName", name: "2"});
    });
    await inner.take();
    await page.send({type: "setName", name: "1"}, {type: "setName", name: "3"});
    equal((await page.ui.take("settings")).map(({name}) => name), ["1", "2", "3"]);
  },

  async listenerThatFails() {
    const page = await FeedPage.load();
    const errors = [];
    const report = globalThis.reportError;
    globalThis.reportError = (error) => errors.push(error.message);
    try {
      page.feed.subscribe(({type}) => {
        if (type === "ownItem") throw new Error("broken");
      });
      const ui = new Interface(page.feed);
      await ui.take();
      await page.send({type: "addText", text: "a"});
      equal([errors, typesOf(await ui.take())], [["broken"], ["ownItem"]]);
    } finally {
      globalThis.reportError = report;
    }
  },

  async endedSubscription() {
    const page = await FeedPage.load();
    const ui = new Interface(page.feed);
    ui.end();
    await ui.take();
    await page.send({type: "addText", text: "a"});
    await ui.expect();
  },

  // Before the page knows whether there is a service worker.
  async stateIsSentAtOnce() {
    const page = await FeedPage.load({mode: null});
    const seen = [];
    page.feed.subscribe(({type}) => seen.push(type));
    equal(seen, ["reset", "browserInfo", "settings", "resetEnd"]);
  },

  async interfaceAttachesDuringATransfer() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    const files = [peerFile("1", "a"), peerFile("2", "b"), peerFile("3", "c")];
    await page.peer.offer(...files);
    await page.send(...files.map(({id}) => ({type: "pull", ids: [id]})));
    await page.peer.send(files.slice(0, 2));
    await page.peer.send([files[2]], 300);
    await page.pass(100);
    const events = (await page.attach()).slice(-7);
    equal(typesOf(events), [
      "offerReceived", "receivedState", "offerReceived", "receivedState", "offerReceived", "receivedState", "progress",
    ]);
    equal(events.filter(({state}) => state).map(({state}) => state), ["done", "done", "receiving"]);
    equal(events.at(-1), {type: "progress", id: files[2].id, own: false, bytes: 300, size: 1000});
  },

  async emptyEngine() {
    const page = await FeedPage.load({keepsStart: true});
    await page.ui.expect(
      {type: "reset"},
      {type: "browserInfo", missing: []},
      noName,
      {type: "resetEnd"},
    );
  },

  async removedItem() {
    const page = await FeedPage.load();
    const [id] = await page.add("a");
    await page.send({type: "remove", ids: [id]});
    equal(await page.attach(), [noName]);
  },

  async pastEventsAreNotRepeated() {
    const page = await FeedPage.load();
    await page.send({type: "pull"});
    page.feed.addFiles([brokenFile("b", new Uint8Array(1), 0, "NotReadableError")]);
    await page.join();
    await page.server.tell({type: "joinFailed", reason: "away"});
    equal(typesOf(await page.attach()), ["settings", "sessionStarted", "server", "linkState"]);
  },

  async secondSession() {
    const page = await FeedPage.load();
    await page.host();
    await page.send({type: "end"}, {type: "join", code: "1234"});
    equal(await page.attach(), [noName, {type: "sessionStarted", role: "guest", code: "1234"}]);
  },

  async afterAnEndedSession() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    await page.peer.lose();
    await page.server.tell({type: "peerLeft", reason: "disconnected"}, {type: "joinFailed", reason: "invalid"});
    const events = await page.attach();
    equal(typesOf(events), ["settings", "sessionStarted", "server", "linkState", "sessionEnded"]);
    equal(events.at(-1), lost);
    await page.send({type: "clear"});
    equal(await page.attach(), [noName]); // attachedAgainAfterClearing
  },

  async attachedWhileReconnecting() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    equal(find(await page.ui.take(), "sessionStarted"), {type: "sessionStarted", role: "guest", code});
    await page.peer.lose();
    const events = await page.attach();
    equal(find(events, "sessionStarted"), {type: "sessionStarted", role: "guest", code, linked: true});
    equal(find(events, "linkState"), link("connecting"));
    await page.send({type: "end"}, {type: "join", code});
    equal(find(await page.attach(), "sessionStarted").linked, true);
    await page.send({type: "end"}, {type: "clear"}, {type: "join", code});
    equal(find(await page.attach(), "sessionStarted"), {type: "sessionStarted", role: "guest", code});
  },

  // An interface that attaches within an event gets the state after it.
  async detachedWithinTheReplay() {
    const page = await FeedPage.load();
    const seen = [];
    page.feed.subscribe((event) => {
      if (event.type !== "ownItem" || seen.length > 0) return;
      const end = page.feed.subscribe(({type}) => {
        seen.push(type);
        if (type === "browserInfo") end();
      });
    });
    await page.send({type: "addText", text: "a"}, {type: "addText", text: "b"});
    equal(seen, ["reset", "browserInfo"]);
  },

  async sameListenerTwice() {
    const page = await FeedPage.load();
    const seen = [];
    const listener = ({type}) => seen.push(type);
    const ends = [page.feed.subscribe(listener), page.feed.subscribe(listener)];
    seen.length = 0;
    await page.send({type: "addText", text: "a"});
    ends[0]();
    await page.send({type: "addText", text: "b"});
    ends[1]();
    await page.send({type: "addText", text: "c"});
    equal(seen, ["ownItem", "ownItem", "ownItem"]);
  },

  async failedDownload() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    const file = peerFile("1", "a");
    await page.peer.offer(file);
    await page.send({type: "pull", ids: [file.id]});
    await page.peer.send([file], 400);
    await page.pass(100);
    equal((await page.attach()).at(-1).bytes, 400);
    await page.peer.tell({type: "fail", id: file.id, reason: "read", stream: 1});
    equal((await page.attach()).at(-1), {type: "receivedState", id: file.id, state: "failed", reason: "read"});
  },

  // Nothing of it is kept, so the next pull begins at 0.
  async interruptedDownloadThatIsPulledAgain() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    const file = peerFile("1", "a");
    await page.peer.offer(file);
    await page.send({type: "pull", ids: [file.id]});
    await page.peer.send([file], 400);
    await page.pass(100);
    const last = {type: "receivedState", id: file.id};
    await page.peer.lose();
    equal((await page.attach()).at(-1), {...last, state: "available", reason: "interrupted"});
    await page.peer.open();
    await page.peer.offer(file);
    await page.send({type: "pull", ids: [file.id]});
    equal((await page.attach()).at(-1), {...last, state: "pulled"});
  },

  async replayOfRandomEvents() {
    for (let round = 0; round < 20; round++) {
      const seed = crypto.getRandomValues(new Uint32Array(1))[0];
      try {
        await playRandomly(seed);
      } catch (error) {
        throw new Error(`seed ${seed}: ${error.message}`, {cause: error});
      }
    }
  },
};
