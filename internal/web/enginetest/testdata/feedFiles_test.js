// The files of the feed: received ones on their way into downloads of the browser,
// and the end of all transfers, with a test for each scenario of session-feed and
// browser-transfer, under its name.

import {equal} from "../harness/assert.js";
import {code, FeedPage, largeOffer, peerFile, typesOf} from "./feedDoubles.js";
import {repeatId} from "./scriptPeer.js";

export const timeout = 60_000;

const ended = (received, delivered, failed) => ({type: "transfersEnded", received, delivered, failed});
const filesOf = (digits, folder = "") => [...digits].map((digit) => peerFile(digit, `${folder}${digit}.txt`));
const idsOf = (files) => files.map(({id}) => id);
const pull = (files) => ({type: "pull", ids: idsOf(files)});
const stop = (files) => ({type: "stop", ids: idsOf(files)});
const pullOf = (...digits) => ({type: "pull", ids: digits.map(repeatId)});
const state = (digit, name, fields) => ({type: "receivedState", id: repeatId(digit), state: name, ...fields});
const interrupted = {reason: "interrupted"};
const again = {again: true};
const refusedPull = (reason) => ({type: "commandFailed", command: "pull", reason});
const limited = {type: "browserInfo", fileLimit: 536870912, missing: []};
const offersEnd = {type: "offersEnd"};

/** A guest with an open link on which the peer has offered files. */
async function offered(files, options) {
  const page = await FeedPage.load(options);
  await page.linkedGuest();
  await page.peer.offer(...files);
  await page.ui.take();
  return page;
}

/** A guest that has downloaded the file 1, whose transfer is over. */
async function finished() {
  const files = filesOf("1");
  const page = await offered(files);
  await page.send(pull(files));
  await page.peer.send(files);
  await page.pass(1000);
  await page.ui.take();
  return {page, files};
}

/** The session is lost: the host does not come back. */
async function loseSession(page) {
  await page.peer.lose();
  await page.server.tell({type: "peerLeft", reason: "disconnected"}, {type: "joinFailed", reason: "invalid"});
}

// The next transfersEnded, when nothing runs any more.
async function nextEnd(page) {
  await page.pass(1000);
  return page.ui.take("transfersEnded");
}

const endOfTransfers = {
  async mixedEnd() {
    const files = filesOf("12345");
    const page = await offered(files);
    const [own] = await page.add("own");
    await page.send(...files.map((file) => pull([file])));
    await page.peer.pull(own);
    await page.peer.send(files.slice(0, 4));
    await page.peer.tell({type: "ack", id: own});
    await page.pass(2000);
    equal([await page.ui.take("transfersEnded"), page.isRunning], [[], true]);
    await page.peer.fail(files[4].id, "read");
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
    equal(await nextEnd(page), [ended(2, 0, 0)]);
  },

  async failedFileThatIsPulledAgain() {
    const files = filesOf("1");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.fail(files[0].id, "read");
    await page.send(pull(files));
    await page.peer.send(files);
    equal(await nextEnd(page), [ended(1, 0, 0)]);
  },

  // An own file goes on when a native peer pulls it again.
  async ownFileThatWaitsForItsPeer() {
    const page = await offered([]);
    const [own] = await page.add("own");
    await page.peer.pull(own);
    await page.peer.lose();
    await page.pass(20_000);
    equal([await page.ui.take("transfersEnded"), page.isRunning], [[], true]);
    await page.peer.open();
    await page.peer.tell({type: "ack", id: own});
    equal(await nextEnd(page), [ended(0, 1, 0)]);
  },

  async sessionEndsWithUnfinishedFiles() {
    const files = filesOf("1234");
    const page = await offered(files);
    const [own] = await page.add("own");
    await page.send(...files.map((file) => pull([file])));
    await page.peer.pull(own);
    await page.peer.send(files.slice(0, 3));
    await loseSession(page);
    equal(await nextEnd(page), [ended(3, 0, 2)]);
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
    const files = filesOf("1");
    const page = await FeedPage.load();
    const [own] = await page.add("own");
    await page.host();
    await page.visited();
    await page.peer.open();
    await page.peer.offer(...files);
    await page.send(pull(files));
    await page.peer.send(files);
    await page.peer.pull(own);
    await page.peer.lose();
    await page.server.tell({type: "peerLeft", reason: "disconnected"});
    await page.pass(5000);
    equal(await page.ui.take("transfersEnded"), []);
    await page.visited("other-device", "00000000000000bb");
    await page.peer.open({deviceId: "other-device"});
    equal(await nextEnd(page), [ended(1, 0, 1)]);
  },

  async onlyAText() {
    const page = await offered([]);
    await page.peer.offerText("1", "Hi");
    await page.send({type: "addText", text: "a"});
    const {id} = page.peer.take("offer")[0];
    await page.peer.tell({type: "ack", id});
    await page.pass(5000);
    equal(await page.ui.take("transfersEnded"), []);
  },

  async stoppedTransfers() {
    const files = filesOf("1");
    const page = await offered(files);
    const [first, second] = await page.add("first", "second");
    await page.send(pull(files));
    await page.peer.pull(first, second);
    await page.send(stop(files), {type: "remove", ids: [second]});
    equal(page.isRunning, true);
    await page.peer.tell({type: "stop", id: first});
    equal(page.isRunning, false);
    equal(await nextEnd(page), [ended(0, 0, 0)]);
  },

  // The peer has the file already, however its second pull ends.
  async secondPullStopped() {
    const page = await offered([]);
    const [own] = await page.add("own");
    await page.peer.pull(own);
    await page.peer.tell({type: "ack", id: own});
    equal(await nextEnd(page), [ended(0, 1, 0)]);
    for (const [i, end] of [{type: "ack"}, {type: "stop"}, {type: "fail", reason: "space"}].entries()) {
      await page.peer.pull(own);
      equal(page.isRunning, true);
      await page.peer.tell({...end, id: own, ...(end.reason && {stream: i + 2})});
      equal(page.isRunning, false);
      equal((await page.ui.take("ownState")).at(-1).state, "delivered");
      equal(await nextEnd(page), [ended(0, 0, 0)]);
    }
  },

  // It leaves the list of the peer, but the peer has the content.
  async deliveredFileThatHasChanged() {
    const page = await offered([]);
    const content = new File(["0123456789"], "own");
    let isGone = false;
    page.feed.addFiles([{
      name: "own",
      size: content.size,
      lastModified: 1000,
      slice(...range) {
        if (isGone) throw new DOMException("changed", "NotReadableError");
        return content.slice(...range);
      },
    }]);
    const [{id}] = await page.ui.take("ownItem");
    await page.peer.pull(id);
    await page.peer.tell({type: "ack", id});
    equal(await nextEnd(page), [ended(0, 1, 0)]);
    isGone = true;
    await page.peer.pull(id);
    equal((await page.ui.take("ownState")).at(-1).reason, "changed");
    equal(await nextEnd(page), [ended(0, 0, 0)]);
  },

  async clearedWithinTheSecond() {
    const files = filesOf("1");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files);
    await page.send({type: "end"}, {type: "clear"});
    await page.pass(5000);
    equal(await page.ui.take("transfersEnded"), []);
  },
};

const countingOfDownloads = {
  async senderReloadsDuringADownload() {
    const files = filesOf("123");
    const page = await offered(files);
    await page.send(pull(files.slice(0, 2)));
    await page.peer.send(files.slice(0, 1), 300);
    await page.relinked({sessionId: repeatId("b")});
    await page.peer.tell(offersEnd);
    equal(page.isRunning, false);
    equal(await nextEnd(page), [ended(0, 0, 2)]);
  },

  // The offer of a file that waits for its peer is removed.
  async pulledFileThatIsNotOfferedAgain() {
    const files = filesOf("1");
    const page = await offered(files);
    await page.peer.lose();
    await page.send(pull(files));
    await page.pass(20_000);
    equal([await page.ui.take("transfersEnded"), page.isRunning], [[], true]);
    await page.peer.open();
    await page.peer.tell(offersEnd);
    equal(await nextEnd(page), [ended(0, 0, 1)]);
  },

  async linkLostDuringADownloadInABrowser() {
    const files = filesOf("1");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files, 300);
    await page.peer.lose();
    equal(page.isRunning, false);
    equal(await nextEnd(page), [ended(0, 0, 1)]);
    equal((await page.attach()).find(({type}) => type === "linkState").state, "connecting");
    // Offered again with its reason, it does not count a second time.
    await page.peer.open();
    await page.peer.offer(...files);
    await page.pass(5000);
    equal(await page.ui.take("transfersEnded"), []);
  },

  async refusedDownload() {
    const files = filesOf("1");
    const page = await offered(files);
    page.downloads.refuse("refused");
    await page.send(pull(files));
    await page.peer.send(files);
    equal(await nextEnd(page), [ended(0, 0, 1)]);
  },

  async interruptedFileThatIsPulledAgainAtOnce() {
    const files = filesOf("1");
    const page = await offered(files);
    await page.send(pull(files));
    await page.relinked({sessionId: repeatId("b")});
    const next = {...files[0], digit: "2", id: repeatId("2")};
    await page.peer.offer(next);
    await page.send(pull([next]));
    await page.peer.send([next]);
    equal(await nextEnd(page), [ended(1, 0, 0)]);
  },

  async onlyStoppedFiles() {
    const files = filesOf("1");
    const page = await offered(files);
    await page.send(pull(files), stop(files));
    equal(await nextEnd(page), [ended(0, 0, 0)]);
  },

  // The files that the user did not stop are interrupted.
  async oneFileOfAZipStopped() {
    const files = filesOf("123");
    const page = await offered(files);
    await page.send(pull(files), stop(files.slice(0, 1)));
    equal(await nextEnd(page), [ended(0, 0, 2)]);
    await page.send(pull(files), {type: "dismiss", ids: [files[0].id]});
    equal(await nextEnd(page), [ended(0, 0, 2)]);
  },

  async secondDownloads() {
    const {page, files} = await finished();
    await page.send(pull(files));
    equal(page.isRunning, true);
    await page.peer.send(files);
    equal(await nextEnd(page), [ended(1, 0, 0)]);
    await page.send(pull(files), stop(files));
    equal(await nextEnd(page), [ended(0, 0, 0)]);
    await page.send(pull(files));
    await page.peer.send(files, 300);
    page.downloads.opened.at(-1).fail("canceled");
    equal(await nextEnd(page), [ended(0, 0, 1)]);
    await page.send(pull(files), {type: "dismiss", ids: idsOf(files)});
    equal(await nextEnd(page), [ended(0, 0, 0)]);
  },
};

const downloads = {
  async linkLostDuringADownload() {
    const files = filesOf("1");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files, 300);
    await page.ui.take();
    await page.peer.lose();
    equal(await page.ui.take("receivedState"), [state("1", "available", interrupted)]);
    equal(page.downloaded, [["1.txt", "aborted"]]);
    // The reason stays with the file on the next link.
    await page.peer.open();
    await page.peer.offer(...files);
    equal(await page.ui.take("offerRemoved", "receivedState"), []);
    equal((await page.attach()).at(-1), state("1", "available", interrupted));
    await page.send(pull(files)); // pulledAgain
    await page.ui.expect(state("1", "pulled"));
  },

  async severalDownloadsNotAllowed() {
    const files = filesOf("1");
    const page = await offered(files);
    page.downloads.refuse("refused");
    await page.send(pull(files));
    await page.peer.send(files);
    equal((await page.ui.take("receivedState")).at(-1), state("1", "available", {reason: "refused"}));
  },

  // Its last frame never comes, so no clock of the download ends it: that is the
  // same as a sender that pauses, and what ends such a download ends this one.
  async fileWhoseEndIsNeverAnnounced() {
    const files = filesOf("1");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files, 1000);
    await page.pass(600_000);
    equal((await page.ui.take("receivedState")).at(-1), state("1", "receiving"));
    await page.peer.lose();
    await page.ui.take();
    equal([(await page.attach()).at(-1), page.downloaded], [state("1", "available", interrupted), [["1.txt", "aborted"]]]);
    await page.peer.open();
    await page.peer.offer(...files);
    await page.send(pull(files));
    await page.peer.send(files, 1000);
    await page.ui.take();
    await page.send({type: "end"});
    equal(await page.ui.take("receivedState"), [state("1", "failed", {reason: "sessionEnded"})]);
    equal(page.downloaded.at(-1), ["1.txt", "aborted"]);
  },

  async fileFinished() {
    const files = filesOf("1");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files);
    equal(await page.ui.take("receivedState"), [state("1", "pulled"), state("1", "receiving"), state("1", "done", again)]);
    equal(page.downloads.opened[0].bytes(), files[0].data);
    equal((await page.attach()).at(-1), state("1", "done", again));
    await page.send(pull(files));
    await page.peer.send(files);
    equal(await page.ui.take("receivedState"), [state("1", "pulled"), state("1", "receiving"), state("1", "done", again)]);
    equal(page.downloaded, [["1.txt", "ended"], ["1.txt", "ended"]]);
  },

  async offerGone() {
    for (const lose of [
      (page) => page.peer.lose(),
      (page) => page.peer.tell({type: "withdraw", id: repeatId("1")}),
    ]) {
      const {page, files} = await finished();
      await lose(page);
      equal(await page.ui.take("receivedState", "offerRemoved"), [state("1", "done")]);
      equal((await page.attach()).at(-1), state("1", "done"));
      await page.send(pull(files));
      await page.ui.expect();
      equal(page.isRunning, false);
    }
  },

  async linkLostAfterACutSecondDownload() {
    const {page, files} = await finished();
    await page.send(pull(files));
    await page.peer.send(files, 300);
    page.downloads.opened.at(-1).fail("canceled");
    equal((await page.ui.take("receivedState")).at(-1), state("1", "done", {...interrupted, ...again}));
    await page.peer.lose();
    equal(await page.ui.take("receivedState"), [state("1", "done", interrupted)]);
    equal((await page.attach()).at(-1), state("1", "done", interrupted));
  },

  async secondDownloadStopped() {
    const {page, files} = await finished();
    await page.send(pull(files));
    await page.peer.send(files, 300);
    await page.ui.take();
    await page.send(stop(files));
    await page.ui.expect(state("1", "done", {...interrupted, ...again}));
  },

  async twoOfThreeFilesArrived() {
    const files = filesOf("123", "photos/");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files.slice(0, 2));
    await page.peer.send(files.slice(2), 500);
    await page.pass(100);
    const events = await page.ui.take("receivedState", "progress");
    equal(events.some((event) => event.state === "done"), false);
    const last = files.map(({id}) => events.findLast((event) => event.type === "progress" && event.id === id).bytes);
    equal(last, [1000, 1000, 500]);
    await page.peer.send(files.slice(2));
    equal(await page.ui.take("receivedState"), [..."123"].map((digit) => state(digit, "done", again)));
    equal(page.downloaded, [["photos.zip", "ended"]]);
  },

  async secondAttempt() {
    const files = filesOf("1");
    const page = await offered(files);
    await page.send(pull(files));
    await page.peer.send(files, 300);
    await page.pass(100);
    await page.relinked();
    await page.peer.offer(...files);
    await page.send(pull(files));
    await page.ui.take();
    await page.peer.send(files, 10);
    await page.pass(100);
    equal(await page.ui.take("progress"), [{type: "progress", id: files[0].id, own: false, bytes: 10, size: 1000}]);
  },
};

const limits = {
  async downloadTooLargeForThisWindow() {
    const page = await offered([], {mode: "memory"});
    await page.peer.tell(largeOffer("1", 600));
    await page.ui.take();
    page.peer.take();
    await page.send(pullOf("1"));
    await page.ui.expect(refusedPull("fileLimit"));
    equal([page.peer.messages, page.isRunning], [[], false]);
    // The limit also holds for the engine after a clear.
    await page.send({type: "end"}, {type: "clear"});
    await page.linkedGuest();
    await page.peer.tell(largeOffer("1", 600));
    await page.ui.take();
    await page.send(pullOf("1"));
    await page.ui.expect(refusedPull("fileLimit"));
  },

  async severalFilesTooLargeTogether() {
    const page = await offered([], {mode: "memory"});
    await page.peer.tell(...[..."123"].map((digit) => largeOffer(digit, 200)));
    await page.ui.take();
    await page.send(pullOf("1", "2", "3"));
    await page.ui.expect(refusedPull("zipLimit"));
    await page.send(pullOf("1"), pullOf("2"), pullOf("3"));
    await page.ui.expect(...[..."123"].map((digit) => state(digit, "pulled")));
  },

  // Until then nobody knows whether there is a limit.
  async pullWithinTheSearch() {
    const page = await offered(filesOf("1"), {mode: null});
    await page.peer.tell(largeOffer("2", 600), offersEnd);
    await page.ui.take();
    await page.send(pullOf("1"), pullOf("2"));
    await page.ui.expect(state("1", "pulled"), state("2", "pulled"));
    equal(page.peer.take("pull"), []);
    await page.changeMode("memory");
    await page.ui.expect(limited, state("2", "available"), refusedPull("fileLimit"));
    equal(page.peer.take("pull").flatMap(({items}) => items).map(({id}) => id), [repeatId("1")]);
  },

  // The download module changes its mode right before it rejects.
  async workerSilentAtTheFirstContent() {
    const page = await offered([]);
    await page.peer.tell(largeOffer("1", 2000), largeOffer("2", 700));
    const files = filesOf("3");
    await page.peer.offer(...files);
    await page.send(pullOf("1"), pullOf("2"), pull(files));
    await page.ui.take();
    page.downloads.refuse("memory");
    page.downloads.hold("open");
    await page.peer.send([{id: repeatId("1"), data: new Uint8Array(10)}], 10);
    await page.ui.expect(state("1", "receiving"));
    page.setMode("memory");
    page.downloads.release("open");
    await page.pass(0);
    await page.ui.expect(
      state("1", "available"), refusedPull("fileLimit"), limited, state("2", "available"), refusedPull("fileLimit"),
    );
    await page.peer.send(files);
    equal((await page.ui.take("receivedState")).at(-1), state("3", "done", again));
    equal(await nextEnd(page), [ended(1, 0, 0)]);
  },

  // It leaves the file as it was, so nothing was received.
  async workerSilentForASecondDownload() {
    const {page, files} = await finished();
    page.downloads.refuse("memory");
    await page.send(pull(files));
    await page.peer.send(files);
    equal((await page.ui.take()).slice(-2), [state("1", "done", again), refusedPull("fileLimit")]);
    equal(await nextEnd(page), [ended(0, 0, 0)]);
  },
};

const finishedFiles = {
  async receiverReloaded() {
    const files = filesOf("12");
    const page = await offered(files);
    await page.send(pull(files.slice(0, 1)));
    await page.peer.send(files.slice(0, 1));
    const next = await FeedPage.load({earlier: page});
    await next.linkedGuest();
    await next.ui.take();
    await next.peer.offer(...files);
    equal(typesOf(await next.ui.take()), ["offerReceived", "receivedState", "offerReceived"]);
    equal(next.peer.take("ack").map(({id}) => id), [files[0].id]);
    await next.pass(5000);
    equal(await next.ui.take("transfersEnded"), []);
    await next.send(pull(files.slice(0, 1)));
    await next.peer.send(files.slice(0, 1));
    equal(next.downloaded, [["1.txt", "ended"]]);
  },

  async listsCleared() {
    const {page, files} = await finished();
    await page.send({type: "end"}, {type: "join", code});
    await page.server.welcome();
    await page.paired();
    await page.peer.open();
    await page.ui.take();
    // The page remembers it until the lists are cleared.
    const next = {...files[0], digit: "2", id: repeatId("2")};
    await page.peer.offer(next);
    equal((await page.ui.take("receivedState")), [state("2", "done", again)]);
    await page.send({type: "end"}, {type: "clear"});
    await page.linkedGuest();
    await page.ui.take();
    await page.peer.offer(...files);
    equal(typesOf(await page.ui.take()), ["offerReceived"]);
    equal(page.peer.take("ack"), []);
  },

  // Only the server was out of reach, so the tab keeps the entry of the session.
  async listsClearedWithAKeptEntry() {
    const {page, files} = await finished();
    const next = await FeedPage.load({earlier: page});
    // The entry of a session without a link so far.
    const {peerDeviceId, ...entry} = JSON.parse(sessionStorage.getItem("session"));
    sessionStorage.setItem("session", JSON.stringify(entry));
    await next.send({type: "join", code});
    await next.server.lose();
    equal((await next.ui.take("sessionEnded")).map(({outcome}) => outcome), ["serverUnreachable"]);
    equal(JSON.parse(sessionStorage.getItem("session")).finished.length, 1);
    await next.send({type: "clear"});
    equal(JSON.parse(sessionStorage.getItem("session")).finished, undefined);
    await next.linkedGuest();
    await next.ui.take();
    await next.peer.offer(...files);
    equal(typesOf(await next.ui.take()), ["offerReceived"]);
  },
};

export const tests = {...endOfTransfers, ...countingOfDownloads, ...downloads, ...limits, ...finishedFiles};
