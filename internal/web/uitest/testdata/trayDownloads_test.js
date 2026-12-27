// Downloads in the tray model: what ends them, what stays of them, and what can
// be downloaded again.

import {noteOf} from "../ui/trayModel.js";
import {equal} from "../harness/assert.js";
import {
  browserInfo, checkConsistency, offer, own, ownState, progress, range, received, refusedPull, reset, resetEnd, session,
  sessionEnded, start, withdrawn,
} from "./trayFeed.js";

const interrupted = (id) => received(id, "available", {reason: "interrupted"});
const done = (id) => received(id, "done", {again: true});
const cut = (id, fields) => received(id, "done", {reason: "interrupted", ...fields});
const running = (id) => [received(id, "pulled"), received(id, "receiving")];
const ids = (count) => range(count).map((index) => `r${index}`);

const startBrowser = (...first) => start(reset, browserInfo, resetEnd, session, ...first);
// Status, note and actions of a received row.
const seen = (test, key) => [test.status(key), noteOf(test.model.row("received", key)), test.actions(key)];

export const tests = {
  // "Interrupted download in a row"
  linkLostDuringADownload() {
    const test = startBrowser(offer("r1", "a", 1000), ...running("r1"), progress("r1", 600, 1000), interrupted("r1"));
    equal(seen(test, "r1"), ["offered", "interrupted", ["download", "remove"]]);
    // Nothing of it is stored, so the next download begins at 0.
    test.totals({finished: 0, held: 0, bytes: 0, offeredSize: 1000});
    test.model.act("received", "r1", "download");
    test.sent({type: "pull", ids: ["r1"]});
    test.apply(received("r1", "pulled")).totals({bytes: 0});
    equal(seen(test, "r1"), ["waiting", undefined, ["cancel"]]);
  },
  downloadThatTheBrowserRefused() {
    const test = startBrowser(offer("r1", "a"), received("r1", "pulled"), received("r1", "available", {reason: "refused"}));
    equal(seen(test, "r1"), ["offered", "refused", ["download", "remove"]]);
  },
  sessionOver() {
    const test = startBrowser(offer("r1", "a"), ...running("r1"), interrupted("r1"), sessionEnded);
    equal(seen(test, "r1"), ["offered", "interrupted", ["remove"]]);
    test.model.act("received", "r1", "download");
    test.sent();
  },
  reasonOfAnItemOfferedAgain() {
    const test = startBrowser(offer("r1", "a"), interrupted("r1"), offer("n1", "a", 100, {replaces: "r1"}), interrupted("n1"));
    equal(test.keys(), ["r1"]);
    equal(seen(test, "r1"), ["offered", "interrupted", ["download", "remove"]]);
    test.apply(reset, browserInfo, offer("n1", "a"), interrupted("n1"), session, resetEnd);
    equal(seen(test, "n1"), ["offered", "interrupted", ["download", "remove"]]);
  },

  // "Interrupted second download in a row", and "Second download cancelled" of "Statistics"
  async secondDownloadCancelled() {
    const test = startBrowser(offer("r1", "a", 1000), ...running("r1"), done("r1"));
    await test.counted();
    const {moved} = test.model.row("received", "");
    test.apply(...running("r1"), progress("r1", 0, 1000), progress("r1", 300, 1000), cut("r1", {again: true}));
    equal(seen(test, "r1"), ["finished", "interruptedAgain", ["downloadAgain", "remove"]]);
    test.totals({finished: 1, bytes: 1000});
    equal([await test.counted(), test.model.row("received", "").moved], [[["received", 1000]], moved + 300]);
    // The link is lost later: only the action goes.
    test.apply(cut("r1"));
    equal(seen(test, "r1"), ["finished", "interruptedAgain", ["remove"]]);
    equal((await test.counted()).length, 1);
  },
  async secondDownloadRefused() {
    const test = startBrowser(offer("r1", "a"), done("r1"), received("r1", "pulled"),
      received("r1", "done", {again: true, reason: "refused"}));
    equal(seen(test, "r1"), ["finished", "refused", ["downloadAgain", "remove"]]);
    equal(await test.counted(), []);
  },

  // "Interrupted downloads in a folder"
  folderInterrupted() {
    const list = ids(240);
    const test = startBrowser(...list.map((id) => offer(id, `f/g/${id}`)), ...list.flatMap(running), ...list.map(interrupted));
    for (const key of ["f/", "f/g/"]) equal(seen(test, key), ["offered", "interrupted", ["download", "remove"]]);
    test.model.act("received", "f/", "download");
    test.sent({type: "pull", ids: list});
    test.apply(...list.map((id) => received(id, "pulled")));
    equal(seen(test, "f/"), ["waiting", undefined, ["cancel"]]);
    checkConsistency(test.model);
  },
  secondDownloadOfAFolderCut() {
    const list = ids(3);
    const test = startBrowser(...list.map((id) => offer(id, `f/${id}`)), ...list.map(done));
    test.apply(...list.flatMap(running), ...list.map((id) => cut(id, {again: true})));
    equal(seen(test, "f/"), ["finished", "interruptedAgain", ["downloadAgain", "remove"]]);
  },
  oneSentenceForAFolder() {
    const test = startBrowser(...ids(4).map((id) => offer(id, `f/${id}`)), cut("r1"));
    const note = () => noteOf(test.model.row("received", "f/"));
    equal(note(), "interruptedAgain");
    test.apply(interrupted("r2"));
    equal(note(), "interrupted");
    test.apply(received("r3", "done", {reason: "refused"}));
    equal(note(), "refused");
    test.apply(received("r3", "dismissed"), withdrawn("r2"));
    // The withdrawn one can have left a cut file too.
    equal(note(), "interrupted");
    test.apply(received("r1", "dismissed"));
    test.model.act("received", "r2", "remove");
    equal(note(), undefined);
    checkConsistency(test.model);
  },

  // "Files that are no longer offered"
  withdrawnOffer() {
    equal(start(offer("r1", "a"), withdrawn("r1")).keys(), []);
  },
  withdrawnDuringADownload() {
    for (const state of ["pulled", "receiving", "interrupted"]) {
      const test = start(offer("r1", "a"), received("r1", state), withdrawn("r1"));
      equal([test.status("r1"), test.model.row("received", "r1").reason], ["failed", "noLongerOffered"]);
      equal(test.actions("r1"), ["remove"]);
      test.model.act("received", "r1", "retry");
      test.model.act("received", "r1", "remove");
      equal(test.keys(), []);
      test.clock.pass(6000);
      test.sent();
      equal(test.model.row("received", "").children.size, 0);
    }
  },
  withdrawnAfterAnInterruption() {
    const test = startBrowser(offer("r1", "a"), ...running("r1"), interrupted("r1"), withdrawn("r1"));
    equal(seen(test, "r1"), ["failed", "interrupted", ["remove"]]);
    equal(test.model.row("received", "r1").reason, "noLongerOffered");
    const undo = test.model.act("received", "r1", "remove");
    undo();
    equal(seen(test, "r1"), ["failed", "interrupted", ["remove"]]);
    test.model.act("received", "r1", "remove");
    test.clock.pass(6000);
    test.sent();
    equal(test.model.row("received", "").children.size, 0);
  },
  withdrawnWhileItsRemovalWaits() {
    const test = startBrowser(offer("r1", "a"), interrupted("r1"));
    test.model.act("received", "r1", "remove");
    test.apply(withdrawn("r1"));
    test.model.flush();
    test.sent();
    equal(test.model.row("received", "").children.size, 0);
  },
  fileChangedOnTheSendingDevice() {
    const test = start(offer("r1", "a"), received("r1", "pulled"), received("r1", "failed", {reason: "changed"}), withdrawn("r1"));
    equal([test.model.row("received", "r1").reason, test.actions("r1")], ["changed", ["remove"]]);
    test.apply(reset, session, resetEnd);
    equal(test.keys(), []);
  },

  // "Files of a running zip"
  halfOfAFolder() {
    const list = ids(240);
    const test = startBrowser(...list.map((id) => offer(id, `f/${id}`, 10)), ...list.map((id) => received(id, "pulled")));
    test.totals({arrived: 0}, "f/");
    test.apply(...list.slice(0, 98).flatMap((id) => [received(id, "receiving"), progress(id, 10, 10)]));
    test.apply(received("r98", "receiving"), progress("r98", 9, 10));
    test.totals({arrived: 98, finished: 0, running: 99, waiting: 141}, "f/").totals({finished: 0, files: 240});
    test.apply(...list.slice(98).flatMap((id) => [received(id, "receiving"), progress(id, 10, 10)]), ...list.map(done));
    test.totals({arrived: 240, finished: 240}, "f/");
    // A second download of a file begins at 0.
    test.apply(...running("r0")).totals({arrived: 239, finished: 239}, "f/");
    checkConsistency(test.model);
  },
  // The sender of a zip waits for one answer to all of its files.
  halfOfASentFolder() {
    const test = start(...range(3).flatMap((index) => [own(`o${index}`, `f/${index}`), ownState(`o${index}`, "queued")]),
      ownState("o0", "sending"), progress("o0", 100, 100, true), ownState("o0", "sent"), ownState("o1", "sending"));
    test.totals({arrived: 1, finished: 0, files: 3}, "f/", "own");
  },

  // "Downloading"
  folder() {
    const list = ids(240);
    const test = start(...list.map((id) => offer(id, `f/${id}`)), ...list.slice(200).map((id) => received(id, "done")));
    equal(test.actions("f/"), ["download", "remove"]);
    test.model.act("received", "f/", "download");
    test.sent({type: "pull", ids: list.slice(0, 200)});
  },
  folderWithAnUnreadableFile() {
    const [first, ...others] = ids(200);
    const test = startBrowser(offer(first, `f/${first}`), ...others.map((id) => offer(id, `f/${id}`)),
      received(first, "failed", {reason: "read"}), ...others.map(interrupted));
    equal(seen(test, "f/"), ["failed", "interrupted", ["download", "remove"]]);
    test.model.act("received", "f/", "download");
    test.sent({type: "pull", ids: others});
    test.apply(...others.map(done));
    equal(test.actions("f/"), ["retry", "remove"]);
    test.model.act("received", "f/", "retry");
    test.sent({type: "pull", ids: [first]});
  },

  // "Downloading everything"
  downloadAll() {
    const list = ids(8);
    const test = start(...list.map((id) => offer(id, `${id}`)), received("r7", "pulled"), received("r7", "failed", {reason: "read"}));
    test.model.act("received", "", "download");
    test.sent({type: "pull", ids: list.slice(0, 7)});
    test.apply(...list.slice(0, 7).map(done));
    equal(test.actions(""), ["remove"]);
  },

  // "Downloading a file again"
  async deletedByMistake() {
    const test = startBrowser(offer("r1", "a", 7), ...running("r1"), done("r1"));
    await test.counted();
    equal(test.actions("r1"), ["downloadAgain", "remove"]);
    test.model.act("received", "r1", "downloadAgain");
    test.sent({type: "pull", ids: ["r1"]});
    test.apply(received("r1", "pulled"));
    equal(seen(test, "r1"), ["waiting", undefined, ["cancel"]]);
    test.apply(received("r1", "receiving"), done("r1"));
    equal(seen(test, "r1"), ["finished", undefined, ["downloadAgain", "remove"]]);
    // "Statistics": each complete download of a received file counts.
    equal(await test.counted(), [["received", 7], ["received", 7]]);
  },
  async otherDeviceGone() {
    const test = startBrowser(offer("r1", "a"), ...running("r1"), done("r1"), received("r1", "done"));
    equal(seen(test, "r1"), ["finished", undefined, ["remove"]]);
    test.model.act("received", "r1", "downloadAgain");
    test.sent();
    equal((await test.counted()).length, 1);
  },
  folderAgain() {
    const test = startBrowser(...ids(4).map((id) => offer(id, `f/${id}`)), done("r0"), done("r1"), received("r2", "done"));
    equal(test.actions("f/"), ["download", "remove"]);
    test.apply(received("r3", "failed", {reason: "read"}));
    equal(test.actions("f/"), ["retry", "remove"]);
    // A failure that cannot be repeated is one too.
    test.apply(withdrawn("r3"));
    equal(test.actions("f/"), ["remove"]);
    test.model.act("received", "r3", "remove");
    equal([test.actions("f/"), test.actions("")], [["downloadAgain", "remove"], ["remove"]]);
    test.model.act("received", "f/", "downloadAgain");
    test.sent({type: "pull", ids: ["r0", "r1"]});
    checkConsistency(test.model);
  },

  // "Cancelling"
  cancelADownload() {
    const test = startBrowser(offer("r1", "a"), offer("r2", "b"), ...running("r1"), received("r2", "pulled"), progress("r1", 100));
    test.model.act("received", "r1", "cancel");
    test.sent({type: "stop", ids: ["r1"]});
    test.apply(received("r1", "available"), received("r2", "receiving"));
    equal(seen(test, "r1"), ["offered", undefined, ["download", "remove"]]);
    test.totals({held: 0, bytes: 0}, "r1");
    equal(test.status("r2"), "running");
  },
  cancelOneFileOfAZip() {
    const test = startBrowser(...ids(3).flatMap((id) => [offer(id, `f/${id}`), received(id, "pulled")]));
    test.model.act("received", "r1", "cancel");
    test.sent({type: "stop", ids: ["r1"]});
    test.apply(received("r1", "available"), interrupted("r0"), interrupted("r2"));
    equal(ids(3).map((id) => seen(test, id).slice(0, 2)),
      [["offered", "interrupted"], ["offered", undefined], ["offered", "interrupted"]]);
    equal(seen(test, "f/"), ["offered", "interrupted", ["download", "remove"]]);
  },
  cancelAFolder() {
    const list = ids(5000);
    const test = start(...list.map((id) => offer(id, `f/${id}`)), ...list.map((id) => received(id, "pulled")));
    equal(test.actions("f/"), ["cancel"]);
    test.model.act("received", "f/", "cancel");
    test.sent({type: "stop", ids: list});
    test.apply(own("o1", "g/a"), own("o2", "g/b"), ownState("o1", "sending"));
    test.model.act("own", "g/", "cancel");
    test.sent({type: "remove", ids: ["o1"]});
    test.apply({type: "ownItemRemoved", id: "o1", addedId: "added-o1"});
    equal([test.keys("own", "g/"), test.actions("g/", "own")], [["o2"], ["remove"]]);
  },

  // "Statistics"
  async statistics() {
    const test = start(offer("r1", "a", 7), received("r1", "pulled"), received("r1", "receiving"), received("r1", "done"));
    equal(await test.counted(), [["received", 7]]);
    // Held already, so nothing was transferred.
    test.apply(offer("r2", "b", 7), received("r2", "done"), own("o1", "c", 9), ownState("o1", "delivered"));
    test.apply(own("o2", "d", 9), ownState("o2", "sent"), ownState("o2", "offered"));
    equal((await test.counted()).length, 1);
    test.apply(ownState("o2", "delivered"), ownState("o2", "delivered"));
    equal(test.finished, [["received", 7], ["own", 9]]);
  },
  // The worker does not answer: the page learns it before the content comes, or
  // only when it opens the download, and the files are as they were.
  async statisticsOfARefusedSecondDownload() {
    for (const before of [[received("r1", "pulled")], running("r1")]) {
      const test = startBrowser(offer("r1", "a", 7), ...running("r1"), done("r1"));
      equal(await test.counted(), [["received", 7]]);
      const {moved} = test.model.row("received", "");
      test.apply(...before, done("r1"), refusedPull("fileLimit"));
      equal(seen(test, "r1"), ["finished", undefined, ["downloadAgain", "remove"]]);
      equal((await test.counted()).length, 1);
      // The speed of the tray would jump.
      equal(test.model.row("received", "").moved, moved);
      test.apply(...running("r1"), progress("r1", 3, 7), done("r1"));
      equal((await test.counted()).length, 2);
    }
  },
  // The empty file of the zip has all its content before the zip is refused.
  async statisticsOfARefusedZip() {
    const list = ids(3);
    const test = startBrowser(offer("r0", "f/r0", 0), offer("r1", "f/r1"), offer("r2", "f/r2"), offer("x", "x", 7),
      ...list.flatMap(running), ...list.map(done));
    equal(await test.counted(), [["received", 200, 3]]);
    test.apply(...running("x"), done("x"));
    await test.counted();
    test.apply(...running("r0"), ...running("r1"), received("r2", "pulled"), ...list.map(done), refusedPull("zipLimit"));
    equal((await test.counted()).slice(1), [["received", 7]]);
  },
  async statisticsOfAnEmptyFile() {
    const test = startBrowser(offer("r1", "a", 0), ...running("r1"), done("r1"));
    equal(await test.counted(), [["received", 0]]);
    test.apply(done("r1"), received("r1", "done"));
    equal((await test.counted()).length, 1);
  },
  // Its first download was cut, or waited for the link, when another item with the
  // same content was finished.
  async statisticsOfARememberedFile() {
    for (const last of [received("r1", "pulled"), interrupted("r1")]) {
      const test = startBrowser(offer("r1", "a", 7), ...running("r1"), last, offer("n1", "a", 7, {replaces: "r1"}), done("n1"));
      equal([await test.counted(), test.status("r1")], [[], "finished"]);
      test.apply(...running("n1"), done("n1"));
      equal(await test.counted(), [["received", 7]]);
    }
  },
  // Its last step runs while the peer offers it again.
  async statisticsOfAFileOfferedInItsLastStep() {
    const test = startBrowser(offer("r1", "a", 7), ...running("r1"), offer("n1", "a", 7, {replaces: "r1"}),
      received("n1", "receiving"), done("n1"));
    equal(await test.counted(), [["received", 7]]);
  },
  // A second pull of a delivered file does not count, however it ends.
  statisticsOfASecondPull() {
    const test = start();
    const pull = ["queued", "sending", "sent", "delivered"].map((state) => ownState("o1", state));
    test.apply(own("o1", "a", 9), ...pull, ...pull);
    equal([test.finished, test.model.row("own", "").moved], [[["own", 9]], 9]);
    test.totals({finished: 1, bytes: 9}, "", "own");
    // Another peer gets it too.
    test.apply(ownState("o1", "offered"), ...pull);
    equal(test.finished, [["own", 9], ["own", 9]]);
  },
  async reloadDuringASession() {
    const list = ids(3);
    const first = start(...list.flatMap((id) => [offer(id, id), received(id, "receiving"), received(id, "done")]));
    equal(await first.counted(), [["received", 300, 3]]);
    const second = start(reset, ...list.flatMap((id) => [offer(id, id), received(id, "done")]), resetEnd, session,
      ...list.flatMap((id) => [offer(`new-${id}`, id, 100, {replaces: id}), received(`new-${id}`, "done")]));
    equal([await second.counted(), second.keys()], [[], list]);
  },
};
