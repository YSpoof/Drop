// The rules of the wire for a receiver: offers, streams, credit, and what each end
// of a transfer tells the peer. What is particular to downloads of a browser is in
// receiverDownloads_test.js.

import {equal} from "../harness/assert.js";
import {settle} from "./memLink.js";
import {
  ack, bytes, credit, decline, doneAgain, equalBytes, fail, file, fileOffer, KiB, MiB, offerRemoved, offersEnd, pull,
  repeatId, state, stop, Subject, textOffer, withdraw,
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

// The last credit among messages, each of which is higher than the one before.
function lastCredit(messages) {
  const credits = messages.filter(({type}) => type === "credit").map((message) => message.bytes);
  equal(credits, credits.toSorted((a, b) => a - b));
  equal(new Set(credits).size, credits.length);
  return credits.at(-1);
}

export const tests = {
  // Offers

  async offerIsShown() {
    const {subject, peer} = await receiving();
    const offer = await fileOffer(1, "notes/what?.txt", bytes(10));
    peer.tell(offer, offer, offersEnd);
    await subject.expect(
      {type: "offerReceived", id: id1, kind: "file", name: "notes/what_.txt", size: 10, held: 0},
      offersEnd,
    );
    await peer.expect();
  },

  async rejectedNames() {
    const {subject, peer} = await receiving();
    const names = ["../../.bashrc", "/etc/passwd", "C:/Windows/x.dll"];
    for (const [i, name] of names.entries()) {
      peer.tell(await fileOffer(i + 1, name, bytes(1)));
      await peer.expect(fail(repeatId(i + 1), "name"));
    }
    await subject.expect();
  },

  // A file waits for its key, a text does not.
  async offersKeepTheirOrder() {
    const {subject, peer} = await receiving();
    peer.tell(await fileOffer(1, "a", bytes(5)), textOffer(2, "b"), await fileOffer(3, "c", bytes(5)), offersEnd);
    const events = await subject.take();
    equal(events.map(({type, id}) => id ?? type), [id1, id2, id2, id3, "offersEnd"]);
  },

  async withdrawnRightAfterTheOffer() {
    const {subject, engine, peer} = await receiving({autoDownload: true});
    peer.tell(await fileOffer(1, "a", bytes(5)), withdraw(id1), offersEnd);
    equal((await subject.take()).slice(1), [offerRemoved(id1), offersEnd]);
    engine.pull([id1]);
    await subject.clock.pass(1000);
    await subject.expect();
    await peer.expect();
  },

  async offerWithAnOwnId() {
    const {subject, peer} = await receiving();
    const [id] = await subject.add(file("a", bytes(1)));
    peer.tell({...(await fileOffer(1, "b", bytes(1))), id});
    await subject.expect();
  },

  async lookupsOfALostLinkAreSkipped() {
    const {subject, peer} = await receiving();
    const offers = await Promise.all([1, 2, 3].map((n) => fileOffer(n, `${n}`, bytes(1))));
    peer.tell(...offers);
    let taken = 0;
    const {take} = peer.engineEnd;
    // The link is lost right behind the last offer.
    peer.engineEnd.take = (name, data) => {
      take.call(peer.engineEnd, name, data);
      if (name === "control" && ++taken === 3) peer.link.lose();
    };
    await settle();
    const next = await subject.handshake();
    next.tell(offers[2]);
    equal((await subject.take()).filter(({type, name}) => type === "offerReceived" && name === "3").length, 1);
    equal((await subject.take()).length, 0);
  },

  // Text items, State of a text item

  async textIsDoneAtOnce() {
    const {subject, engine, peer} = await receiving();
    peer.tell(textOffer(1, "https://example.com\u0007"));
    await subject.expect(
      {type: "offerReceived", id: id1, kind: "text", text: "https://example.com"},
      state(id1, "done"),
    );
    await peer.expect(ack(id1));
    engine.pull([id1]);
    engine.dismiss([id1]);
    await subject.expect(state(id1, "dismissed"));
    await peer.expect();
  },

  // Completion

  async completeFile() {
    const {subject, engine, peer, downloads} = await receiving();
    const data = bytes(100_000);
    peer.tell(await fileOffer(1, "a", data));
    await subject.take();
    engine.pull([id1, id1, id2]);
    await subject.expect(state(id1, "pulled"));
    await peer.expect(pull([id1, 1]));
    downloads.hold("end");
    peer.sendAll(1, data);
    await subject.expect(state(id1, "receiving"));
    await peer.expectAnswers();
    downloads.release("end");
    await subject.expect(doneAgain(id1));
    await peer.expect(ack(id1));
    equal(subject.downloaded(), [["a", "ended"]]);
    equalBytes(downloads.opened[0].bytes(), data);
  },

  async emptyFile() {
    const {subject, peer} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(0)));
    equal(subject.downloaded(), []);
    peer.end(1);
    await peer.expect(ack(id1));
    await subject.expect(state(id1, "receiving"), doneAgain(id1));
    equal(subject.downloaded(), [["a", "ended"]]);
  },

  async missingBytes() {
    const {subject, peer} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(1000)));
    peer.sendAll(1, bytes(900));
    await peer.expect(credit(900), fail(id1, "size", 1));
    equal(await subject.states(id1), ["receiving", "failed:size"]);
    equal(subject.downloaded(), [["a", "aborted"]]);
  },

  // Size limit of a received item

  async tooManyBytes() {
    const {subject, peer} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(1000)));
    peer.send(1, bytes(1200), 600);
    const messages = await peer.take();
    equal([lastCredit(messages), messages.filter(({type}) => type === "fail")], [1200, [fail(id1, "size", 1)]]);
    equal(await subject.states(id1), ["receiving", "failed:size"]);
    equal(subject.downloaded(), [["a", "aborted"]]);
  },

  async framesAfterTheEnd() {
    const {subject, peer, downloads} = await receiving();
    downloads.hold("write");
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(10)));
    peer.sendAll(1, bytes(10));
    peer.sendAll(1, bytes(7));
    await settle();
    downloads.release("write");
    const messages = await peer.take();
    equal([lastCredit(messages), messages.at(-1)], [17, ack(id1)]);
    equalBytes(downloads.opened[0].bytes(), bytes(10));
  },

  // Stream numbers

  async sameItemTwice() {
    const {subject, engine, peer} = await receiving();
    const offers = await Promise.all([1, 2, 3].map((n) => fileOffer(n, `${n}`, bytes(9))));
    await subject.offerAndPullEach(peer, ...offers);
    engine.stop([id3]);
    engine.pull([id3]);
    await peer.expect(stop(id3), pull([id3, 4]));
    equal(await subject.states(id3), ["available", "pulled"]);
    // A new link starts again.
    peer.link.lose();
    const next = await subject.handshake();
    next.tell(offers[1]);
    await settle();
    engine.pull([id2]);
    await next.expect(offersEnd, pull([id2, 1]));
  },

  async manyItems() {
    const {subject, engine, peer} = await receiving();
    const {head} = await fileOffer(1, "a", bytes(1));
    const ids = Array.from({length: 5000}, (_, i) => i.toString(16).padStart(32, "0"));
    peer.tell(...ids.map((id) => ({type: "offer", kind: "file", id, name: id, size: 1, mtime: 0, head})));
    await subject.take();
    engine.pull(ids);
    const messages = await peer.take();
    equal(messages.length < 20, true);
    equal(messages.flatMap(({items}) => items), ids.map((id, i) => ({id, offset: 0, stream: i + 1})));
  },

  // Frames of closed streams

  async lateFramesOfAStoppedItem() {
    const {subject, engine, peer, downloads} = await receiving();
    const [a, b] = [bytes(100_000, 1), bytes(50_000, 2)];
    await subject.offerAndPullEach(peer, await fileOffer(1, "a", a), await fileOffer(2, "b", b));
    peer.send(1, a.subarray(0, 1000));
    await settle();
    engine.stop([id1]);
    peer.send(1, a.subarray(1000));
    peer.sendAll(2, b);
    equal(lastCredit(await peer.take()), 150_000);
    equal(subject.downloaded(), [["a", "aborted"], ["b", "ended"]]);
    equalBytes(downloads.opened[1].bytes(), b);
  },

  async unknownStream() {
    const {peer} = await receiving();
    peer.send(77, bytes(1000));
    await peer.expect(credit(1000));
    peer.link.sendFrame(new Uint8Array(3));
    await peer.expect();
  },

  // Credit

  async creditInSteps() {
    const {subject, peer, downloads} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(3 * MiB)));
    downloads.hold("write");
    peer.send(1, bytes(2 * MiB));
    await settle();
    downloads.release("write");
    await peer.expect(credit(MiB), credit(2 * MiB));
  },

  async creditOfTwoItems() {
    const {subject, engine, peer} = await receiving();
    await subject.offerAndPullEach(peer, await fileOffer(1, "a", bytes(300)), await fileOffer(2, "b", bytes(300)));
    engine.stop([id2]);
    peer.send(1, bytes(300));
    peer.send(2, bytes(200));
    equal(lastCredit(await peer.take()), 500);
  },

  async nothingIsCreditedBeforeItIsTaken() {
    const {subject, engine, peer, downloads} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(4 * MiB)));
    downloads.hold("write");
    peer.send(1, bytes(4 * MiB));
    await peer.expect();
    engine.stop([id1]);
    // It is dropped at once.
    const messages = await peer.take();
    equal([messages[0], lastCredit(messages)], [stop(id1), 4 * MiB]);
  },

  async creditHoweverADownloadEnds() {
    const ends = {
      stop: ({engine}) => engine.stop([id1]),
      dismiss: ({engine}) => engine.dismiss([id1]),
      withdraw: ({peer}) => peer.tell(withdraw(id1)),
      failure: ({peer}) => peer.tell(fail(id1, "read", 1)),
      cancel: ({downloads}) => downloads.opened[0].fail("canceled"),
    };
    for (const end of Object.values(ends)) {
      const all = await receiving();
      const {subject, peer, downloads} = all;
      await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(1000)));
      downloads.hold("write");
      peer.send(1, bytes(500), 100);
      await peer.expect();
      end(all);
      equal(lastCredit(await peer.take()), 500);
      peer.send(1, bytes(400), 100);
      equal(lastCredit(await peer.take()), 900);
    }
  },

  // Window overrun

  async senderIgnoresTheWindow() {
    const {subject, peer, downloads} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(20 * MiB)));
    downloads.hold("write");
    peer.send(1, bytes(8 * MiB));
    await peer.expect();
    peer.send(1, bytes(12 * MiB));
    const messages = await peer.take();
    equal(messages.filter(({type}) => type !== "credit"), [fail(id1, "protocol", 1)]);
    equal(lastCredit(messages), 20 * MiB);
    equal(await subject.states(id1), ["receiving", "failed:protocol"]);
    equal(subject.downloaded(), [["a", "aborted"]]);
  },

  // Finishing an item

  async nothingOfThePeerCancelsTheLastStep() {
    const {subject, peer, downloads} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(9)));
    downloads.hold("end");
    peer.sendAll(1, bytes(9));
    await settle();
    peer.tell(withdraw(id1), fail(id1, "read", 1));
    equal(await subject.states(id1), ["receiving"]);
    downloads.release("end");
    equal(await subject.states(id1), ["done"]);
    await peer.expect(credit(9), ack(id1));
  },

  async lastStepOfAWithdrawnItemFails() {
    const {subject, peer, downloads} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(9)));
    downloads.hold("end");
    peer.sendAll(1, bytes(9));
    await subject.take();
    peer.tell(withdraw(id1));
    await subject.expect();
    downloads.opened[0].fail("canceled");
    await subject.expect(offerRemoved(id1));
  },

  // Stop by the receiver

  async stopAndPullAgain() {
    const {subject, engine, peer, downloads} = await receiving();
    const data = bytes(3 * MiB);
    await subject.offerAndPull(peer, await fileOffer(1, "a", data));
    peer.send(1, data.subarray(0, MiB));
    await peer.take();
    engine.stop([id1]);
    engine.stop([id1]);
    engine.pull([id1]);
    await peer.expect(stop(id1), pull([id1, 2]));
    equal(await subject.states(id1), ["receiving", "available", "pulled"]);
    peer.sendAll(2, data);
    equal((await peer.take()).at(-1), ack(id1));
    equal(subject.downloaded(), [["a", "aborted"], ["a", "ended"]]);
    equalBytes(downloads.opened[1].bytes(), data);
  },

  // Declining an offer, Dismissing a finished item

  async dismiss() {
    const {subject, engine, peer} = await receiving();
    peer.tell(await fileOffer(1, "a", bytes(MiB)), await fileOffer(2, "b", bytes(9)));
    await subject.take();
    engine.dismiss([id2, id2]);
    await peer.expect(decline(id2));
    await subject.expect(state(id2, "dismissed"));
    engine.pull([id2, id1]);
    peer.send(1, bytes(KiB));
    await settle();
    engine.dismiss([id1]);
    await peer.expect(pull([id1, 1]), credit(KiB), decline(id1));
    equal(await subject.states(id1), ["pulled", "receiving", "dismissed"]);
    equal(subject.downloaded(), [["a", "aborted"]]);
  },

  async dismissAFinishedItem() {
    const {subject, engine, peer} = await receiving();
    const offer = await fileOffer(1, "a", bytes(9));
    await subject.offerAndPull(peer, offer);
    peer.sendAll(1, bytes(9));
    await peer.take();
    engine.dismiss([id1]);
    equal(await subject.states(id1), ["receiving", "done+again", "dismissed"]);
    await peer.expect();
    peer.link.lose();
    const next = await subject.handshake();
    next.tell(offer);
    await next.expect(offersEnd, ack(id1));
    await subject.expect();
  },

  // Failure of an item, Stream of a failure

  async failureAtTheSender() {
    const {subject, engine, peer} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(9)));
    engine.stop([id1]);
    engine.pull([id1]);
    peer.tell(fail(id1, "read", 1), fail(id1, "read"), fail(id2, "read", 2));
    equal(await subject.states(id1), ["available", "pulled"]);
    await peer.take();
    peer.tell(fail(id1, "diskOnFire", 2));
    equal(await subject.states(id1), ["failed:unknown"]);
    await peer.expect();
  },

  // Withdrawing an offer

  async withdrawnItems() {
    const {subject, peer} = await receiving();
    await subject.offerAndPullEach(peer, await fileOffer(1, "a", bytes(100)), await fileOffer(2, "b", bytes(9)));
    peer.tell(await fileOffer(3, "c", bytes(9)));
    peer.send(1, bytes(50));
    await subject.take();
    peer.tell(withdraw(id1), withdraw(id3));
    await subject.expect(offerRemoved(id1), offerRemoved(id3));
    peer.send(1, bytes(50));
    peer.sendAll(2, bytes(9));
    const messages = await peer.take();
    equal([lastCredit(messages), messages.at(-1)], [109, ack(id2)]);
    equal(messages.some(({type}) => type === "stop"), false);
    equal(subject.downloaded(), [["a", "aborted"], ["b", "ended"]]);
  },

  // Limits against a peer

  async creditsWithAnUnreadControlChannel() {
    const {subject, peer} = await receiving();
    const {control} = peer.engineEnd;
    control.hold();
    peer.engineEnd.backlog = MiB - 1000;
    peer.send(99, bytes(1000), 1);
    await settle();
    equal(control.buffered >= 1000 && control.buffered < 1100, true);
    peer.engineEnd.backlog = 0;
    control.release();
    await subject.clock.pass(20);
    equal(lastCredit(await peer.take()), 1000);
  },

  async floodWithAnUnreadControlChannel() {
    const {subject, peer} = await receiving();
    const offer = await fileOffer(1, "a", bytes(10));
    await subject.offerAndPull(peer, offer);
    peer.engineEnd.backlog = 8 * MiB + 1;
    peer.tell({...offer, id: id2, name: "../a"}, {...offer, id: id3, name: "../b"});
    await settle();
    equal(peer.ends, [{reason: "lost"}, "closed"]);
    equal(peer.messages, []);
    await subject.expect(state(id1, "available", "interrupted"));
  },

  // The lengths of such files together are no exact number.
  async sizesThatNoFileHas() {
    const {subject, engine, peer} = await receiving();
    const offer = await fileOffer(1, "a", bytes(1));
    const huge = {...offer, size: Number.MAX_SAFE_INTEGER};
    peer.tell(huge, {...huge, id: id2, name: "b"});
    await subject.take();
    engine.pull([id1, id2]);
    await subject.expect({type: "commandFailed", command: "pull", reason: "zipLimit"});
    await peer.expect();
  },

  // Progress of a download in a browser

  async progress() {
    const {subject, engine, peer} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(1000)));
    const progress = (count) => ({type: "progress", id: id1, own: false, bytes: count, size: 1000});
    peer.send(1, bytes(200), 50);
    await subject.expect(state(id1, "receiving"));
    await subject.clock.pass(100);
    await subject.expect(progress(200));
    await subject.clock.pass(1000);
    await subject.expect();
    engine.stop([id1]);
    engine.pull([id1]);
    peer.send(2, bytes(100));
    await subject.take();
    await subject.clock.pass(100);
    await subject.expect(progress(100));
  },
};
