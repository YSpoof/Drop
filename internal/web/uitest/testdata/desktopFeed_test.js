import {createDesktopFeed} from "../ui/desktopFeed.js";
import {equal} from "../harness/assert.js";
import {createClock} from "./clock.js";

const info = {type: "desktopInfo", platform: "linux", window: "app", computerName: "notebook-ana",
  siteOrigin: "https://drop.lzart.com.br"};
const settings = {type: "settings", autoDownload: false, name: ""};
const pageValues = (values = {}) => ({type: "pageValues", values});
const stats = {type: "stats", uploadFiles: 3, uploadBytes: 3000, downloadFiles: 1, downloadBytes: 10};
const reminder = {type: "reminder"};
const reset = {type: "reset"};
const resetEnd = {type: "resetEnd"};
const state = (...events) => [reset, info, pageValues(), stats, settings, ...events, resetEnd];
const failed = (command) => ({type: "commandFailed", command, reason: "system"});
const types = (events) => events.map(({type}) => type);

// The page with a stand-in of the app, which the test scripts.
function setup({notifications} = {}) {
  const clock = createClock();
  const sockets = [];
  class Socket {
    readyState = 0;
    sent = [];

    constructor(url) {
      this.url = url;
      sockets.push(this);
    }

    send(text) {
      this.sent.push(JSON.parse(text));
    }

    // The page closes it. The browser tells the page later.
    close() {
      if (this.readyState === 3) return;
      this.readyState = 3;
      queueMicrotask(() => this.onclose());
    }

    // The app accepts it and sends these events.
    accept(...events) {
      this.readyState = 1;
      this.say(...events);
    }

    say(...events) {
      for (const event of events) this.onmessage({data: JSON.stringify(event)});
    }

    // The app closes or refuses it.
    drop() {
      this.readyState = 3;
      this.onclose();
    }
  }
  const focused = {count: 0};
  const desk = createDesktopFeed({
    url: "ws://app/feed",
    parts: {
      WebSocket: Socket, Notification: notifications, focus: () => focused.count++, timers: clock.timers, now: clock.now,
    },
  });
  const events = [];
  desk.feed.subscribe((event) => events.push(event));
  return {
    ...desk, clock, sockets, focused,
    get app() {
      return sockets.at(-1);
    },
    take: () => events.splice(0),
  };
}

// A page that has the state of the app.
function attached(options) {
  const page = setup(options);
  page.app.accept(...state());
  page.take();
  return page;
}

// Refuses every attempt for this time.
function stayAway(page, seconds) {
  for (let second = 0; second < seconds; second++) {
    page.clock.pass(1000);
    if (page.app.readyState === 0) page.app.drop();
  }
}

function lists(...names) {
  const transfer = new DataTransfer();
  for (const name of names) transfer.items.add(new File(["x"], name));
  return transfer;
}

export const tests = {
  stateArrivesInOnePiece() {
    const page = setup();
    const [first, ...others] = state();
    page.app.accept(first, ...others.slice(0, -1));
    equal(page.take(), []);
    page.app.say(resetEnd);
    equal(page.take(), [reset, info, settings, resetEnd]);
  },

  laterListenerGetsTheState() {
    const page = attached();
    const started = {type: "sessionStarted", role: "guest", code: "4821"};
    const server = {type: "server", state: "connected", version: "2"};
    const code = {type: "code", code: "4821"};
    const connected = {type: "linkState", state: "connected", deviceId: "d", peerName: "Ana", lan: true, peer: "new"};
    const folder = {type: "desktopFolder", addedId: "f", name: "fotos"};
    const offer = (id) => ({type: "offerReceived", id, kind: "file", name: id, size: 10, held: 0});
    const received = (id, now) => ({type: "receivedState", id, state: now});
    const progress = (id, own = false) => ({type: "progress", id, own, bytes: 5, size: 10});
    const ownItem = (id) => ({type: "ownItem", id, addedId: "x", kind: "file", name: id, size: 10});
    const ownState = (id, now) => ({type: "ownState", id, addedId: "x", state: now});
    page.app.say(
      {...server, version: "1"}, {type: "sessionEnded", outcome: "lost"}, started, server, code, connected,
      folder, {...folder, addedId: "g"}, {...folder, addedId: "g", removed: true},
      offer("a"), offer("b"), offer("c"), offer("d"), received("a", "receiving"), progress("a"),
      received("b", "receiving"), progress("b"), received("b", "done"), received("c", "dismissed"),
      {type: "offerRemoved", id: "d"}, {...offer("e"), replaces: "a"},
      ownItem("o"), ownItem("p"), ownItem("q"), ownState("o", "sending"), progress("o", true),
      ownState("p", "sending"), progress("p", true), ownState("p", "offered"),
      {type: "ownItemRemoved", id: "q", addedId: "x"},
      offer("r"), received("r", "receiving"), {...progress("r"), bytes: 1}, progress("r"),
      {type: "commandFailed", command: "join", reason: "state"},
    );
    const seen = [];
    page.feed.subscribe((event) => seen.push(event));
    equal(seen, [
      reset, info, settings, {...started, linked: true}, server, code, connected, folder,
      offer("e"), offer("b"), received("b", "done"),
      ownItem("o"), ownState("o", "sending"), progress("o", true), ownItem("p"), ownState("p", "offered"),
      offer("r"), received("r", "receiving"), progress("r"), resetEnd,
    ]);
  },

  resetWithinTheState() {
    const page = setup();
    page.app.accept(reset, info, {type: "code", code: "1111"});
    page.app.say(...state());
    equal(page.take(), [reset, info, settings, resetEnd]);
  },

  clearedLists() {
    const page = attached();
    page.app.say({type: "sessionStarted", role: "host"}, {type: "offerReceived", id: "a", kind: "text", text: "Hi"});
    page.app.say(...state());
    page.take();
    const seen = [];
    page.feed.subscribe((event) => seen.push(event));
    equal(seen, [reset, info, settings, resetEnd]);
  },

  listenerThatLeaves() {
    const page = attached();
    const seen = [];
    const end = page.feed.subscribe(({type}) => {
      seen.push(type);
      if (type === "code") end();
    });
    page.app.say({type: "code", code: "4821"}, settings);
    equal(seen.at(-1), "code");
  },

  commandInsideAnEvent() {
    const page = attached();
    const order = [];
    page.feed.subscribe(({type}) => {
      if (type !== "offerReceived") return;
      page.feed.send({type: "pull", ids: ["a"]});
      order.push(`first ${page.app.sent.length}`);
    });
    page.feed.subscribe(({type}) => {
      if (type === "offerReceived") order.push(`second ${page.app.sent.length}`);
    });
    page.app.say({type: "offerReceived", id: "a", kind: "file", name: "a", size: 1, held: 0});
    equal(order, ["first 0", "second 0"]);
    equal(page.app.sent, [{type: "pull", ids: ["a"]}]);
  },

  listenerThatSubscribes() {
    const page = attached();
    const seen = [];
    let isFirst = true;
    page.feed.subscribe(({type}) => {
      if (type !== "code" || !isFirst) return;
      isFirst = false;
      page.feed.subscribe((event) => seen.push(event.type));
      seen.push("subscribed");
    });
    page.app.say({type: "code", code: "4821"}, settings);
    equal(seen, ["subscribed", "reset", "desktopInfo", "settings", "code", "resetEnd", "settings"]);
  },

  sameListenerTwice() {
    const page = attached();
    const seen = [];
    const listener = ({type}) => seen.push(type);
    const end = page.feed.subscribe(listener);
    page.feed.subscribe(listener);
    seen.length = 0;
    page.app.say(settings);
    end();
    page.app.say({type: "code", code: "4821"});
    equal(seen, ["settings", "settings", "code"]);
  },

  commandWithoutAType() {
    const page = attached();
    const invalid = {type: "commandFailed", command: "", reason: "invalid"};
    for (const command of [undefined, null, "host", {}, {type: 1}]) page.feed.send(command);
    equal([page.take(), page.app.sent], [Array(5).fill(invalid), []]);
  },

  jobThatThrows() {
    const page = attached();
    const errors = [];
    const report = globalThis.reportError;
    globalThis.reportError = (error) => errors.push(error.name);
    try {
      page.feed.send({type: "pull", ids: 1n}); // has no JSON form
      page.feed.send({type: "host"});
      page.app.say(settings);
      equal([errors, page.app.sent, page.take()], [["TypeError"], [{type: "host"}], [settings]]);
      page.app.drop();
      page.feed.send({type: "pull", ids: 1n});
      page.feed.send({type: "end"});
      page.clock.pass(1000);
      page.app.accept(...state());
      equal([errors.length, page.app.sent], [2, [{type: "end"}]]);
    } finally {
      globalThis.reportError = report;
    }
  },

  listenerThatThrows() {
    const page = attached();
    const errors = [];
    const report = globalThis.reportError;
    globalThis.reportError = (error) => errors.push(error.message);
    try {
      page.feed.subscribe(({type}) => {
        if (type === "code") throw new Error("broken");
      });
      const seen = [];
      page.feed.subscribe(({type}) => seen.push(type));
      page.app.say({type: "code", code: "4821"}, settings);
      equal(seen.slice(-2), ["code", "settings"]);
      equal(errors, ["broken"]);
    } finally {
      globalThis.reportError = report;
    }
  },

  // Lost connection to the app

  shortInterruption() {
    const page = attached();
    page.app.drop();
    page.clock.pass(999);
    equal(page.sockets.length, 1);
    page.clock.pass(1);
    equal(page.sockets.length, 2);
    page.app.accept(...state());
    page.clock.pass(120_000);
    equal(types(page.take()), ["reset", "desktopInfo", "settings", "resetEnd"]);
    equal([page.sockets.length, page.clock.pending], [2, 0]);
  },

  appAwayForLonger() {
    const page = attached();
    page.app.drop();
    for (let click = 0; click < 3; click++) page.host.pickFiles();
    page.feed.addFiles([new File([], "a.txt")]);
    stayAway(page, 2);
    page.clock.pass(999);
    equal(page.take(), []);
    stayAway(page, 1);
    equal(page.take(), [
      {type: "connectionLost"}, failed("pickFiles"), failed("pickFiles"), failed("pickFiles"), failed("dropped"),
    ]);
    page.host.openLink("https://example.com/");
    equal([page.take(), globalThis.dropBatches.size], [[failed("openLink")], 0]);
    const seen = [];
    page.feed.subscribe(({type}) => seen.push(type));
    equal(seen.slice(-2), ["resetEnd", "connectionLost"]);
    stayAway(page, 30);
    equal(page.take(), []);
    page.clock.pass(1000);
    page.app.accept(...state());
    equal(types(page.take()), ["reset", "desktopInfo", "settings", "resetEnd"]);
    equal(page.app.sent, []);
    page.feed.send({type: "host"});
    equal(page.app.sent, [{type: "host"}]);
  },

  appThatHasEnded() {
    const page = attached();
    page.app.drop();
    stayAway(page, 59);
    equal(types(page.take()), ["connectionLost"]);
    stayAway(page, 1);
    equal(page.take(), [{type: "appEnded"}]);
    const {length} = page.sockets;
    page.clock.pass(600_000);
    equal([page.sockets.length, page.clock.pending], [length, 0]);
    page.feed.send({type: "end"});
    equal(page.take(), [failed("end")]);
  },

  // It takes the connection or not, and never says anything.
  async appThatHangs() {
    for (const accepts of [false, true]) {
      const page = setup();
      const steps = async (seconds) => {
        for (let second = 0; second < seconds; second++) {
          if (accepts && page.app.readyState === 0) page.app.accept();
          page.clock.pass(1000);
          await Promise.resolve();
        }
      };
      page.feed.send({type: "host"});
      await steps(2);
      equal(page.take(), []);
      await steps(2);
      equal(page.take(), [{type: "connectionLost"}, failed("host")]);
      await steps(60);
      equal([page.take(), page.clock.pending], [[{type: "appEnded"}], 0]);
    }
  },

  // Only the first answer has a limit.
  longState() {
    const page = setup();
    page.app.accept(reset);
    page.clock.pass(30_000);
    page.app.say(...state().slice(1));
    equal([types(page.take()), page.sockets.length], [["reset", "desktopInfo", "settings", "resetEnd"], 1]);
  },

  // Timers of a hidden page can all be late at once.
  lateTimers() {
    const page = attached();
    page.app.drop();
    page.clock.jump(300_000);
    page.clock.pass(1000);
    equal(page.sockets.length, 2);
    page.app.accept(...state());
    equal(types(page.take()), ["reset", "desktopInfo", "settings", "resetEnd"]);
  },

  connectionLostWithinTheState() {
    const page = setup();
    page.app.accept(reset, info);
    page.app.drop();
    page.clock.pass(1000);
    page.app.accept(...state());
    equal(types(page.take()), ["reset", "desktopInfo", "settings", "resetEnd"]);
  },

  commandsWaitForTheApp() {
    const page = attached();
    page.app.drop();
    page.feed.send({type: "addText", text: "a"});
    page.feed.send({type: "host"});
    page.clock.pass(1000);
    page.app.accept(reset);
    equal(page.app.sent, []);
    page.app.say(...state().slice(1));
    equal(types(page.app.sent), ["addText", "host"]);
    equal(types(page.take()).includes("commandFailed"), false);
  },

  heldCommandsGoFirst() {
    const page = attached();
    page.feed.subscribe(({type}) => {
      if (type === "reset" || type === "resetEnd") page.feed.send({type: `${type}Seen`});
    });
    page.app.drop();
    page.feed.send({type: "addText", text: "a"});
    page.feed.send({type: "host"});
    page.clock.pass(1000);
    page.app.accept(...state());
    equal(types(page.app.sent), ["addText", "host", "resetSeen", "resetEndSeen"]);
  },

  detached() {
    const page = attached();
    page.app.say({type: "detached"}, settings, ...state());
    page.app.drop();
    page.clock.pass(600_000);
    equal([page.take(), page.sockets.length], [[{type: "detached"}], 1]);
    const seen = [];
    page.feed.subscribe(({type}) => seen.push(type));
    equal(seen.at(-1), "detached");
  },

  quitting() {
    const page = attached();
    page.feed.send({type: "quit"});
    page.app.say({type: "quitting"}, settings, ...state());
    page.app.drop();
    page.clock.pass(600_000);
    equal([page.app.sent, page.take(), page.sockets.length], [[{type: "quit"}], [{type: "quitting"}], 1]);
  },

  // Dropped objects

  dropWithoutAPath() {
    const page = attached();
    page.feed.addDropped(lists("a.txt", "b.txt", "c.txt"));
    const [batch] = globalThis.dropBatches.keys();
    equal(page.app.sent, [{type: "dropped", batch, count: 3}]);
    equal(globalThis.dropBatches.get(batch).map(({name}) => name), ["a.txt", "b.txt", "c.txt"]);
    page.app.say({type: "dropResult", batch, refused: [0, 2]});
    equal(page.take(), [{type: "dropResult", batch, refused: [0, 2], names: ["a.txt", "c.txt"]}]);
    equal(globalThis.dropBatches.size, 0);
  },

  filesWithoutAPath() {
    const page = attached();
    page.feed.addFiles([new File(["x"], "image.png")]);
    const [batch] = globalThis.dropBatches.keys();
    equal(page.app.sent, [{type: "dropped", batch, count: 1}]);
    page.app.say({type: "dropResult", batch, refused: [0]});
    equal(page.take(), [{type: "dropResult", batch, refused: [0], names: ["image.png"]}]);
    for (const nothing of [[], lists().files, null, undefined]) page.feed.addFiles(nothing);
    equal([page.app.sent.length, globalThis.dropBatches.size], [1, 0]);
  },

  // The input is emptied as soon as addFiles returns.
  filesOfAnInput() {
    const page = attached();
    const input = document.createElement("input");
    input.type = "file";
    input.files = lists("a.txt").files;
    page.feed.addFiles(input.files);
    input.value = "";
    equal([...globalThis.dropBatches.values()].map(({length}) => length), [1]);
  },

  largeDrop() {
    const page = attached();
    const before = Date.now();
    page.feed.addFiles(Array.from({length: 1001}, (_, index) => new File([], `${index}`)));
    const [{batch: first}] = page.app.sent;
    equal(page.app.sent.map(({batch, count}) => [batch - first, count]), [[0, 500], [1, 500], [2, 1]]);
    // An earlier load of the page has used smaller numbers.
    equal([first > before - 60_000, Number.isSafeInteger(first)], [true, true]);
    page.app.say({type: "dropResult", batch: first + 1, refused: [1]});
    equal(page.take()[0].names, ["501"]);
  },

  dropWhoseAnswerIsLost() {
    const page = attached();
    page.feed.addDropped(lists("a.txt"));
    page.app.drop();
    equal([page.take(), globalThis.dropBatches.size], [[failed("dropped")], 0]);
    // This one waits, and is sent once.
    page.feed.addDropped(lists("b.txt"));
    page.clock.pass(1000);
    page.app.accept(...state());
    const [[batch, [file]]] = globalThis.dropBatches;
    equal([page.app.sent, file.name], [[{type: "dropped", batch, count: 1}], "b.txt"]);
  },

  // The store

  valuesThatThePageStores() {
    const page = setup();
    equal([page.store.firstRunDue(), page.store.donationDue()], [false, false]);
    page.app.accept(...state());
    equal(page.store.firstRunDue(), true);
    equal(page.store.values(), {
      setupDone: false, visits: 0, donationAnchor: 0, notify: true, notifyOffered: false, developer: false,
      sentFiles: 3, sentBytes: 3000, receivedFiles: 1, receivedBytes: 10,
    });
    const seen = [];
    page.store.subscribe(({setupDone, notify}) => seen.push([setupDone, notify]));
    page.store.save({setupDone: true, notify: false, developer: false});
    equal(page.app.sent, [
      {type: "setPageValue", key: "setupDone", value: "true"},
      {type: "setPageValue", key: "notify", value: "false"},
    ]);
    equal([seen, page.store.firstRunDue()], [[[true, false]], false]);
  },

  valuesSavedWhileTheAppIsAway() {
    const page = attached();
    page.app.drop();
    page.store.save({setupDone: true});
    page.store.closeDonation();
    page.clock.pass(1000);
    page.app.accept(...state(reminder));
    equal([page.store.firstRunDue(), page.store.donationDue()], [false, false]);
    equal(types(page.app.sent), ["setPageValue", "closeReminder"]);
  },

  // The app has made the state after clear before it knew of the changes.
  valuesSavedAfterClear() {
    const page = setup();
    page.app.accept(...state(reminder));
    page.feed.send({type: "clear"});
    page.store.save({setupDone: true});
    page.store.closeDonation();
    page.app.say(...state(reminder));
    equal([page.store.firstRunDue(), page.store.donationDue()], [false, false]);
    // A new connection has what the app knows.
    page.app.drop();
    page.clock.pass(1000);
    page.app.accept(...state(reminder));
    equal([page.store.firstRunDue(), page.store.donationDue()], [true, true]);
  },

  notificationsInTheDefaultBrowser() {
    const page = setup();
    page.app.accept(reset, {...info, window: "tab"}, pageValues({notify: ""}), resetEnd);
    equal(page.store.values().notify, false);
    page.store.save({notify: true});
    equal([page.app.sent.length, page.store.values().notify], [1, true]);
  },

  donationReminder() {
    const page = setup();
    page.app.accept(...state(reminder));
    equal(types(page.take()).includes("reminder"), false);
    equal(page.store.donationDue(), true);
    const seen = [];
    page.store.subscribe(() => seen.push(page.store.donationDue()));
    page.app.say(...state(reminder));
    page.store.closeDonation();
    equal([seen, page.app.sent], [[true, false], [{type: "closeReminder"}]]);
    page.app.drop();
    page.clock.pass(1000);
    page.app.accept(...state());
    equal([seen, page.store.donationDue()], [[true, false, false], false]);
  },

  statistics() {
    const page = attached();
    const totals = () => {
      const {sentFiles, sentBytes, receivedFiles, receivedBytes} = page.store.values();
      return [sentFiles, sentBytes, receivedFiles, receivedBytes];
    };
    page.store.countFiles(true, 100);
    equal(totals(), [3, 3000, 1, 10]);
    page.app.say({...stats, uploadFiles: 4, uploadBytes: 3100});
    equal([totals(), page.take()], [[4, 3100, 1, 10], []]);
    page.store.resetStats();
    equal([totals(), page.app.sent], [[0, 0, 0, 0], [{type: "resetStats"}]]);
  },

  // The host

  hostFunctions() {
    const page = attached();
    page.host.pickFiles();
    page.host.pickFolder();
    page.host.openLink("https://example.com/");
    page.host.newerBuild();
    equal(page.app.sent, [
      {type: "pickFiles"}, {type: "pickFolder"}, {type: "openLink", url: "https://example.com/"},
    ]);
    equal([page.host.defaultName(), page.host.shareLink("4821")], ["notebook-ana", "https://drop.lzart.com.br/?c=4821"]);
  },

  async clickOnTheNotification() {
    const shown = [];
    class Notification {
      static permission = "granted";
      isClosed = false;

      constructor(title, options) {
        Object.assign(this, {title, options});
        shown.push(this);
      }

      close() {
        this.isClosed = true;
      }
    }
    const page = attached({notifications: Notification});
    equal(await page.host.notify("Drop", {body: "1"}), true);
    const [{title, options}] = shown;
    equal([title, options, page.app.sent], ["Drop", {tag: "transfersEnded", body: "1"}, []]);
    shown[0].onclick();
    equal([shown[0].isClosed, page.focused.count, page.app.sent], [true, 1, [{type: "raise"}]]);
    Notification.permission = "default";
    equal([await page.host.notify("Drop"), shown.length], [false, 1]);
  },
};
