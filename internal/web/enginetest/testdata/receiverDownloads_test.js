// The receiver and the downloads of the browser on one link: what is one download,
// how it ends early, and what the peer and the user learn of it.

import {equal} from "../harness/assert.js";
import {namesIn} from "./downloadDouble.js";
import {settle} from "./memLink.js";
import {
  ack, bytes, credit, decline, doneAgain, equalBytes, fail, fileOffer, keyOf, MiB, offerRemoved, offersEnd, pull,
  refusedPull, repeatId, state, stop, Subject, textOffer, withdraw,
} from "./scriptPeer.js";

// Each read of a Blob takes milliseconds on a loaded computer.
export const timeout = 60_000;

// An engine with an open link. The peer has taken offersEnd.
async function receiving(config) {
  const subject = new Subject(config);
  const peer = await subject.handshake();
  await peer.expect(offersEnd);
  return {subject, peer, engine: subject.engine, downloads: subject.downloads};
}

const id1 = repeatId(1);
const id2 = repeatId(2);
const id3 = repeatId(3);
const ids = [id1, id2, id3];

const small = bytes(9);
const offersOf = (count, data = small) => (
  Promise.all(Array.from({length: count}, (_, i) => fileOffer(i + 1, `photos/${i + 1}`, data)))
);
const interrupted = (id) => state(id, "available", "interrupted");
const lastStates = (events) => {
  const last = new Map(events.filter((event) => event.state).map((event) => [event.id, event]));
  return [...last.values()];
};

// An engine that has finished one file of the open link.
async function finished(config) {
  const all = await receiving(config);
  const offer = await fileOffer(1, "a", small);
  await all.subject.offerAndPull(all.peer, offer);
  all.peer.sendAll(1, small);
  await all.peer.take();
  await all.subject.expect(state(id1, "receiving"), doneAgain(id1));
  return {...all, offer};
}

const contentTests = {
  // Content the browser has not taken

  async slowDisk() {
    const {subject, peer, downloads} = await receiving();
    const data = bytes(9 * MiB);
    await subject.offerAndPull(peer, await fileOffer(1, "a", data));
    downloads.hold("write");
    peer.send(1, data.subarray(0, 8 * MiB));
    await subject.clock.pass(10_000);
    await peer.expect();
    // The rest waits in the page.
    equal(downloads.opened[0].bytes().length <= MiB, true);
    downloads.release("write");
    equal((await peer.take()).at(-1), credit(8 * MiB));
    peer.sendAll(1, data.subarray(8 * MiB));
    equal((await peer.take()).at(-1), ack(id1));
    equalBytes(downloads.opened[0].bytes(), data);
  },

  async downloadCancelledWithWaitingContent() {
    const {subject, peer, downloads} = await receiving();
    await subject.offerAndPullEach(peer, await fileOffer(1, "a", bytes(6 * MiB)), await fileOffer(2, "b", small));
    downloads.hold("write");
    peer.send(1, bytes(5 * MiB));
    await peer.expect();
    downloads.opened[0].fail("canceled");
    downloads.release("write");
    const messages = await peer.take();
    equal([messages[0], messages.at(-1)], [stop(id1), credit(5 * MiB)]);
    peer.sendAll(2, small);
    equal((await peer.take()).at(-1), ack(id2));
  },

  // Tiny frames of a file whose turn has not come are joined. The credit still
  // counts each of them.
  async tinyFramesThatWait() {
    const data = bytes(20_000);
    for (const isStopped of [false, true]) {
      const {subject, engine, peer, downloads} = await receiving();
      await subject.offerAndPullEach(peer, await fileOffer(1, "a", small), await fileOffer(2, "b", data));
      peer.send(1, small.subarray(1));
      peer.send(2, data.subarray(0, 12_345), 1);
      await peer.expect(credit(8));
      if (isStopped) {
        engine.stop([id2]);
        await peer.expect(stop(id2), credit(8 + 12_345));
        continue;
      }
      peer.sendAll(1, small.subarray(0, 1));
      // The first file counts its last byte alone.
      await peer.expect(ack(id1), credit(9 + 12_345));
      peer.send(2, data.subarray(12_345));
      peer.end(2);
      equal((await peer.take()).at(-1), ack(id2));
      equalBytes(downloads.opened[1].bytes(), data);
      equal(downloads.opened[1].writes <= 4, true);
    }
  },

  // The order of the channels: content of the third file is there before the
  // message that ends the second one.

  async earlyContentInAZip() {
    const ends = [
      [fail(id2, "read", 2), state(id2, "failed", "read")],
      [withdraw(id2), offerRemoved(id2)],
    ];
    for (const [message, event] of ends) {
      const {subject, peer} = await receiving();
      await subject.offerAndPull(peer, ...(await offersOf(3)));
      peer.sendAll(1, small);
      peer.send(2, small.subarray(0, 4));
      await peer.expect(credit(9), credit(9 + 4));
      peer.sendAll(3, small);
      await peer.expect();
      equal(lastStates(await subject.take()), ids.map((id) => state(id, "receiving")));
      peer.tell(message);
      await peer.expect(stop(id1), stop(id3), credit(9 + 4 + 9));
      await subject.expect(interrupted(id1), event, interrupted(id3));
      equal(subject.downloaded(), [["photos.zip", "aborted"]]);
    }
  },

  async earlyContentOfAnotherDownload() {
    const ends = [
      [fail(id2, "read", 2), state(id2, "failed", "read")],
      [withdraw(id2), offerRemoved(id2)],
    ];
    for (const [message, event] of ends) {
      const {subject, peer, downloads} = await receiving();
      await subject.offerAndPullEach(peer, ...(await offersOf(3)));
      peer.sendAll(1, small);
      peer.send(2, small.subarray(0, 4));
      await peer.expect(credit(9), ack(id1), credit(9 + 4));
      peer.sendAll(3, small);
      await peer.expect();
      await subject.take();
      peer.tell(message);
      await peer.expect(credit(9 + 4 + 9), ack(id3));
      await subject.expect(event, doneAgain(id3));
      equal(subject.downloaded(), [["1", "ended"], ["2", "aborted"], ["3", "ended"]]);
      equalBytes(downloads.opened[2].bytes(), small);
    }
  },
};

const zipTests = {
  // Confirmation to the sender, One pull, one download

  async zipNotCompleteYet() {
    const {subject, peer} = await receiving();
    await subject.offerAndPull(peer, ...(await offersOf(3)));
    peer.sendAll(1, small);
    peer.sendAll(2, small);
    await peer.expectAnswers();
    await subject.expect(state(id1, "receiving"), state(id2, "receiving"));
    equal(subject.downloaded(), [["photos.zip", "open"]]);
    // All their bytes are shown.
    await subject.clock.pass(100);
    equal((await subject.take()).map(({type, bytes: count}) => [type, count]), [["progress", 9], ["progress", 9]]);
  },

  async zipComplete() {
    const {subject, peer, downloads} = await receiving();
    const offers = await offersOf(3);
    await subject.offerAndPull(peer, ...offers);
    downloads.hold("end");
    for (const stream of [1, 2, 3]) peer.sendAll(stream, small);
    await peer.expectAnswers();
    await subject.take();
    equal(subject.remembered, []);
    downloads.release("end");
    await peer.expect(...ids.map(ack));
    await subject.expect(...ids.map((id) => doneAgain(id)));
    equal(namesIn(downloads.opened[0].bytes()), ["photos/1", "photos/2", "photos/3"]);
    // One write of the entry of the tab.
    equal(subject.remembered, [await Promise.all(offers.map((offer) => keyOf(offer)))]);
  },

  async fileThatIsBeingDownloaded() {
    const {subject, engine, peer} = await receiving();
    const offers = await offersOf(3);
    await subject.offerAndPull(peer, ...offers.slice(0, 2));
    peer.tell(offers[2]);
    await settle();
    engine.pull(ids);
    await peer.expect(pull([id3, 3]));
  },

  // Zip that fails

  async unreadableFileInAFolder() {
    const {subject, peer, downloads} = await receiving();
    await subject.offerAndPull(peer, ...(await offersOf(3)));
    peer.sendAll(1, small);
    await peer.take();
    await subject.take();
    peer.tell(fail(id2, "read", 2));
    await peer.expect(stop(id1), stop(id3));
    await subject.expect(interrupted(id1), state(id2, "failed", "read"), interrupted(id3));
    equal(downloads.opened[0].state, "aborted");
  },

  async wholeFolderStopped() {
    const {subject, engine, peer} = await receiving();
    await subject.offerAndPull(peer, ...(await offersOf(3)));
    peer.sendAll(1, small);
    await peer.take();
    await subject.take();
    engine.stop(ids);
    await peer.expect(...ids.map(stop));
    await subject.expect(...ids.map((id) => state(id, "available")));
  },

  async oneFileOfAZipDismissed() {
    const {subject, engine, peer} = await receiving();
    await subject.offerAndPull(peer, ...(await offersOf(3)));
    engine.dismiss([id2]);
    await peer.expect(stop(id1), decline(id2), stop(id3));
    await subject.expect(interrupted(id1), state(id2, "dismissed"), interrupted(id3));
  },

  async fileOfAZipWithAnotherLength() {
    const {subject, peer} = await receiving();
    await subject.offerAndPull(peer, ...(await offersOf(2)));
    peer.sendAll(1, small.subarray(1));
    await peer.expectAnswers(fail(id1, "size", 1), stop(id2));
    equal(lastStates(await subject.take()), [state(id1, "failed", "size"), interrupted(id2)]);
  },
};

const earlyEndTests = {
  // Interrupted download

  async cancelledInTheBrowser() {
    const {subject, engine, peer, downloads} = await receiving();
    await subject.offerAndPullEach(peer, ...(await offersOf(2)));
    peer.send(1, small.subarray(0, 5));
    await peer.take();
    await subject.take();
    downloads.opened[0].fail("canceled");
    peer.send(1, small.subarray(5, 6));
    await peer.expect(stop(id1), credit(6));
    await subject.expect(interrupted(id1));
    peer.sendAll(2, small);
    await peer.expect(credit(6 + 9), ack(id2));
    await subject.take();
    // Pull after an interruption
    engine.pull([id1]);
    await peer.expect(pull([id1, 3]));
    await subject.expect(state(id1, "pulled"));
    peer.sendAll(3, small);
    equal((await subject.take()).at(-1), doneAgain(id1));
    equalBytes(downloads.opened[2].bytes(), small);
  },

  async cancelledWhileTheSenderIsSilent() {
    const {subject, engine, peer, downloads} = await receiving();
    await subject.offerAndPullEach(peer, ...(await offersOf(2)));
    peer.send(1, small.subarray(0, 5));
    await peer.take();
    await subject.take();
    downloads.opened[0].fail("canceled");
    await peer.expect(stop(id1));
    await subject.expect(interrupted(id1));
    engine.pull([id1]);
    await peer.expect(pull([id1, 3]));
  },

  // The browser and the worker can end it at every step.
  async diskFull() {
    for (const reason of ["canceled", "worker", "size"]) {
      for (const step of ["write", "end"]) {
        const {subject, peer, downloads} = await receiving();
        await subject.offerAndPull(peer, await fileOffer(1, "a", small));
        downloads.hold(step);
        peer.sendAll(1, small);
        await settle();
        downloads.opened[0].fail(reason);
        await peer.expectAnswers(stop(id1));
        await subject.expect(state(id1, "receiving"), interrupted(id1));
        equal(subject.remembered, []);
      }
    }
  },

  // Beginning of a download

  async severalDownloadsNotAllowed() {
    const {subject, peer, downloads} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", small));
    downloads.hold("write");
    peer.sendAll(1, small);
    await settle();
    downloads.opened[0].fail("refused");
    await peer.expectAnswers(stop(id1));
    await subject.expect(state(id1, "receiving"), state(id1, "available", "refused"));
  },

  // Ending a download on request

  async smallFileBehindADialog() {
    for (const step of ["open", "write", "end"]) {
      const {subject, engine, peer, downloads} = await receiving();
      await subject.offerAndPullEach(peer, ...(await offersOf(2)));
      downloads.hold(step);
      peer.sendAll(1, small);
      await peer.take();
      await subject.take();
      engine.stop([id1]);
      await subject.expect(state(id1, "available"));
      equal((await peer.take())[0], stop(id1));
      downloads.release(step);
      peer.sendAll(2, small);
      equal((await peer.take()).at(-1), ack(id2));
      equal([subject.downloaded()[0], subject.downloaded().at(-1)], [["1", "aborted"], ["2", "ended"]]);
    }
  },

  async dismissedBehindADialog() {
    const {subject, engine, peer, downloads} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", small));
    downloads.hold("end");
    peer.sendAll(1, small);
    await peer.take();
    await subject.take();
    engine.dismiss([id1]);
    await peer.expect(decline(id1));
    await subject.expect(state(id1, "dismissed"));
    equal(subject.downloaded(), [["a", "aborted"]]);
  },

  // Only whole downloads end as complete

  async sessionEndsDuringADownload() {
    for (const isWhole of [false, true]) {
      const {subject, engine, peer, downloads} = await receiving();
      await subject.offerAndPull(peer, await fileOffer(1, "a", small));
      downloads.hold("end");
      peer.send(1, small);
      if (isWhole) peer.end(1);
      await peer.take();
      await subject.take();
      engine.end(true);
      await subject.expect(state(id1, "failed", "sessionEnded"));
      await peer.expect({type: "bye"});
      downloads.release("end");
      await subject.expect();
      equal(subject.downloaded(), [["a", "aborted"]]);
    }
  },
};

const limitTests = {
  // Limit without a service worker

  async fileTooLargeForMemory() {
    const {subject, engine, peer} = await receiving({limit: 10});
    peer.tell(await fileOffer(1, "a", bytes(11)), await fileOffer(2, "b", bytes(10)));
    await subject.take();
    engine.pull([id1]);
    await subject.expect(refusedPull("fileLimit"));
    await peer.expect();
    engine.pull([id2]);
    await peer.expect(pull([id2, 1]));
  },

  async filesTooLargeTogether() {
    const {subject, engine, peer} = await receiving({limit: 300});
    peer.tell(...(await offersOf(3, bytes(100))));
    await subject.take();
    engine.pull(ids);
    await subject.expect(refusedPull("zipLimit"));
    await peer.expect();
    for (const id of ids) engine.pull([id]);
    for (const stream of [1, 2, 3]) peer.sendAll(stream, bytes(100));
    await settle();
    equal(subject.downloaded(), [["1", "ended"], ["2", "ended"], ["3", "ended"]]);
  },

  async automaticDownloadOfTooMuch() {
    const {subject, engine, peer} = await receiving({limit: 300, autoDownload: true});
    peer.tell(...(await offersOf(3, bytes(100))), offersEnd);
    await subject.clock.pass(1000);
    equal((await subject.take()).map(({type}) => type), [...ids.map(() => "offerReceived"), "offersEnd"]);
    await peer.expect();
    engine.pull([id1]);
    await peer.expect(pull([id1, 1]));
  },

  async limitThatIsNotKnownYet() {
    for (const [limit, reason] of [[Infinity], [10, "zipLimit"]]) {
      const {subject, engine, peer} = await receiving({limit: null});
      peer.tell(...(await offersOf(3)), offersEnd);
      await subject.take();
      engine.pull(ids);
      engine.stop([id3]);
      await peer.expect();
      await subject.expect(...ids.map((id) => state(id, "pulled")), state(id3, "available"));
      engine.setLimit(limit);
      if (reason) {
        await peer.expect();
        await subject.expect(state(id1, "available"), state(id2, "available"), refusedPull(reason));
      } else {
        await peer.expect(pull([id1, 1], [id2, 2]));
        await subject.expect();
      }
    }
  },

  async automaticDownloadBeforeTheLimitIsKnown() {
    const {subject, engine, peer} = await receiving({limit: null, autoDownload: true});
    peer.tell(...(await offersOf(2)), offersEnd);
    await subject.clock.pass(5000);
    await peer.expect();
    engine.setLimit(Infinity);
    await peer.expect(pull([id1, 1], [id2, 2]));
  },

  // Service worker that does not answer

  async workerSilentAtTheFirstContent() {
    const {subject, engine, peer, downloads} = await receiving();
    const offers = await Promise.all([1000, 9, 2000].map((size, i) => fileOffer(i + 1, `${i}`, bytes(size))));
    await subject.offerAndPullEach(peer, ...offers);
    downloads.refuse("memory");
    peer.send(1, bytes(500));
    await peer.expect(stop(id1), credit(500));
    await subject.expect(state(id1, "receiving"), state(id1, "available"), refusedPull("fileLimit"));
    // The feed learns it from download.js. A pull that waits is judged at once.
    engine.setLimit(500);
    await peer.expect(stop(id3));
    await subject.expect(state(id3, "available"), refusedPull("fileLimit"));
    peer.sendAll(2, bytes(9));
    await peer.expect(credit(509), ack(id2));
  },

  async workerSilentForAZip() {
    for (const autoDownload of [false, true]) {
      const {subject, engine, peer, downloads} = await receiving({autoDownload});
      peer.tell(...(await offersOf(2)), offersEnd);
      await settle();
      if (!autoDownload) engine.pull([id1, id2]);
      await subject.clock.pass(1000);
      await peer.expect(pull([id1, 1], [id2, 2]));
      await subject.take();
      downloads.refuse("memory");
      peer.send(1, small);
      await peer.expect(stop(id1), stop(id2), credit(9));
      const refusals = autoDownload ? [] : [refusedPull("zipLimit")];
      await subject.expect(
        state(id1, "receiving"), state(id1, "available"), state(id2, "available"), ...refusals,
      );
      // Its files stay for the user.
      engine.setAutoDownload(true);
      await subject.clock.pass(1000);
      await peer.expect();
    }
  },

  async workerSilentForASecondDownload() {
    const {subject, engine, peer, downloads} = await finished();
    engine.pull([id1]);
    downloads.refuse("memory");
    peer.send(2, small);
    await subject.expect(state(id1, "pulled"), state(id1, "receiving"), doneAgain(id1), refusedPull("fileLimit"));
  },
};

const automaticTests = {
  // Automatic download as one pull

  async automaticDownloadOfManySmallFiles() {
    const {subject, peer} = await receiving({autoDownload: true});
    const {head} = await fileOffer(1, "a", small);
    const many = Array.from({length: 100}, (_, i) => i.toString(16).padStart(32, "0"));
    peer.tell(offersEnd);
    for (const id of many) {
      peer.tell({type: "offer", kind: "file", id, name: `photos/${id}`, size: 9, mtime: 0, head});
      await subject.clock.pass(20);
    }
    await subject.clock.pass(979);
    await peer.expect();
    await subject.clock.pass(1);
    await peer.expect(pull(...many.map((id, i) => [id, i + 1])));
    for (let stream = 1; stream <= 100; stream++) peer.sendAll(stream, small);
    await peer.expectAnswers(...many.map(ack));
    equal(subject.downloaded(), [["photos.zip", "ended"]]);
  },

  async filesOfferedDuringTheDownload() {
    const {subject, peer} = await receiving({autoDownload: true});
    const offers = await offersOf(3);
    peer.tell(offers[0], offersEnd);
    await subject.clock.pass(1000);
    await peer.expect(pull([id1, 1]));
    peer.send(1, small.subarray(1));
    peer.tell(...offers.slice(1));
    await subject.clock.pass(1000);
    await peer.expectAnswers(pull([id2, 2], [id3, 3]));
    peer.sendAll(1, small.subarray(0, 1));
    peer.sendAll(2, small);
    peer.sendAll(3, small);
    await settle();
    equal(subject.downloaded(), [["1", "ended"], ["photos.zip", "ended"]]);
  },

  async automaticDownloadWaitsForOffersEnd() {
    const {subject, peer} = await receiving({autoDownload: true});
    peer.tell(await fileOffer(1, "a", small), textOffer(2, "text"));
    await subject.clock.pass(5000);
    await peer.expect(ack(id2));
    peer.tell(offersEnd);
    await peer.expect(pull([id1, 1]));
  },

  async automaticDownloadSwitchedOn() {
    const {subject, engine, peer} = await receiving();
    const offers = await offersOf(3);
    peer.tell(...offers.slice(0, 2), offersEnd);
    await subject.clock.pass(1000);
    await peer.expect();
    engine.setAutoDownload(true);
    await peer.expect(pull([id1, 1], [id2, 2]));
    peer.tell(offers[2]);
    await settle();
    engine.setAutoDownload(false);
    await subject.clock.pass(1000);
    await peer.expect();
  },

  // A pull or a dismissal of the user takes a file out of the group.
  async userIsFasterThanTheGroup() {
    const {subject, engine, peer} = await receiving({autoDownload: true});
    peer.tell(...(await offersOf(3)), offersEnd);
    await subject.take();
    engine.pull([id1]);
    engine.stop([id1]);
    engine.dismiss([id2]);
    await subject.clock.pass(1000);
    await peer.expect(pull([id1, 1]), stop(id1), decline(id2), pull([id3, 2]));
  },

  // No download again by itself

  async nothingIsPulledAgainByItself() {
    const ends = {
      cancel: ({downloads, peer}) => {
        downloads.opened[0].fail("canceled");
        peer.send(1, small.subarray(0, 1));
      },
      refusal: ({downloads, peer}) => {
        downloads.opened[0].fail("refused");
        peer.send(1, small.subarray(0, 1));
      },
      failure: ({peer}) => peer.tell(fail(id1, "read", 1)),
      stop: ({engine}) => engine.stop([id1]),
    };
    for (const end of Object.values(ends)) {
      const all = await receiving({autoDownload: true});
      const {subject, engine, peer} = all;
      const offer = await fileOffer(1, "a", small);
      peer.tell(offer, offersEnd);
      await subject.clock.pass(1000);
      peer.send(1, small.subarray(0, 1));
      await peer.take();
      end(all);
      await peer.take();
      engine.setAutoDownload(true);
      peer.tell({...offer, id: id2});
      await subject.clock.pass(1000);
      await peer.expect();
      // The user ends it.
      engine.pull([id2]);
      await peer.expect(pull([id2, 2]));
    }
  },
};

const secondTests = {
  // Downloading a finished file again

  async downloadDeletedByMistake() {
    const {subject, engine, peer, downloads} = await finished();
    engine.pull([id1]);
    await peer.expect(pull([id1, 2]));
    peer.sendAll(2, small);
    await peer.expectAnswers(ack(id1));
    await subject.expect(state(id1, "pulled"), state(id1, "receiving"), doneAgain(id1));
    equal(subject.downloaded(), [["a", "ended"], ["a", "ended"]]);
    equalBytes(downloads.opened[1].bytes(), small);
  },

  async withdrawnByTheSender() {
    const {subject, engine, peer} = await finished();
    peer.tell(withdraw(id1));
    await subject.expect(state(id1, "done"));
    engine.pull([id1]);
    await subject.expect();
    await peer.expect();
  },

  // Second download that ends early

  async secondDownloadEndsEarly() {
    const ends = [
      [({engine}) => engine.stop([id1]), [stop(id1)], doneAgain(id1, "interrupted")],
      [({engine}) => engine.dismiss([id1]), [stop(id1)], state(id1, "dismissed")],
      [({peer}) => peer.tell(fail(id1, "read", 2)), [], doneAgain(id1, "interrupted")],
      [({peer}) => peer.end(2), [fail(id1, "size", 2)], doneAgain(id1, "interrupted")],
      [({downloads}) => downloads.opened[1].fail("canceled"), [stop(id1)], doneAgain(id1, "interrupted")],
      [({downloads}) => downloads.opened[1].fail("refused"), [stop(id1)], doneAgain(id1, "refused")],
      // The peer of the last step gets no answer any more.
      [({engine}) => engine.end(), [], state(id1, "done", "interrupted")],
    ];
    for (const [end, answers, event] of ends) {
      const all = await finished();
      const {subject, engine, peer, downloads} = all;
      engine.pull([id1]);
      downloads.hold("write");
      peer.send(2, small.subarray(0, 4));
      await peer.take();
      await subject.take();
      end(all);
      await peer.expectAnswers(...answers);
      await subject.expect(event);
      equal(downloads.opened[1].state === "ended", false);
    }
  },

  async withdrawnDuringTheSecondDownload() {
    const {subject, engine, peer, downloads} = await finished();
    engine.pull([id1]);
    peer.send(2, small.subarray(0, 4));
    await peer.take();
    await subject.take();
    peer.tell(withdraw(id1));
    await subject.expect(state(id1, "done", "interrupted"));
    await peer.expect();
    equal(downloads.opened[1].state, "aborted");
    engine.pull([id1]);
    await subject.expect();
  },

  // A finished file and a new one in one zip.
  async zipWithAFinishedFileFails() {
    const {subject, engine, peer} = await finished();
    peer.tell(await fileOffer(2, "b", small));
    await subject.take();
    engine.pull([id1, id2]);
    await subject.take();
    peer.tell(fail(id2, "read", 3));
    await peer.expect(pull([id1, 2], [id2, 3]), stop(id1));
    await subject.expect(doneAgain(id1, "interrupted"), state(id2, "failed", "read"));
  },

  // Files finished in this session

  async contentThatTheTabRemembers() {
    const {subject, peer, offer} = await finished({autoDownload: true});
    // The sender has added the file twice.
    peer.tell({...offer, id: id2}, offersEnd);
    await subject.expect(
      {type: "offerReceived", id: id2, kind: "file", name: "a", size: 9, held: 0},
      doneAgain(id2),
      offersEnd,
    );
    await subject.clock.pass(1000);
    await peer.expect(ack(id2));
  },
};

export const tests = {
  ...contentTests, ...zipTests, ...earlyEndTests, ...limitTests, ...automaticTests, ...secondTests,
};
