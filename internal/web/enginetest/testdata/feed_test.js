// The feed with a scripted server and a scripted peer, with a test for each
// scenario of session-feed, under its name. Those about attaching are in
// feedAttach_test.js, those about copies and the end of transfers in
// feedFiles_test.js.

import {equal} from "../harness/assert.js";
import {
  code, examples, FeedPage, FeedStore, find, folderFile, Interface, link, lost, minute, noName, peerFile, typesOf,
} from "./feedDoubles.js";
import {settle} from "./memLink.js";
import {brokenFile, repeatId} from "./scriptPeer.js";

export const timeout = 60_000;

const ended = {type: "sessionEnded", outcome: "ended"};
const failed = (command, reason) => ({type: "commandFailed", command, reason});
const received = (digit, state, reason) => (
  {type: "receivedState", id: repeatId(digit), state, ...(reason && {reason})}
);

const textOf = (event) => JSON.stringify(Object.entries(event).sort());

/** Runs test with values that every draw of random bytes repeats: 0, 1, 2, ... */
async function withCountedIds(test) {
  let draws = 0;
  crypto.getRandomValues = (target) => target.fill(draws++);
  try {
    await test();
  } finally {
    delete crypto.getRandomValues;
  }
}

const command = (name, changes) => ({...examples.commands.find((each) => each.name === name).json, ...changes});

// Plays all events of the examples, with the commands of the examples.
async function playExamples(produced) {
  const watch = async (page) => produced.push(...(await page.ui.take()));

  const page = await FeedPage.load({keepsStart: true});
  await page.send(command("setName"), command("setAutoDownload"), command("setAutoDownload", {on: false}));
  page.feed.addFiles([folderFile("photos/a.jpg")]);
  await settle();
  await page.send(command("addText"));
  const broken = brokenFile("b.jpg", new Uint8Array(10), 0, "NotReadableError");
  page.feed.addFiles([Object.assign(broken, {webkitRelativePath: "photos/b.jpg"})]);
  await page.send(command("join"), command("join"));
  await page.server.welcome();
  await page.server.tell({type: "joinFailed", reason: "away"});
  await page.pass(5000);
  await page.paired();
  await page.peer.open();

  const video = peerFile("1", "videos/c.mp4");
  await page.peer.offerText("2", "Hi");
  await page.peer.offer(video, peerFile("4", "d.txt"), peerFile("5", "e.txt"));
  await page.peer.tell({type: "withdraw", id: repeatId("5")});
  await page.send(command("dismiss"));
  const own = repeatId("03").slice(0, 32);
  await page.peer.pull(own);
  await page.peer.tell({type: "credit", bytes: 10});
  await page.pass(100);
  await page.peer.tell({type: "fail", id: own, reason: "space", stream: 1});
  await page.send(command("pull"));
  await page.peer.send([video], 400);
  await page.pass(100);
  await page.send(command("stop"), command("pull"));
  await page.server.lose();
  await page.server.welcome();
  await page.paired();
  await page.relinked({sessionId: repeatId("b")});
  const again = {...video, digit: "3", id: repeatId("3")};
  await page.peer.offer(again);
  await page.peer.send([again]);
  await page.send(command("save"));
  page.store.remove(repeatId("3"));
  await page.send(command("end"), command("remove"));
  await page.pass(1000);
  produced.push(...(await page.attach()));
  await page.send(command("clear"));
  await watch(page);

  const limited = await FeedPage.load();
  await limited.join();
  await limited.server.tell({type: "joinFailed", reason: "rateLimited", retryAfter: 60});
  await watch(limited);

  const old = await FeedPage.load();
  await old.linkedGuest({v: 3});
  await watch(old);

  const host = await FeedPage.load();
  await host.send(command("host"));
  await host.server.welcome();
  await host.server.tell({type: "code", code, token: "code-token"});
  await host.visited();
  await host.server.tell({type: "peerLeft", reason: "left"});
  await host.visited("peer-device", "00000000000000cc");
  await host.peer.open({v: 3});
  await host.visited("peer-device", "00000000000000bb");
  await host.peer.open();
  await watch(host);
  await host.add("a", "b", "c");
  const next = await FeedPage.load({earlier: host, keepsStart: true});
  await next.send({type: "host"});
  await watch(next);

  const saver = await FeedPage.load();
  await saver.send({});
  await saver.linkedGuest();
  await saver.peer.offer(video);
  await saver.send({type: "pull", ids: [video.id]}, {type: "stop", ids: [video.id]});
  await saver.pass(1000);
  await saver.send({type: "pull", ids: [video.id]});
  await saver.peer.send([video]);
  await watch(saver);
  const later = await FeedPage.load({earlier: saver});
  await later.linkedGuest();
  await later.peer.offer({...video, digit: "7", id: repeatId("7")});
  await watch(later);

  await watch(await FeedPage.load({openStore: () => Promise.reject(new Error("no worker")), keepsStart: true}));

  const {RTCPeerConnection} = globalThis;
  delete globalThis.RTCPeerConnection;
  try {
    const store = new FeedStore();
    store.inMemory = true;
    const bare = await FeedPage.load({store});
    navigator.standalone = true;
    await bare.send({type: "clear"});
    await watch(bare);
  } finally {
    globalThis.RTCPeerConnection = RTCPeerConnection;
    delete navigator.standalone;
  }
}

const messages = {
  async eachExampleOfAnEventIsProduced() {
    const produced = [];
    await withCountedIds(() => playExamples(produced));
    const texts = new Set(produced.map(textOf));
    const absent = examples.events.filter(({json}) => !texts.has(textOf(json)));
    if (absent.length === 0) return;
    const [{name, json}] = absent;
    const near = produced.filter(({type}) => type === json.type).map((event) => JSON.stringify(event));
    throw new Error(`${absent.length} not produced, first ${name}: ${JSON.stringify(json)}\nnot in ${near.join("\n")}`);
  },

  async eachExampleOfACommandIsAccepted() {
    const page = await FeedPage.load();
    for (const {json} of examples.commands) {
      await page.send(json);
      const refused = find(await page.ui.take("commandFailed"), "commandFailed");
      if (refused?.reason === "invalid") throw new Error(`${json.type} is refused`);
      for (const field of Object.keys(json).filter((name) => name !== "type")) {
        await page.send({...json, [field]: undefined}, {...json, [field]: 7});
        await page.ui.expect(failed(json.type, "invalid"), failed(json.type, "invalid"));
      }
    }
  },
};

const items = {
  async folderOfTwoFiles() {
    const page = await FeedPage.load();
    page.feed.addFiles([folderFile("photos/a"), folderFile("photos/b")]);
    const [a, b] = await page.ui.take("ownItem");
    equal([a.name, b.name, a.addedId === b.addedId, a.id === b.id], ["photos/a", "photos/b", true, false]);
    await page.send({type: "remove", ids: [a.addedId]}); // folderRemoved
    await page.ui.expect(
      {type: "ownItemRemoved", id: a.id, addedId: a.addedId},
      {type: "ownItemRemoved", id: b.id, addedId: b.addedId},
    );
  },

  async fileDelivered() {
    const page = await FeedPage.load();
    const [id] = await page.add("a");
    await page.linkedGuest();
    await page.peer.pull(id);
    await page.peer.tell({type: "ack", id});
    const states = await page.ui.take("ownState");
    equal(states.map(({state}) => state), ["queued", "sending", "sent", "delivered"]);
  },

  async offerWithStoredBytes() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    const file = peerFile("1", "a");
    const {data} = file;
    await page.peer.offer(file);
    await page.send({type: "pull", ids: [file.id]});
    await page.peer.send([file], 300);
    await page.peer.lose();
    // A receiver that has restarted knows only what is stored.
    const next = await FeedPage.load({store: page.store});
    await next.linkedGuest();
    await next.ui.take();
    await next.peer.offer({...file, digit: "2", id: repeatId("2"), data});
    await next.ui.expect({type: "offerReceived", id: repeatId("2"), kind: "file", name: "a", size: 1000, held: 300});
    await next.send({type: "pull", ids: [repeatId("2")]});
    await next.peer.send([{...file, id: repeatId("2")}]);
    equal((await next.ui.take("receivedState")).map(({state}) => state), ["pulled", "receiving", "done"]);
    equal(next.store.finished(repeatId("2")), data);
  },

  async progressOfAResumedDownload() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    const file = peerFile("1", "a");
    await page.peer.offer(file);
    await page.send({type: "pull", ids: [file.id]});
    await page.peer.send([file], 300);
    await page.relinked();
    await page.peer.offer(file);
    await page.ui.take();
    await page.peer.send([file], 310);
    await page.pass(100);
    equal(await page.ui.take("progress"), [{type: "progress", id: file.id, own: false, bytes: 310, size: 1000}]);
  },

  async interruptedItemOfferedAgainByARestartedPeer() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    const files = [peerFile("1", "a"), peerFile("2", "b")];
    await page.peer.offer(...files);
    await page.send({type: "pull", ids: files.map(({id}) => id)});
    await page.relinked({sessionId: repeatId("b")});
    await page.ui.take();
    const next = {...files[0], digit: "3", id: repeatId("3")};
    await page.peer.offer(next);
    const offer = {type: "offerReceived", id: next.id, kind: "file", name: "a", size: 1000, held: 0};
    await page.ui.expect({...offer, replaces: files[0].id}, received("3", "pulled"));
    // It has the place of the earlier one, which no event mentions any more.
    const offers = (await page.attach()).filter(({type}) => type === "offerReceived");
    equal(offers.map(({id}) => id), [next.id, files[1].id]);
    equal(offers[0], offer);
  },

  async textArrives() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    await page.ui.take();
    await page.peer.offerText("1", "Hi");
    await page.ui.expect({type: "offerReceived", id: repeatId("1"), kind: "text", text: "Hi"}, received("1", "done"));
  },

  async unknownReason() {
    const page = await FeedPage.load();
    const [id] = await page.add("a");
    await page.linkedGuest();
    await page.ui.take();
    await page.peer.tell({type: "fail", id, reason: "diskOnFire"});
    equal((await page.ui.take("ownState"))[0].reason, "unknown");
  },

  async sessionEndsDuringADownload() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    await page.peer.offer(peerFile("1", "a"));
    await page.send({type: "pull", ids: [repeatId("1")]});
    await page.peer.lose();
    await page.ui.take();
    await page.server.tell({type: "peerLeft", reason: "disconnected"}, {type: "joinFailed", reason: "invalid"});
    const events = await page.ui.take("receivedState", "sessionEnded");
    equal(events, [received("1", "failed", "sessionEnded"), lost]);
  },

  async pullOfAWithdrawnItem() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    await page.peer.offer(peerFile("1", "a"), peerFile("2", "b"));
    await page.peer.tell({type: "withdraw", id: repeatId("1")});
    await page.ui.take();
    await page.send({type: "pull", ids: [repeatId("1"), repeatId("2")]});
    await page.ui.expect(received("2", "pulled"));
  },

  async folderOfDownloadsCancelled() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    const id = (i) => String(i).padStart(32, "0");
    const offer = {type: "offer", kind: "file", size: 5, mtime: 1000, head: "0".repeat(64)};
    const offers = Array.from({length: 5000}, (_, i) => ({...offer, id: id(i), name: `f/${i}`}));
    await page.peer.tell(...offers);
    const ids = offers.map((each) => each.id);
    await page.send({type: "pull", ids});
    await page.ui.take();
    await page.send({type: "stop", ids});
    const states = await page.ui.take();
    equal([states.length, new Set(states.map(({state}) => state))], [5000, new Set(["available"])]);
    equal((await page.attach()).length, 4 + 2 * 5000);
  },

  async listCleanedUp() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    await page.peer.offerText("1", "Hi");
    await page.ui.take();
    await page.send({type: "dismiss", ids: [repeatId("1")]});
    await page.ui.expect(received("1", "dismissed"));
    equal((await page.attach()).some(({id}) => id), false);
  },
};

const sessions = {
  async hostGetsACode() {
    const page = await FeedPage.load();
    await page.host();
    const up = {type: "server", state: "connected", version: "server-1", clientVersion: 7};
    await page.ui.expect({type: "sessionStarted", role: "host"}, up, {type: "code", code});
  },

  async wrongCode() {
    const page = await FeedPage.load();
    await page.join();
    await page.ui.take();
    await page.server.tell({type: "joinFailed", reason: "invalid"});
    await page.ui.expect(
      {type: "joinFailed", reason: "invalid"},
      {type: "sessionEnded", outcome: "joinFailed", reason: "invalid"},
    );
  },

  async linkLostAndBack() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    await page.ui.take();
    await page.relinked();
    await page.ui.expect(link("reconnecting"), link("connecting"), link("connected", {peer: "returned"}));
  },

  async hostComesBack() {
    const page = await FeedPage.load();
    await page.join();
    await page.ui.take();
    const away = {type: "joinFailed", reason: "away"};
    for (let i = 0; i < 3; i++) {
      await page.server.tell(away);
      await page.pass(5000);
    }
    await page.paired();
    await page.ui.expect(away, {type: "linkState", state: "connecting", reason: "away"}, away, away, link("connecting"));
  },

  async hostStaysAway() {
    const page = await FeedPage.load();
    await page.join();
    for (let i = 0; i < 119; i++) {
      await page.server.tell({type: "joinFailed", reason: "away"});
      await page.pass(5000);
    }
    equal(find(await page.ui.take(), "sessionEnded"), undefined);
    await page.pass(minute);
    await page.ui.expect({type: "sessionEnded", outcome: "joinFailed", reason: "away"});
  },

  async joinWhileHosting() {
    const page = await FeedPage.load();
    await page.host();
    await page.ui.take();
    await page.send({type: "join", code}, {type: "host"}, {type: "clear"});
    await page.ui.expect(failed("join", "state"), failed("host", "state"), failed("clear", "state"));
    await page.visited();
    await page.ui.expect(link("connecting"));
  },

  async end() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    await page.ui.take();
    await page.send({type: "end"});
    equal(page.peer.take("bye").length, 1);
    await page.ui.expect(ended);
    await page.send({type: "end"});
    await page.ui.expect();
  },

  async filesAddedBeforePairing() {
    const page = await FeedPage.load();
    await page.add("a", "b");
    await page.host();
    await page.visited();
    await page.peer.open();
    equal(page.peer.take("offer").map(({name}) => name), ["a", "b"]);
  },

  async interfaceAfterTheEnd() {
    const page = await FeedPage.load();
    const ids = await page.add("a", "b");
    await page.linkedGuest();
    await page.peer.pull(...ids);
    await page.peer.tell({type: "ack", id: ids[0]}, {type: "bye"});
    const states = (await page.attach()).filter(({type}) => type === "ownState");
    equal(states.map(({id, state}) => [id, state]), [[ids[0], "delivered"], [ids[1], "offered"]]);
  },

  async nextSessionWithAnotherDevice() {
    const page = await FeedPage.load();
    await page.add("a");
    await page.linkedGuest();
    const before = page.peer.take("hello")[0].sessionId;
    // What is still being read belongs to the earlier session too.
    page.feed.addFiles([new File(["b"], "b")]);
    page.feed.send({type: "end"});
    page.feed.send({type: "clear"});
    await page.host();
    await page.visited("other-device");
    await page.peer.open({deviceId: "other-device"});
    equal(typesOf(page.peer.messages), ["hello", "offersEnd"]);
    equal(page.peer.take("hello")[0].sessionId === before, false);
  },

  // The browser reads a folder for as long as it takes.
  async folderReadDuringAClear() {
    const page = await FeedPage.load();
    const drop = () => {
      const read = Promise.withResolvers();
      const file = {isFile: true, name: "a", file: (found) => found(new File(["a"], "a"))};
      const parts = [[file], []];
      const readEntries = (found) => read.promise.then(() => found(parts.shift()));
      const entry = {isDirectory: true, name: "photos", createReader: () => ({readEntries})};
      page.feed.addDropped({items: [{kind: "file", webkitGetAsEntry: () => entry}]});
      return read.resolve;
    };
    const finish = drop();
    await page.send({type: "clear"});
    await page.ui.take();
    finish();
    await page.ui.expect();
    drop()();
    equal((await page.ui.take()).map(({name}) => name), ["photos/a"]);
  },

  async interfaceAfterClearing() {
    const page = await FeedPage.load();
    await page.add(..."abcde");
    await page.linkedGuest();
    const files = [..."12345"].map((digit) => peerFile(digit, digit));
    await page.peer.offer(...files);
    await page.send({type: "pull", ids: files.map(({id}) => id)});
    await page.peer.send(files); // They are saved together.
    await page.send({type: "end"});
    equal((await page.attach()).filter(({type}) => type === "ownItem" || type === "offerReceived").length, 10);
    const other = new Interface(page.feed);
    await other.take();
    await page.ui.take();
    await page.send({type: "clear"});
    for (const ui of [page.ui, other]) {
      equal(typesOf(await ui.take()), ["reset", "browserInfo", "settings", "resetEnd"]);
    }
  },
};

const refusals = {
  async textTooLong() {
    const page = await FeedPage.load();
    for (const text of ["a".repeat(20_000), "", "\u0007"]) {
      await page.send({type: "addText", text});
      await page.ui.expect(failed("addText", "text"));
    }
    await page.send({type: "addText", text: "a".repeat(16_384)});
    equal(typesOf(await page.ui.take()), ["ownItem"]);
  },

  async wrongField() {
    const page = await FeedPage.load();
    const wrong = [
      {type: "join", code: "48"}, {type: "join", code: 4821}, {type: "stop", id: "a"}, {type: "stop", ids: "a"},
      {type: "pull", ids: [1]}, {type: "setAutoDownload", on: "true"}, {type: "somethingNew"},
      {type: "toString"},
    ];
    for (const each of wrong) {
      await page.send(each);
      await page.ui.expect(failed(each.type, "invalid"));
    }
    for (const nothing of [null, undefined, "host", {}, {type: 1}]) {
      await page.send(nothing);
      await page.ui.expect(failed("", "invalid"));
    }
    equal(page.connections.length, 0);
    await page.send({type: "stop", ids: [], later: true});
    await page.ui.expect();
  },
};

const settings = {
  async automaticDownloadSwitchedOn() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    await page.peer.offer(peerFile("1", "a"), peerFile("2", "b"), peerFile("3", "c"));
    await page.ui.take();
    await page.send({type: "setAutoDownload", on: true});
    const pulled = ["1", "2", "3"].map((digit) => received(digit, "pulled"));
    await page.ui.expect({...noName, autoDownload: true}, ...pulled);
  },

  async programRestarted() {
    const page = await FeedPage.load();
    await page.send({type: "setAutoDownload", on: true}, {type: "setName", name: "Ana"});
    const next = await FeedPage.load({earlier: page});
    equal(await next.attach(), [{type: "settings", autoDownload: true, name: "Ana"}]);
    await next.linkedGuest();
    await next.ui.take();
    await next.peer.offer(peerFile("1", "a"));
    equal(typesOf(await next.ui.take()), ["offerReceived", "receivedState"]);
    // It also holds for the engine after a clear.
    await next.send({type: "end"}, {type: "clear"});
    await next.linkedGuest();
    await next.peer.offer(peerFile("2", "b"));
    equal(next.peer.take("pull").length, 1);
  },

  async defaultName() {
    const page = await FeedPage.load();
    const nameSent = async () => {
      await page.join();
      await page.send({type: "end"});
      return page.server.hello.name;
    };
    equal(await nameSent(), "Celular Android");
    await page.send({type: "setName", name: "Ana"});
    equal(await nameSent(), "Ana");
    await page.send({type: "setName", name: "  "});
    equal(await nameSent(), "Celular Android");
    equal(await page.attach().then(([settings]) => settings), noName);
    await page.send({type: "setName", name: `${"a".repeat(99)}\u{1f600}`});
    equal(await nameSent(), `${"a".repeat(99)}\ufffd`);
    await page.ui.take();
    await page.send({type: "setName", name: ""});
    await page.ui.expect(noName);
    equal(await nameSent(), "Celular Android");
  },

  // Both tabs are in one window here, which has to be told of a change as the
  // browser tells it to the other tabs. The tab that made the change hears it too.
  async settingsChangedInTwoTabs() {
    const stored = async (key) => {
      dispatchEvent(new StorageEvent("storage", {key}));
      await settle();
    };
    const page = await FeedPage.load();
    const other = await FeedPage.load({keepsStorage: true});
    await other.linkedGuest();
    await other.peer.offer(peerFile("1", "a"));
    await other.ui.take();

    await page.send({type: "setName", name: "Ana"});
    await stored("deviceName");
    await other.ui.expect({...noName, name: "Ana"});
    await page.send({type: "setAutoDownload", on: true});
    await stored("autoDownload");
    const both = {type: "settings", autoDownload: true, name: "Ana"};
    await other.ui.expect(both, received("1", "pulled"));
    await page.ui.expect({...noName, name: "Ana"}, both);

    await page.send({type: "setAutoDownload", on: false});
    await stored("autoDownload");
    await other.ui.expect({...both, autoDownload: false});
    await other.peer.offer(peerFile("2", "b"));
    equal(typesOf(await other.ui.take()), ["offerReceived"]);
    equal(other.peer.take("pull").flatMap(({items}) => items).length, 1);

    // What is not a setting, or is already known, changes nothing.
    await page.ui.take();
    await stored("interface");
    await stored("deviceName");
    await page.ui.expect();
    const next = await FeedPage.load({keepsStorage: true});
    equal((await next.attach())[0], {type: "settings", autoDownload: false, name: "Ana"});
    localStorage.clear();
    await stored(null);
    await other.ui.expect(noName);
  },

  async storageThatThrows() {
    const own = ["localStorage", "sessionStorage"].map((name) => [name, Object.getOwnPropertyDescriptor(window, name)]);
    const page = await FeedPage.load();
    await page.join();
    for (const [name] of own) {
      Object.defineProperty(window, name, {
        configurable: true,
        get() {
          throw new DOMException("refused", "SecurityError");
        },
      });
    }
    const ids = [];
    try {
      for (let i = 0; i < 2; i++) {
        const blocked = await FeedPage.load({keepsStorage: true});
        await blocked.send({type: "setName", name: "Ana"});
        await blocked.join();
        const {deviceId: first, name} = blocked.server.hello;
        await blocked.send({type: "end"}, {type: "clear"});
        await blocked.join();
        equal([blocked.server.hello.deviceId, name, /^[0-9a-f]{32}$/.test(first)], [first, "Ana", true]);
        ids.push(first);
      }
    } finally {
      for (const [name, descriptor] of own) Object.defineProperty(window, name, descriptor);
    }
    equal(new Set([...ids, page.server.hello.deviceId]).size, 3);
  },

  async deviceIdIsKept() {
    const page = await FeedPage.load();
    await page.join();
    const {deviceId} = page.server.hello;
    equal(/^[0-9a-f]{32}$/.test(deviceId), true);
    const next = await FeedPage.load({earlier: page});
    await next.join();
    equal(next.server.hello, {kind: "web", version: "build-1", deviceId, name: "Celular Android"});
    localStorage.setItem("deviceId", "an id of version 1");
    const other = await FeedPage.load({earlier: next});
    await other.join();
    equal(/^[0-9a-f]{32}$/.test(other.server.hello.deviceId), true);
  },
};

const keptSession = {
  async hostPageReloaded() {
    const page = await FeedPage.load();
    await page.host();
    const ids = await page.add("a", "b", "c", "d", "e");
    await page.visited();
    await page.peer.open();
    await page.peer.tell(...ids.slice(0, 2).map((id) => ({type: "ack", id})));
    const next = await FeedPage.load({earlier: page, keepsStart: true});
    const saved = {type: "sessionSaved", role: "host", code, ownItems: 3};
    equal((await next.ui.take())[3], saved);
    equal(await next.attach(), [noName, saved]);
    await next.host();
    equal(find(await next.ui.take(), "code"), {type: "code", code});
    equal(find(await next.attach(), "sessionSaved"), undefined);
  },

  async reloadedGuestContinues() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    const next = await FeedPage.load({earlier: page});
    await next.linkedGuest();
    const events = (await next.ui.take()).filter(({type}) => type !== "server");
    equal(events, [
      {type: "sessionStarted", role: "guest", code},
      {type: "linkState", state: "reconnecting", deviceId: "peer-device"},
      link("connecting"),
      link("connected", {peer: "new"}),
    ]);
  },

  async pageInTheBackground() {
    const page = await FeedPage.load();
    await page.linkedGuest();
    page.browser.onHidden();
    equal(page.store.checkpoints, 1);
    const {time} = JSON.parse(sessionStorage.getItem("session"));
    await page.pass(1000);
    page.browser.onHidden();
    equal(JSON.parse(sessionStorage.getItem("session")).time, time + 1000);
    await page.ui.take();
    page.browser.onClose();
    page.browser.onReturned();
    await settle();
    equal(page.connections.length, 2);
  },
};

const browser = {
  async storageWorkerBlocked() {
    const openStore = () => Promise.reject(new Error("no worker"));
    const page = await FeedPage.load({openStore, keepsStart: true});
    await page.ui.expect(
      {type: "reset"},
      {type: "browserInfo", storage: "memory", fileLimit: 536870912, saveByTap: false, missing: ["storage"]},
      noName,
      {type: "resetEnd"},
    );
    page.feed.addFiles([new File(["a"], "a")]);
    for (const {json} of examples.commands) {
      await page.send(json);
      const events = await page.ui.take();
      equal(events.length, 1);
      if (json.type.startsWith("set")) equal(events[0].type, "settings");
      else equal(events, [failed(json.type, "unsupported")]);
    }
    equal(await page.attach(), [{type: "settings", autoDownload: true, name: "Ana"}]);
  },

  async pageThatCannotRunASession() {
    const {RTCPeerConnection} = globalThis;
    delete globalThis.RTCPeerConnection;
    try {
      const page = await FeedPage.load({keepsStart: true});
      equal((await page.ui.take())[1].missing, ["webRtc"]);
      await page.send({type: "host"}, {type: "join", code}, {type: "addText", text: "a"});
      const events = await page.ui.take();
      equal(events.slice(0, 2), [failed("host", "unsupported"), failed("join", "unsupported")]);
      equal(events[2].type, "ownItem");
    } finally {
      globalThis.RTCPeerConnection = RTCPeerConnection;
    }
  },

  async privateWindowWithoutStorage() {
    const store = new FeedStore();
    store.inMemory = true;
    const page = await FeedPage.load({store, keepsStart: true});
    equal((await page.ui.take())[1], {
      type: "browserInfo", storage: "memory", fileLimit: 536870912, saveByTap: false, missing: [],
    });
  },
};

export const tests = {
  ...messages, ...items, ...sessions, ...refusals, ...settings, ...keptSession, ...browser,
};
