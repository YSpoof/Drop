// The receiver without its link, and with a peer that has returned or restarted.

import {equal} from "../harness/assert.js";
import {namesIn} from "./downloadDouble.js";
import {settle} from "./memLink.js";
import {
  ack, bytes, decline, doneAgain, equalBytes, fail, fileOffer, keyOf, offerRemoved, offersEnd, pull, refusedPull,
  repeatId, state, stop, Subject, withdraw,
} from "./scriptPeer.js";

// Each read of a Blob takes milliseconds on a loaded computer.
export const timeout = 60_000;

const id1 = repeatId(1);
const id2 = repeatId(2);
const id3 = repeatId(3);
const id4 = repeatId(4);
const ids = [id1, id2, id3];

const small = bytes(9);
const offersOf = (count) => (
  Promise.all(Array.from({length: count}, (_, i) => fileOffer(i + 1, `photos/${i + 1}`, small)))
);
const interrupted = (id) => state(id, "available", "interrupted");
const received = ({id, name, size}, replaces) => (
  {type: "offerReceived", id, kind: "file", name, size, held: 0, ...(replaces && {replaces})}
);

// An engine with an open link, on which the peer has offered these files.
async function receiving(offers, config) {
  const subject = new Subject(config);
  const peer = await subject.handshake();
  await peer.expect(offersEnd);
  peer.tell(...offers, offersEnd);
  await peer.take();
  await subject.take();
  return {subject, peer, engine: subject.engine, downloads: subject.downloads};
}

// The link is lost, and the same device has opened the next one.
async function reconnected(subject, peer, session) {
  peer.link.lose();
  const next = await subject.handshake(session);
  await next.expect(offersEnd);
  return next;
}

// An engine that has finished one file, and an open link that offers it.
async function finished(config) {
  const offer = await fileOffer(1, "a", small);
  const all = await receiving([offer], config);
  all.engine.pull([id1]);
  all.peer.sendAll(1, small);
  await all.peer.take();
  await all.subject.take();
  return {...all, offer};
}

// An engine whose download has all its content and waits for the browser, when the
// link is lost.
async function finishing() {
  const offer = await fileOffer(1, "a", small);
  const all = await receiving([offer]);
  all.engine.pull([id1]);
  all.downloads.hold("end");
  all.peer.sendAll(1, small);
  await all.subject.expect(state(id1, "pulled"), state(id1, "receiving"));
  all.peer.link.lose();
  await all.subject.expect();
  return {...all, offer};
}

const lostTests = {
  // Lost link and pulled files

  async threeFilesPulled() {
    const offers = await offersOf(3);
    const {subject, engine, peer} = await receiving(offers);
    for (const id of ids) engine.pull([id]);
    peer.send(1, small.subarray(1));
    await subject.take();
    peer.link.lose();
    await subject.expect(...ids.map(interrupted));
    equal(subject.downloaded(), [["1", "aborted"]]);
    engine.setAutoDownload(true);
    // No download again by itself: the peer returns
    const next = await subject.handshake();
    next.tell(...offers, offersEnd);
    await subject.clock.pass(1000);
    await next.expect(offersEnd);
    // Interrupted files across a new link: they stay, with their reason
    await subject.expect(offersEnd);
    engine.pull([id2]);
    await next.expect(pull([id2, 1]));
    await subject.expect(state(id2, "pulled"));
  },

  async linkLostDuringAZip() {
    const {subject, engine, peer} = await receiving(await offersOf(3));
    engine.pull(ids);
    peer.sendAll(1, small);
    await subject.take();
    peer.link.lose();
    await subject.expect(...ids.map(interrupted));
    equal(subject.downloaded(), [["photos.zip", "aborted"]]);
  },

  async linkLostAfterTheLastByte() {
    const {subject, downloads, offer} = await finishing();
    downloads.release("end");
    await subject.expect(state(id1, "done"));
    equal(subject.downloaded(), [["a", "ended"]]);
    const next = await subject.handshake();
    next.tell(offer, offersEnd);
    await next.expect(offersEnd, ack(id1));
    // The ack was lost, so the peer offers it.
    await subject.expect(doneAgain(id1), offersEnd);
  },

  // Finishing an item: an offer during the last step

  async offeredAgainDuringTheLastStep() {
    for (const reason of [undefined, "canceled"]) {
      const {subject, downloads, offer} = await finishing();
      const next = await subject.handshake();
      next.tell(offer, offersEnd);
      await next.expect(offersEnd);
      await subject.expect(offersEnd);
      if (reason) downloads.opened[0].fail(reason);
      else downloads.release("end");
      // The stream was one of the lost link, so it is not stopped on this one.
      await next.expect(...(reason ? [] : [ack(id1)]));
      await subject.expect(reason ? interrupted(id1) : doneAgain(id1));
    }
  },

  // The new item takes the place at once, and what it takes over can be ended.
  async senderRestartsDuringTheLastStep() {
    const ends = [
      [({downloads}) => downloads.release("end"), ack(id2), doneAgain(id2)],
      [({engine}) => engine.dismiss([id2]), decline(id2), state(id2, "dismissed")],
      [({engine}) => engine.stop([id2]), undefined, state(id2, "available")],
      [({downloads}) => downloads.opened[0].fail("canceled"), undefined, interrupted(id2)],
    ];
    for (const [end, answer, event] of ends) {
      const all = await finishing();
      const {subject, offer} = all;
      const next = await subject.handshake("b");
      next.tell({...offer, id: id2}, offersEnd);
      await next.expect(offersEnd);
      await subject.expect(received({...offer, id: id2}, id1), state(id2, "receiving"), offersEnd);
      end(all);
      await next.expect(...(answer ? [answer] : []));
      await subject.expect(event);
      equal(subject.downloaded(), [["a", event.again ? "ended" : "aborted"]].map(([name, last]) => (
        [name, event.reason ? "canceled" : last]
      )));
    }
  },

  // offersEnd does not wait for a dialog of the browser.
  async lastStepEndsAfterOffersEnd() {
    for (const reason of [undefined, "canceled"]) {
      const {subject, downloads} = await finishing();
      const next = await subject.handshake();
      next.tell(offersEnd);
      await subject.expect(offersEnd);
      if (reason) downloads.opened[0].fail(reason);
      else downloads.release("end");
      await subject.expect(reason ? offerRemoved(id1) : state(id1, "done"));
    }
  },
};

const acrossTests = {
  // Interrupted files across a new link, Interrupted items of a browser

  async senderRestarted() {
    for (const reason of ["interrupted", "refused"]) {
      const offer = await fileOffer(1, "a", small);
      const {subject, engine, peer, downloads} = await receiving([offer], {autoDownload: true});
      await subject.clock.pass(1000);
      downloads.hold("write");
      peer.send(1, small.subarray(1));
      await settle();
      if (reason === "refused") downloads.opened[0].fail(reason);
      await settle();
      peer.link.lose();
      await subject.take();
      downloads.release("write");
      const next = await subject.handshake("b");
      const again = {...offer, id: id2};
      next.tell(again, offersEnd);
      await subject.clock.pass(1000);
      await next.expect(offersEnd);
      await subject.expect(received(again, id1), state(id2, "available", reason), offersEnd);
      engine.pull([id2]);
      await next.expect(pull([id2, 1]));
      next.sendAll(1, small);
      equal((await subject.states(id2)).at(-1), "done+again");
    }
  },

  async interruptedFileThatIsGone() {
    const offers = await offersOf(3);
    const {subject, engine, peer} = await receiving(offers);
    engine.pull([id1]);
    engine.pull([id2]);
    peer.link.lose();
    await subject.take();
    // Another device does not decide about them.
    const other = await subject.handshake("a", "other-device");
    other.tell(offersEnd);
    await subject.expect(offerRemoved(id3), offersEnd);
    other.link.lose();
    const next = await subject.handshake();
    next.tell(offers[1]);
    await subject.expect();
    next.tell(offersEnd);
    await subject.expect(offerRemoved(id1), offersEnd);
  },

  async sameContentTwice() {
    const offer = await fileOffer(1, "a", small);
    const {subject, engine, peer} = await receiving([offer, {...offer, id: id2}]);
    engine.pull([id1]);
    engine.pull([id2]);
    const next = await reconnected(subject, peer, "b");
    await subject.take();
    next.tell({...offer, id: id3}, {...offer, id: id4}, offersEnd);
    const replaced = (await subject.take()).filter(({type}) => type === "offerReceived").map((event) => event.replaces);
    equal(replaced, [id1, id2]);
  },

  // Failure repeated to a returned peer

  async failureOfAnEarlierLink() {
    const offer = await fileOffer(1, "a", small);
    const failures = [
      [["size"], "size", [fail(id1, "size")]],
      // The peer knows its own failures, also one after a failure of this side.
      [["read"], "read", []],
      [["size", "read"], "read", []],
    ];
    for (const [steps, reason, repeated] of failures) {
      const {subject, engine, peer: first} = await receiving([offer]);
      let peer = first;
      for (const [i, step] of steps.entries()) {
        engine.pull([id1]);
        await settle();
        if (step === "size") peer.end(i + 1);
        else peer.tell(fail(id1, step, i + 1));
        await settle();
      }
      equal((await subject.states(id1)).at(-1), `failed:${reason}`);
      for (let i = 0; i < 2; i++) {
        peer.link.lose();
        peer = await subject.handshake();
        peer.tell(offer, offer, offersEnd);
        await peer.expect(offersEnd, ...repeated);
        await subject.expect(offersEnd);
      }
      // The user can still pull it, and a success ends the failure.
      engine.pull([id1]);
      await peer.expect(pull([id1, 1]));
      peer.sendAll(1, small);
      equal(await subject.states(id1), ["pulled", "receiving", "done+again"]);
    }
  },
};

// An engine whose zip of three files was interrupted, and the next link of the same
// device, on which nothing is offered yet.
async function returning(session) {
  const offers = await offersOf(3);
  const all = await receiving(offers);
  all.engine.pull(ids);
  all.peer.sendAll(1, small);
  await settle();
  const next = await reconnected(all.subject, all.peer, session);
  await all.subject.take();
  return {...all, offers, next};
}

const repeatedOffersTests = {
  // Files pulled before the peer has repeated their offers

  async zipPulledDuringTheOffers() {
    const {subject, engine, next, offers} = await returning();
    next.tell(offers[0]);
    await subject.expect();
    engine.pull(ids);
    await subject.expect(...ids.map((id) => state(id, "pulled")));
    next.tell(offers[1], offers[2]);
    await next.expect();
    await subject.expect();
    next.tell(offersEnd);
    await next.expect(pull([id1, 1], [id2, 2], [id3, 3]));
    await subject.expect(offersEnd);
    for (const stream of [1, 2, 3]) next.sendAll(stream, small);
    await next.expectAnswers(...ids.map(ack));
    equal(subject.downloaded(), [["photos.zip", "aborted"], ["photos.zip", "ended"]]);
  },

  async filePulledBeforeItsOffer() {
    const {subject, engine, next, offers} = await returning();
    engine.pull([id2]);
    await subject.expect(state(id2, "pulled"));
    next.tell(...offers);
    await next.expect();
    next.tell(offersEnd);
    await next.expect(pull([id2, 1]));
    await subject.expect(offersEnd);
    next.sendAll(1, small);
    await next.expectAnswers(ack(id2));
    equal(subject.downloaded(), [["photos.zip", "aborted"], ["2", "ended"]]);
  },

  async pulledFileIsNotOfferedAgain() {
    const {subject, engine, next, offers} = await returning();
    engine.pull(ids);
    await subject.expect(...ids.map((id) => state(id, "pulled")));
    next.tell(offers[2], offers[0], offersEnd);
    await next.expect(pull([id1, 1], [id3, 2]));
    await subject.expect(offerRemoved(id2), offersEnd);
    engine.pull([id2]);
    await next.expect();
    await subject.expect();
  },

  async senderRestartedBeforeThePull() {
    const {subject, engine, next, offers} = await returning("b");
    engine.pull([id2, id1]);
    await subject.take();
    next.tell({...offers[0], id: id4}, {...offers[1], id: repeatId(5)}, offersEnd);
    await next.expect(pull([repeatId(5), 1], [id4, 2]));
  },

  async stoppedBeforeItsOffer() {
    const {subject, engine, next, offers} = await returning();
    engine.pull([id1, id2]);
    engine.stop([id1]);
    await subject.expect(state(id1, "pulled"), state(id2, "pulled"), state(id1, "available"));
    next.tell(...offers, offersEnd);
    await next.expect(pull([id2, 1]));
    await subject.expect(offersEnd);
  },

  // The command was not sent, so it waits as one that is given without a link.
  async linkLostBeforeOffersEnd() {
    const {subject, engine, next, offers} = await returning();
    next.tell(offers[0]);
    await settle();
    engine.pull([id1, id2]);
    const last = await reconnected(subject, next);
    await subject.expect(state(id1, "pulled"), state(id2, "pulled"));
    last.tell(...offers, offersEnd);
    await last.expect(pull([id1, 1], [id2, 2]));
  },

  // Another device cannot offer the file, and a finished one waits for its offer.
  async filesThatCannotBePulled() {
    const {subject, engine, next} = await returning();
    next.link.lose();
    const other = await subject.handshake("a", "other-device");
    engine.pull(ids);
    other.tell(offersEnd);
    await subject.expect(offersEnd);
    engine.pull(ids);
    await other.expect(offersEnd);
    await subject.expect();

    const again = await finished();
    const last = await reconnected(again.subject, again.peer);
    await again.subject.take();
    again.engine.pull([id1]);
    last.tell(offersEnd);
    await last.expect();
    await again.subject.expect(offersEnd);
  },
};

const offlineTests = {
  // Files pulled without a link

  async pulledWhileReconnecting() {
    const offers = await offersOf(3);
    const {subject, engine, peer, downloads} = await receiving(offers);
    peer.link.lose();
    engine.pull(ids);
    await subject.expect(...ids.map((id) => state(id, "pulled")));
    // Another peer
    const other = await subject.handshake("a", "other-device");
    other.tell(offersEnd);
    await other.expect(offersEnd);
    await subject.expect(offersEnd);
    other.link.lose();
    const next = await subject.handshake();
    next.tell(offers[2], offers[0]);
    await settle();
    engine.setLimit(Infinity);
    await next.expect(offersEnd);
    next.tell(offersEnd);
    // One download, in the order of the command.
    await next.expect(pull([id1, 1], [id3, 2]));
    await subject.expect(offerRemoved(id2), offersEnd);
    next.sendAll(1, small);
    next.sendAll(2, small);
    await next.expectAnswers(ack(id1), ack(id3));
    equal(subject.downloaded(), [["photos.zip", "ended"]]);
    equal(namesIn(downloads.opened[0].bytes()), ["photos/1", "photos/3"]);
  },

  async pulledBeforeTheSenderRestarted() {
    const offers = await offersOf(2);
    const {subject, engine, peer} = await receiving(offers);
    peer.link.lose();
    engine.pull([id2, id1]);
    await subject.take();
    const next = await subject.handshake("b");
    const again = [{...offers[0], id: id3}, {...offers[1], id: id4}];
    next.tell(...again, offersEnd);
    await next.expect(offersEnd, pull([id4, 1], [id3, 2]));
    await subject.expect(
      received(again[0], id1), state(id3, "pulled"), received(again[1], id2), state(id4, "pulled"), offersEnd,
    );
  },

  async stoppedWhileOffline() {
    const offers = await offersOf(3);
    const {subject, engine, peer} = await receiving(offers);
    peer.link.lose();
    engine.pull(ids);
    engine.setAutoDownload(true);
    await subject.take();
    engine.stop([id1]);
    engine.dismiss([id2]);
    await subject.expect(state(id1, "available"), state(id2, "dismissed"));
    const next = await subject.handshake();
    next.tell(...offers, offersEnd);
    await subject.clock.pass(1000);
    await next.expect(offersEnd, decline(id2), pull([id3, 1]));
  },

  // The command had no answer yet when the limit became known.
  async offlinePullAboveTheLimit() {
    const offers = await offersOf(2);
    const {subject, engine, peer} = await receiving(offers);
    peer.link.lose();
    engine.pull([id1, id2]);
    engine.setLimit(20);
    await subject.expect(state(id1, "pulled"), state(id2, "pulled"));
    const next = await subject.handshake();
    next.tell(...offers, offersEnd);
    await next.expect(offersEnd);
    await subject.expect(state(id1, "available"), state(id2, "available"), refusedPull("zipLimit"), offersEnd);
    next.link.lose();
    await subject.take();
    // One that is given now is refused at once.
    engine.pull([id1, id2]);
    await subject.expect(refusedPull("zipLimit"));
  },

  // Received items at the end of a session

  async endOfTheSession() {
    const offers = await offersOf(3);
    const {subject, engine, peer} = await receiving(offers);
    engine.pull([id1]);
    await subject.take();
    peer.link.lose();
    await subject.expect(interrupted(id1));
    engine.pull([id2]);
    await subject.expect(state(id2, "pulled"));
    engine.end();
    await subject.expect(state(id2, "failed", "sessionEnded"));
    engine.end();
    await subject.expect();
    // In a later session they wait for a tap.
    const next = await subject.handshake();
    engine.setAutoDownload(true);
    next.tell(...offers.slice(0, 2), offersEnd);
    await subject.clock.pass(1000);
    await next.expect(offersEnd);
    await subject.expect(offerRemoved(id3), offersEnd);
    engine.pull([id1, id2]);
    await next.expect(pull([id1, 1], [id2, 2]));
  },
};

const finishedTests = {
  // Files finished in this session

  async receiverReloaded() {
    const offers = await offersOf(5);
    // What the page downloaded before its reload.
    const keys = new Set(await Promise.all(offers.slice(0, 3).map((offer) => keyOf(offer))));
    const subject = new Subject({finished: keys, autoDownload: true});
    const peer = await subject.handshake();
    peer.tell(...offers, offersEnd);
    await peer.expect(offersEnd, ...ids.map(ack));
    await subject.expect(
      ...offers.slice(0, 3).flatMap((offer) => [received(offer), doneAgain(offer.id)]),
      ...offers.slice(3).map((offer) => received(offer)),
      offersEnd,
    );
    await subject.clock.pass(1000);
    await peer.expect(pull([offers[3].id, 1], [offers[4].id, 2]));
  },

  // Another device has files of its own.
  async sameFileOfAnotherDevice() {
    const {subject, peer, offer} = await finished();
    peer.link.lose();
    await subject.expect(state(id1, "done"));
    const other = await subject.handshake("a", "other-device");
    other.tell({...offer, id: id2});
    await other.expect(offersEnd);
    await subject.expect(received({...offer, id: id2}));
  },

  // Finished file of a restarted sender

  async restartedSenderOfAFinishedFile() {
    const {subject, engine, peer, downloads, offer} = await finished();
    const next = await reconnected(subject, peer, "b");
    await subject.take();
    const again = {...offer, id: id2};
    next.tell(again, offersEnd);
    await next.expect(ack(id2));
    await subject.expect(received(again, id1), doneAgain(id2), offersEnd);
    engine.pull([id2]);
    next.sendAll(1, small);
    await next.expectAnswers(pull([id2, 1]), ack(id2));
    equalBytes(downloads.opened[1].bytes(), small);
  },

  async dismissedFileOfARestartedSender() {
    const {subject, engine, peer, offer} = await finished();
    engine.dismiss([id1]);
    await subject.take();
    const next = await reconnected(subject, peer, "b");
    next.tell({...offer, id: id2}, offersEnd);
    await next.expect(ack(id2));
    await subject.expect(offersEnd);
    engine.pull([id2]);
    await next.expect();
  },

  // The sender removes a file and adds it again.
  async finishedFileAddedAgain() {
    const {subject, peer, offer} = await finished();
    peer.tell({type: "withdraw", id: id1}, {...offer, id: id2});
    await peer.expect(ack(id2));
    await subject.expect(state(id1, "done"), received({...offer, id: id2}, id1), doneAgain(id2));
  },

  // Downloading a finished file again

  async afterAReconnect() {
    const {subject, engine, peer} = await finished();
    peer.link.lose();
    await subject.expect(state(id1, "done"));
    engine.pull([id1]);
    await subject.expect();
    const next = await subject.handshake();
    next.tell(offersEnd);
    await subject.expect(offersEnd);
    engine.pull([id1]);
    await subject.expect();
    await next.expect(offersEnd);
  },

  // Second download that ends early

  async linkLostDuringTheSecondDownload() {
    const {subject, engine, peer, downloads} = await finished();
    engine.pull([id1]);
    peer.send(2, small.subarray(0, 4));
    await subject.take();
    peer.link.lose();
    await subject.expect(state(id1, "done", "interrupted"));
    equal(downloads.opened[1].state, "aborted");
    const next = await subject.handshake();
    next.tell(offersEnd);
    await subject.expect(offersEnd);
    await next.expect(offersEnd);
  },

  // Life of the reason of a download: it stays when only `again` goes.
  async linkLostAfterACutSecondDownload() {
    const {subject, engine, peer} = await finished();
    engine.pull([id1]);
    engine.stop([id1]);
    await subject.expect(state(id1, "pulled"), doneAgain(id1, "interrupted"));
    await peer.expect(pull([id1, 2]), stop(id1));
    peer.link.lose();
    await subject.expect(state(id1, "done", "interrupted"));
  },

  // A second pull that waits for the limit ends with its offer.
  async secondPullWithoutTheLimit() {
    const ends = {
      lost: (peer) => peer.link.lose(),
      withdrawn: (peer) => peer.tell(withdraw(id1)),
    };
    for (const end of Object.values(ends)) {
      const offer = await fileOffer(1, "a", small);
      const {subject, engine, peer} = await receiving([offer], {limit: null, finished: new Set([await keyOf(offer)])});
      engine.pull([id1]);
      await subject.expect(state(id1, "pulled"));
      end(peer);
      await subject.expect(state(id1, "done", "interrupted"));
      engine.setLimit(Infinity);
      await subject.expect();
    }
  },
};

export const tests = {...lostTests, ...acrossTests, ...repeatedOffersTests, ...offlineTests, ...finishedTests};
