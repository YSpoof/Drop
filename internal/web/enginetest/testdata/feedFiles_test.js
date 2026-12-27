// The files of the feed: the end of all transfers, copies, batches and saving,
// with a test for each scenario of session-feed and browser-transfer, under its
// name.

import {equal} from "../harness/assert.js";
import {code, downloads, FeedPage, peerFile} from "./feedDoubles.js";
import {settle} from "./memLink.js";
import {repeatId} from "./scriptPeer.js";

export const timeout = 60_000;

const ended = (received, delivered, failed) => ({type: "transfersEnded", received, delivered, failed});
const copy = (state, digits, name) => (
  {type: "copyState", ids: [...digits].map(repeatId), state, ...(name && {name})}
);
const filesOf = (digits, folder = "") => [...digits].map((digit) => peerFile(digit, `${folder}${digit}.txt`));
const idsOf = (files) => files.map(({id}) => id);
const pull = (files) => ({type: "pull", ids: idsOf(files)});

/** A guest with an open link on which the peer has offered files. */
async function offered(files, options) {
  const page = await FeedPage.load(options);
  await page.linkedGuest();
  await page.peer.offer(...files);
  await page.ui.take();
  return page;
}

/** The session is lost: the host does not come back. */
async function loseSession(page) {
  await page.peer.lose();
  await page.server.tell({type: "peerLeft", reason: "disconnected"}, {type: "joinFailed", reason: "invalid"});
}

const endOfTransfers = {
  async mixedEnd() {
    const files = filesOf("12345");
    const page = await offered(files);
    const [own] = await page.add("own");
    await page.send(pull(files));
    await page.peer.pull(own);
    await page.peer.send(files.slice(0, 4));
    await page.peer.tell({type: "ack", id: own});
    await page.pass(2000);
    equal([await page.ui.take("transfersEnded"), page.isRunning], [[], true]);
    const {stream} = page.peer.pulls.get(files[4].id);
    await page.peer.tell({type: "fail", id: files[4].id, reason: "read", stream});
    equal(page.isRunning, false);
    await page.pass(999);
    equal(await page.ui.take("transfersEnded"), []);
    await page.pass(1);
    equal(await page.ui.take("transfersEnded"), [ended(4, 1, 1)]);
    await page.pass(5000);
    equal(await page.ui.take("transfersEnded"), []);
  },

  async anotherTransferWithinTheSecond() {
    const files = filesOf("12");
    const page = await offered(files);
    await page.send(pull(files.slice(0, 1)));
    await page.peer.send(files.slice(0, 1));
    await page.pass(900);
    await page.send(pull(files.slice(1)));
    await page.pass(900);
    await page.peer.send(files.slice(1));
    await page.pass(1000);
    equal(await page.ui.take("transfersEnded"), [ended(2, 0, 0)]);
  },

  async failedFileThatIsPulledAgain() {
    const [file] = filesOf("1");
    const page = await offered([file]);
    await page.send(pull([file]));
    await page.peer.tell({type: "fail", id: file.id, reason: "read", stream: 1});
    await page.send(pull([file]));
    await page.peer.send([file]);
    await page.pass(1000);
    equal(await page.ui.take("transfersEnded"), [ended(1, 0, 0)]);
  },

  async linkLostInBetween() {
    const [file] = filesOf("1");
    const page = await offered([file]);
    const [own] = await page.add("own");
    await page.send(pull([file]));
    await page.peer.pull(own);
    await page.peer.lose();
    await page.pass(20_000);
    equal([await page.ui.take("transfersEnded"), page.isRunning], [[], true]);
    await page.peer.open();
    await page.peer.tell({type: "ack", id: own});
    await page.peer.offer(file);
    await page.peer.send([file]);
    await page.pass(1000);
    equal(await page.ui.take("transfersEnded"), [ended(1, 1, 0)]);
  },

  async sessionEndsWithUnfinishedFiles() {
    const files = filesOf("1234");
    const page = await offered(files);
    const [own] = await page.add("own");
    await page.send(pull(files));
    await page.peer.pull(own);
    await page.peer.send(files.slice(0, 3));
    await loseSession(page);
    await page.pass(1000);
    equal(await page.ui.take("transfersEnded"), [ended(3, 0, 2)]);
    equal((await page.attach()).find(({type, id}) => type === "ownState" && id === own).state, "offered");
  },

  // The end of the link comes first, and the end of the session up to 2 seconds
  // later.
  async sessionEndedByTheUser() {
    const page = await offered([]);
    const [own] = await page.add("own");
    await page.peer.pull(own);
    page.peer.isSlow = true;
    await page.send({type: "end"});
    await page.pass(1500);
    equal(await page.ui.take("transfersEnded", "sessionEnded"), []);
    await page.peer.release();
    await page.pass(1000);
    equal(await page.ui.take("transfersEnded", "sessionEnded"), [
      {type: "sessionEnded", outcome: "ended"}, ended(0, 0, 1),
    ]);
  },

  async linkWithAnotherDevice() {
    const files = filesOf("12");
    const page = await FeedPage.load();
    await page.host();
    await page.visited();
    await page.peer.open();
    await page.peer.offer(...files);
    await page.send(pull(files));
    await page.peer.send(files.slice(0, 1));
    await page.peer.lose();
    await page.server.tell({type: "peerLeft", reason: "disconnected"});
    await page.pass(5000);
    equal([await page.ui.take("transfersEnded"), downloads], [[], []]);
    await page.visited("other-device", "00000000000000bb");
    await page.peer.open({deviceId: "other-device"});
    await page.pass(1000);
    equal([await page.ui.take("transfersEnded"), downloads], [[ended(1, 0, 1)], ["1.txt"]]);
  },

  async onlyAText() {
    const page = await offered([]);
    await page.peer.offerText("1", "Hi");
    await page.send({type: "addText", text: "a"});
    const {id} = page.peer.take("offer")[0];
    await page.peer.tell({type: "ack", id});
    await page.pass(5000);
    equal(await page.ui.take("transfersEnded", "copyState"), []);
  },

  async stoppedTransfers() {
    const [file] = filesOf("1");
    const page = await offered([file]);
    const [first, second] = await page.add("first", "second");
    await page.send(pull([file]));
    await page.peer.pull(first, second);
    await page.send({type: "stop", ids: [file.id]}, {type: "remove", ids: [second]});
    equal(page.isRunning, true);
    await page.peer.tell({type: "stop", id: first});
    equal(page.isRunning, false);
    await page.pass(1000);
    equal(await page.ui.take("transfersEnded"), [ended(0, 0, 0)]);
  },

  // The peer has the file already, however its second pull ends.
  async deliveredFileThatIsPulledAgain() {
    const page = await offered([]);
    const [own] = await page.add("own");
    await page.peer.pull(own);
    await page.peer.tell({type: "ack", id: own});
    await page.pass(1000);
    equal(await page.ui.take("transfersEnded"), [ended(0, 1, 0)]);
    for (const type of ["ack", "stop"]) {
      await page.peer.pull(own);
      equal(page.isRunning, true);
      await page.peer.tell({type, id: own});
      equal(page.isRunning, false);
      await page.pass(1000);
      equal(await page.ui.take("transfersEnded"), [ended(0, 0, 0)]);
    }
  },

  async onlyStoppedFiles() {
    const [file] = filesOf("1");
    const page = await offered([file]);
    await page.send(pull([file]), {type: "stop", ids: [file.id]});
    await page.pass(1000);
    equal(await page.ui.take("transfersEnded"), [ended(0, 0, 0)]);
  },

  async senderReloadsDuringADownload() {
    const files = filesOf("123");
    const page = await offered(files);
    await page.send(pull(files.slice(0, 2)));
    await page.peer.send(files.slice(0, 1), 300);
    await page.relinked({sessionId: repeatId("b")});
    await page.peer.tell({type: "offersEnd"});
    equal(page.isRunning, false);
    await page.pass(1000);
    equal(await page.ui.take("transfersEnded"), [ended(0, 0, 2)]);
  },

  async clearedWithinTheSecond() {
    const [file] = filesOf("1");
    const page = await offered([file]);
    await page.send(pull([file]));
    await page.peer.send([file]);
    await page.send({type: "end"}, {type: "clear"});
    await page.pass(5000);
    equal(await page.ui.take("transfersEnded"), []);
  },
};

const batches = {
  async threeFilesSavedAsOneZip() {
    const files = filesOf("123", "photos/");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files.slice(0, 2));
    equal([await page.ui.take("copyState"), downloads], [[copy("ready", "1"), copy("ready", "2")], []]);
    await page.peer.send(files.slice(2));
    equal(await page.ui.take("copyState"), [copy("ready", "3"), copy("saved", "123", "photos.zip")]);
    equal(downloads, ["photos.zip"]);
    // Each item has its last state for an interface that attaches later.
    equal((await page.attach()).filter(({type}) => type === "copyState"), [
      copy("saved", "1", "photos.zip"), copy("saved", "2", "photos.zip"), copy("saved", "3", "photos.zip"),
    ]);
  },

  async folderWithFailedFiles() {
    const files = filesOf("1234", "photos/");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files.slice(0, 2));
    await page.peer.tell({type: "fail", id: files[2].id, reason: "read", stream: 3});
    await page.send({type: "stop", ids: [files[3].id]});
    equal((await page.ui.take("copyState")).at(-1), copy("saved", "12", "photos.zip"));
  },

  async automaticDownloadOfManySmallFiles() {
    const page = await offered([]);
    await page.send({type: "setAutoDownload", on: true});
    const files = Array.from({length: 100}, (_, i) => (
      {...peerFile("1", `photos/${i}`, 10), id: String(i).padStart(32, "0")}
    ));
    const offers = files.map(({id, name}) => (
      {type: "offer", kind: "file", id, name, size: 10, mtime: 1000, head: "0".repeat(64)}
    ));
    for (const [i, file] of files.entries()) {
      await page.peer.tell(offers[i]);
      await page.peer.send([file]);
      await page.pass(20);
    }
    await page.pass(5000);
    equal(downloads, []);
    await page.peer.tell({type: "offersEnd"});
    await page.pass(1000);
    equal(downloads, ["photos.zip"]);
    equal((await page.ui.take("copyState")).at(-1).ids, idsOf(files));
  },

  async linkLostDuringABatch() {
    const files = filesOf("1234", "photos/");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files.slice(0, 2));
    await page.relinked();
    await page.peer.offer(...files);
    await page.peer.tell({type: "offersEnd"});
    await page.peer.send(files.slice(2, 3));
    await page.pass(5000);
    equal(downloads, []);
    await page.peer.send(files.slice(3));
    equal((await page.ui.take("copyState")).at(-1), copy("saved", "1234", "photos.zip"));
  },

  async restartedPeerDuringABatch() {
    const files = filesOf("12", "photos/");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files.slice(0, 1));
    await page.relinked({sessionId: repeatId("b")});
    const next = {...files[1], id: repeatId("3"), digit: "3"};
    await page.peer.offer(next);
    await page.peer.send([next]);
    equal((await page.ui.take("copyState")).at(-1), copy("saved", "13", "photos.zip"));
  },

  async sessionEndsDuringABatch() {
    const files = filesOf("123", "photos/");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files.slice(0, 2));
    await loseSession(page);
    equal(downloads, ["photos.zip"]);
    // The third continues in the next session, in a batch of its own.
    await page.send({type: "join", code});
    await page.server.welcome();
    await page.paired();
    await page.peer.open();
    await page.peer.offer(...files);
    await page.peer.send(files.slice(2));
    await page.pass(5000);
    equal(downloads.length, 1);
    await page.peer.tell({type: "offersEnd"});
    await page.pass(1000);
    equal(downloads, ["photos.zip", "3.txt"]);
  },

  async pulledBeforeTheLinkIsBack() {
    const files = filesOf("12", "photos/");
    const page = await offered(files);
    await page.peer.lose();
    await page.send(pull(files));
    equal(page.isRunning, true);
    await page.peer.open();
    await page.peer.offer(...files);
    await page.peer.send(files);
    equal(downloads, ["photos.zip"]);
  },

  async oneFileSavedEarlier() {
    const files = filesOf("123", "photos/");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files.slice(0, 1));
    await page.send({type: "save", ids: [files[0].id]});
    await page.peer.send(files.slice(1));
    await page.pass(200);
    equal((await page.ui.take("copyState")).filter(({state}) => state === "saved"), [
      copy("saved", "1", "1.txt"), copy("saved", "23", "photos.zip"),
    ]);
  },

  // The stop ends the batch before the save has an answer.
  async savedAndStoppedInOneTask() {
    const files = filesOf("123");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files.slice(0, 2));
    page.feed.send({type: "save", ids: [files[0].id]});
    page.feed.send({type: "stop", ids: [files[2].id]});
    await page.pass(200);
    equal(downloads, ["1.txt", "2.txt"]);
  },

  async pulledBetweenTwoSessions() {
    const files = filesOf("12", "photos/");
    const page = await offered(files);
    await page.send({type: "end"}, {type: "setAutoDownload", on: true});
    await page.linkedGuest();
    await page.peer.offer(...files, peerFile("3", "3.txt"));
    await page.peer.tell({type: "offersEnd"});
    await page.peer.send([...files, peerFile("3", "3.txt")]);
    await page.pass(1200);
    equal(downloads, ["photos.zip", "3.txt"]);
  },

  async allFilesSavedEarlier() {
    const page = await offered([]);
    await page.send({type: "setAutoDownload", on: true});
    await page.peer.offer(...filesOf("12"));
    await page.peer.tell({type: "offersEnd"});
    await page.peer.send(filesOf("12"));
    await page.send({type: "save", ids: idsOf(filesOf("1"))}, {type: "save", ids: idsOf(filesOf("2"))});
    await page.pass(5000);
    equal(downloads, ["1.txt", "2.txt"]);
  },
};

/** A guest whose files finish at once, each in a batch of its own. */
async function finishedTogether(digits, folder) {
  const files = filesOf(digits, folder);
  const page = await offered(files);
  await page.send(...files.map((file) => pull([file])));
  await page.peer.send(files);
  return page;
}

const savedCopies = async (page) => (await page.ui.take("copyState")).filter(({state}) => state === "saved");

const automaticSaves = {
  async manyBatchesEndAtOnce() {
    const digits = "123456789abcd";
    const page = await finishedTogether(digits);
    equal(downloads, ["1.txt"]);
    const copies = await page.ui.take("copyState");
    equal(copies.filter(({state}) => state === "ready").length, 13);
    equal(copies.filter(({state}) => state === "saved"), [copy("saved", "1", "1.txt")]);
    for (const digit of digits.slice(1)) {
      const {length} = downloads;
      await page.pass(199);
      equal([downloads.length, await page.ui.take("copyState")], [length, []]);
      await page.pass(1);
      equal(downloads.slice(length), [`${digit}.txt`]);
      equal(await page.ui.take("copyState"), [copy("saved", digit, `${digit}.txt`)]);
    }
    await page.pass(5000);
    equal(downloads.length, 13);
  },

  async savedByTheUserWhileOthersWait() {
    const page = await finishedTogether("1234");
    await page.pass(100);
    await page.ui.take();
    page.feed.send({type: "save", ids: [repeatId("3")]});
    equal(downloads, ["1.txt", "3.txt"]);
    // The next one keeps its distance to this save too.
    await page.pass(199);
    equal(await savedCopies(page), [copy("saved", "3", "3.txt")]);
    await page.pass(1);
    equal(await savedCopies(page), [copy("saved", "2", "2.txt")]);
    await page.pass(5000);
    equal(await savedCopies(page), [copy("saved", "4", "4.txt")]);
    equal(downloads, ["1.txt", "3.txt", "2.txt", "4.txt"]);
  },

  async partOfAWaitingBatchSavedByTheUser() {
    const files = filesOf("1234", "photos/");
    const page = await offered(files);
    await page.send(pull(files.slice(0, 1)), pull(files.slice(1)));
    await page.peer.send(files);
    await page.send({type: "save", ids: [files[1].id]});
    await page.pass(5000);
    equal(await savedCopies(page), [
      copy("saved", "1", "1.txt"), copy("saved", "2", "2.txt"), copy("saved", "34", "photos.zip"),
    ]);
  },

  async dismissedWhileWaiting() {
    const page = await finishedTogether("123");
    await page.send({type: "dismiss", ids: [repeatId("2")]});
    await page.pass(200);
    equal(downloads, ["1.txt", "3.txt"]);
    await page.pass(5000);
    equal(downloads.length, 2);
  },

  // The interface clears the lists as soon as it has the end of the session.
  async clearedOnTheEndOfTheSession() {
    const files = filesOf("1234", "photos/");
    const page = await offered(files);
    await page.send(pull(files.slice(0, 2)), pull(files.slice(2)));
    await page.peer.send([files[0], files[2]]);
    page.feed.subscribe((event) => {
      if (event.type === "sessionEnded") page.feed.send({type: "clear"});
    });
    await page.send({type: "end"});
    await page.pass(5000);
    equal((await page.ui.take("sessionEnded", "resetEnd")).map(({type}) => type), ["sessionEnded", "resetEnd"]);
    equal(downloads, ["1.txt", "3.txt"]);
  },

  async sessionEndsWhileFilesWait() {
    const page = await finishedTogether("12345", "photos/");
    await page.pass(100);
    equal(downloads, ["1.txt"]);
    await page.send({type: "end"});
    equal(downloads, ["1.txt", "photos.zip"]);
    equal(await savedCopies(page), [copy("saved", "1", "1.txt"), copy("saved", "2345", "photos.zip")]);
    await page.pass(5000);
    equal([downloads.length, await savedCopies(page)], [2, []]);
  },

  async clearedWhileFilesWait() {
    const page = await finishedTogether("123456", "photos/");
    await page.send({type: "end"});
    await page.ui.take();
    await page.send({type: "clear"});
    const events = await page.ui.take();
    await page.pass(5000);
    equal(downloads, ["1.txt", "photos.zip"]);
    // All are saved, so none is left to be listed.
    equal(events.filter(({type}) => type === "offerReceived" || type === "copyState"), []);
    await page.ui.expect();
  },
};

/** A guest that has received files, which are saved together. */
async function done(digits) {
  const files = filesOf(digits);
  const page = await offered(files);
  await page.send(pull(files));
  await page.peer.send(files);
  await page.ui.take();
  downloads.length = 0;
  return page;
}

const saving = {
  async saveAgain() {
    const page = await done("1");
    await page.pass(600_000);
    await page.ui.take();
    // The download starts before send returns.
    page.feed.send({type: "save", ids: [repeatId("1")]});
    equal(downloads, ["1.txt"]);
    await page.ui.expect(copy("saved", "1", "1.txt"));
    await page.send({type: "save", ids: [repeatId("1"), repeatId("1"), repeatId("9")]});
    equal(downloads, ["1.txt", "1.txt"]);
  },

  async copyRemoved() {
    const page = await done("12");
    page.store.remove(repeatId("1"));
    await page.ui.expect(copy("gone", "1"));
    await page.send({type: "save", ids: [repeatId("1"), repeatId("2")]});
    await page.ui.expect(copy("gone", "1"), copy("saved", "2", "2.txt"));
    equal(downloads, ["2.txt"]);
    equal((await page.attach()).filter(({type}) => type === "copyState").map(({state}) => state), ["gone", "saved"]);
  },

  async dismissedFile() {
    const page = await done("1");
    await page.send({type: "dismiss", ids: [repeatId("1")]}, {type: "save", ids: [repeatId("1")]});
    equal((await page.ui.take()).map(({state}) => state), ["dismissed"]);
    equal([downloads, page.store.files], [[], []]);
  },

  async listsCleared() {
    const files = filesOf("12");
    const page = await offered(files);
    await page.send(pull(files.slice(0, 1)));
    await page.peer.send(files.slice(0, 1));
    navigator.standalone = true;
    try {
      await page.send(pull(files.slice(1)));
      await page.peer.send(files.slice(1));
      await page.send({type: "end"});
      await page.ui.take();
      await page.send({type: "clear"});
      const events = (await page.ui.take()).slice(3);
      const [{id}] = events;
      equal(events, [
        {type: "offerReceived", id, kind: "file", name: "2.txt", size: 1000, held: 1000},
        {type: "receivedState", id, state: "done"},
        {type: "copyState", ids: [id], state: "ready"},
        {type: "resetEnd"},
      ]);
    } finally {
      delete navigator.standalone;
    }
    const next = await FeedPage.load({earlier: page, keepsStart: true});
    const [{ids}] = await next.ui.take("copyState");
    await next.send({type: "save", ids});
    equal(downloads, ["2.txt"]);
  },

  // The browser gets a minute to start a download, which passes at once here.
  async objectURLOfAReplacedItem() {
    const page = await offered(filesOf("1"));
    navigator.standalone = true;
    await page.send(pull(filesOf("1")));
    await page.peer.send(filesOf("1"));
    delete navigator.standalone;
    const next = await FeedPage.load({earlier: page, keepsStart: true});
    const [{ids}] = await next.ui.take("copyState");
    const {setTimeout} = globalThis;
    const {createObjectURL, revokeObjectURL} = URL;
    const urls = new Set();
    globalThis.setTimeout = (run, limit, ...args) => setTimeout(run, limit === 60_000 ? 0 : limit, ...args);
    URL.createObjectURL = (blob) => {
      const url = createObjectURL.call(URL, blob);
      urls.add(url);
      return url;
    };
    URL.revokeObjectURL = (url) => urls.delete(url);
    try {
      await next.send({type: "save", ids});
      equal(urls.size, 1);
      await next.linkedGuest();
      await next.peer.offer({...filesOf("1")[0], id: repeatId("2"), digit: "2"});
      equal((await next.ui.take("offerReceived"))[0].replaces, ids[0]);
      const later = Promise.withResolvers();
      setTimeout(later.resolve, 20);
      await later.promise;
      equal(urls.size, 0);
    } finally {
      globalThis.setTimeout = setTimeout;
      Object.assign(URL, {createObjectURL, revokeObjectURL});
    }
  },

  // A file that was saved before a reload is not shown as one to save.
  async savedFileOfferedAfterAReload() {
    const page = await done("1");
    const next = await FeedPage.load({earlier: page});
    await next.linkedGuest();
    await next.ui.take();
    await next.peer.offer({...filesOf("1")[0], id: repeatId("2"), digit: "2"});
    equal((await next.ui.take("receivedState", "copyState")).map(({state}) => state), ["done", "saved"]);
  },

  async homeScreen() {
    const own = ["canShare", "share"].map((name) => [name, Object.getOwnPropertyDescriptor(navigator, name)]);
    const shared = [];
    let share = async () => {};
    const replace = (name, value) => Object.defineProperty(navigator, name, {value, configurable: true, writable: true});
    replace("standalone", true);
    replace("canShare", () => true);
    replace("share", (data) => {
      shared.push(data.files[0].name);
      return share();
    });
    try {
      const page = await offered(filesOf("12"));
      await page.send(pull(filesOf("12")));
      await page.peer.send(filesOf("12"));
      equal(await page.ui.take("copyState"), [copy("ready", "1"), copy("ready", "2")]); // fileFinished
      equal([shared, downloads], [[], []]);
      const save = {type: "save", ids: [repeatId("1")]};
      share = () => Promise.reject(new DOMException("closed", "AbortError")); // shareSheetClosed
      await page.send(save);
      await page.ui.expect();
      share = () => Promise.reject(new DOMException("refused", "NotAllowedError"));
      await page.send(save);
      navigator.canShare = () => false; // fileThatCannotBeShared
      await page.send(save);
      const refused = {type: "commandFailed", command: "save", reason: "share"};
      await page.ui.expect(refused, refused);
      navigator.canShare = () => true;
      share = async () => {};
      page.feed.send(save);
      equal([shared, downloads], [["1.txt", "1.txt", "1.txt"], []]);
      await settle();
      await page.ui.expect(copy("saved", "1", "1.txt"));
    } finally {
      delete navigator.standalone;
      for (const [name, descriptor] of own) {
        if (descriptor) Object.defineProperty(navigator, name, descriptor);
        else delete navigator[name];
      }
    }
  },
};

export const tests = {...endOfTransfers, ...batches, ...automaticSaves, ...saving};
