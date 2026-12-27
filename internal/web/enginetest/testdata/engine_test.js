import {equal} from "../harness/assert.js";
import {createClock, memLinks, settle} from "./memLink.js";
import {
  ack, bytes, decline, fail, file, fileOffer, KiB, offerRemoved, offersEnd, peerDevice, pull, repeatId, state, Subject,
  textOffer, withdraw,
} from "./scriptPeer.js";

// Each read of a Blob takes milliseconds on a loaded computer.
export const timeout = 60_000;

const id1 = repeatId(1);
const id2 = repeatId(2);
const id3 = repeatId(3);
const id4 = repeatId(4);

const names = (messages) => messages.map(({type, name}) => name ?? type);

// The two ends of a link with what each of them has got.
function linked(delay) {
  const clock = createClock();
  const ends = memLinks(clock, delay);
  const got = ends.map((end) => {
    const log = [];
    end.listen({
      control: (text) => log.push(text),
      frame: (frame) => log.push(new Uint8Array(frame).length),
      end: () => log.push("end"),
    });
    return log;
  });
  return {clock, a: ends[0], b: ends[1], gotA: got[0], gotB: got[1]};
}

const linkTests = {
  async linkDeliversFramesAfterALaterControlMessage() {
    const {a, gotB} = linked(0);
    a.data.hold();
    a.sendFrame(new Uint8Array(5));
    a.sendControl("later");
    await settle();
    equal(gotB, ["later"]);
    a.data.release();
    await settle();
    equal(gotB, ["later", 5]);
  },

  async linkDelaysBothWays() {
    const {clock, a, b, gotA, gotB} = linked(25);
    for (const end of [a, b]) {
      end.sendControl("message");
      end.sendFrame(new Uint8Array(5));
    }
    await clock.pass(24);
    equal([gotA, gotB], [[], []]);
    await clock.pass(1);
    equal([gotA.toSorted(), gotB.toSorted()], [[5, "message"], [5, "message"]]);
  },

  async linkBlocksWithAFullBuffer() {
    const {a} = linked(0);
    [a.high, a.low] = [10, 5];
    a.data.hold();
    let ready = 0;
    const send = () => a.ready().then(() => {
      ready++;
      a.sendFrame(new Uint8Array(6));
    });
    await send();
    await send();
    send();
    await settle();
    equal(ready, 2);
    a.data.release();
    await settle();
    equal(ready, 3);
  },

  async linkIsLostSuddenly() {
    const {a, b, gotA, gotB} = linked(0);
    a.sendControl("lost");
    a.lose();
    b.sendControl("lost too");
    await settle();
    equal([gotA, gotB], [["end"], ["end"]]);
    await a.ready();
  },

  async linkClosesBehindItsControlMessages() {
    const {a, b, gotA, gotB} = linked(0);
    a.sendControl("bye");
    b.sendControl("not heard");
    a.close();
    await settle();
    equal([gotA, gotB], [[], ["bye", "end"]]);
  },
};

// An engine that receives one file, and has pulled a second one.
async function receiving() {
  const subject = new Subject();
  const peer = await subject.handshake();
  const offers = [await fileOffer(1, "a", bytes(100)), await fileOffer(2, "b", bytes(9))];
  await subject.offerAndPullEach(peer, ...offers);
  peer.send(1, bytes(50));
  equal(await subject.states(id1), ["receiving"]);
  return {subject, engine: subject.engine, peer, offers};
}

const handshakeTests = {
  // Peer handshake

  async linkOpens() {
    const subject = new Subject();
    const [id] = await subject.add(file("a", bytes(1)));
    const peer = subject.connect();
    const [hello, ...others] = await peer.take();
    equal(hello, {type: "hello", v: 2, deviceId: "engine-device", sessionId: subject.engine.sessionId});
    equal([others, peer.opened], [[], []]);
    peer.hello();
    equal((await peer.take()).map((message) => message.id ?? message.type), [id, "offersEnd"]);
    equal(peer.opened, [{deviceId: peerDevice, sessionId: repeatId("a"), peer: "new"}]);
    equal(peer.ends, []);
  },

  // Control message format

  async ignoredMessages() {
    const subject = new Subject();
    const peer = await subject.handshake();
    await peer.take();
    for (const text of ['{"type":"somethingNew"}', '{"type":"credit","bytes":"1"}', "{", "[]"]) peer.link.sendControl(text);
    peer.hello("b");
    await peer.expect();
    await subject.expect();
    equal([peer.ends, peer.opened.length], [[], 1]);
  },

  // Peer version mismatch

  async versionMismatch() {
    const others = [
      ['{"type":"hello","v":3}', {reason: "version", version: 3}],
      ['{"type":"offersEnd"}', {reason: "version"}],
      ["no JSON", {reason: "version"}],
    ];
    for (const [text, end] of others) {
      const subject = new Subject();
      await subject.add(file("a", bytes(1)));
      const peer = subject.connect();
      peer.link.sendControl(text);
      equal((await peer.take()).map(({type, v}) => [type, v]), [["hello", 2]]);
      equal([peer.ends, peer.opened], [[end, "closed"], []]);
      await subject.expect();
      // The engine is ready for the next peer.
      equal(names(await (await subject.handshake()).take()), ["a", "offersEnd"]);
    }
  },

  // Recognizing a peer

  async recognizedPeers() {
    const subject = new Subject();
    const links = [["a"], ["a"], ["b"], ["c", "other"], ["b"], ["c", "other"], ["a"]];
    const kinds = [];
    for (const link of links) {
      const peer = await subject.handshake(...link);
      kinds.push(peer.opened[0].peer);
      peer.link.lose();
      await settle();
      equal(peer.ends, ["closed", {reason: "lost"}]);
    }
    equal(kinds, ["new", "returned", "restarted", "new", "returned", "returned", "restarted"]);
  },

  async newLinkReplacesTheOldOne() {
    const subject = new Subject();
    const peer = await subject.handshake();
    await subject.handshake();
    equal(peer.ends, [{reason: "lost"}, "closed"]);
  },

  // Intended end of a session

  async goodbye() {
    const subject = new Subject();
    const peer = await subject.handshake();
    await peer.take();
    subject.engine.end(true);
    await peer.expect({type: "bye"});
    equal(peer.ends, ["closed"]);
    const next = await subject.handshake();
    next.tell(textOffer(1, "last words"), {type: "bye"});
    await settle();
    equal(next.ends[0], {reason: "bye"});
    equal(await subject.states(id1), ["done"]);
  },
};

const offerTests = {
  // Offers to a returned peer, Offers to a restarted or new peer

  async offersOfTheNextLink() {
    const subject = new Subject();
    const files = ["a", "b", "c", "d", "e"].map((name) => file(name, bytes(1)));
    const ids = await subject.add(...files);
    const peer = await subject.handshake();
    peer.tell(ack(ids[0]), decline(ids[1]), fail(ids[2], "space"));
    await subject.take();
    peer.link.lose();

    const returned = await subject.handshake();
    equal((await returned.take()).map(({id}) => id), [...ids.slice(2), undefined]);
    await subject.expect();
    returned.link.lose();

    const other = await subject.handshake("a", "other-device");
    equal(names(await other.take()), ["a", "b", "c", "d", "e", "offersEnd"]);
    equal((await subject.take()).map(({id, state: name}) => [id, name]), ids.slice(0, 3).map((id) => [id, "offered"]));
    other.link.lose();

    // The first peer returns: its answers still count.
    const again = await subject.handshake();
    equal(names(await again.take()), ["c", "d", "e", "offersEnd"]);
    equal((await subject.take()).map(({state: name}) => name), ["delivered", "declined"]);
    again.link.lose();

    const restarted = await subject.handshake("b");
    equal(names(await restarted.take()), ["a", "b", "c", "d", "e", "offersEnd"]);
    equal((await subject.take()).map(({state: name}) => name), ["offered", "offered"]);
  },

  // End of the first offers

  async offersEndComesAfterTheFilesThatAreRead() {
    const subject = new Subject();
    const {engine} = subject;
    const peer = subject.connect();
    await settle();
    engine.addFiles(["a", "b", "c"].map((name) => ({file: file(name, bytes(1)), name})));
    peer.hello();
    await settle();
    engine.addText("later");
    equal(names(await peer.take()), ["hello", "a", "b", "c", "offersEnd", "offer"]);
  },

  // Available offers

  async availableOffersLeaveWithTheNextLink() {
    const subject = new Subject();
    const peer = await subject.handshake();
    const offers = [await fileOffer(1, "a", bytes(1)), await fileOffer(2, "b", bytes(1))];
    peer.tell(...offers, offersEnd);
    await subject.take();
    peer.link.lose();
    await subject.expect();
    const next = await subject.handshake();
    next.tell(offers[1], offersEnd);
    await subject.expect(
      offerRemoved(id1),
      offerRemoved(id2),
      {type: "offerReceived", id: id2, kind: "file", name: "b", size: 1, held: 0},
      offersEnd,
    );
  },

  // Own items at the end of a session

  async ownItemsAtTheEnd() {
    const subject = new Subject();
    const ids = await subject.add(...["a", "b", "c", "d"].map((name) => file(name, bytes(100 * KiB))));
    const peer = await subject.handshake();
    peer.tell(ack(ids[3]));
    peer.engineEnd.frameSize = 1 * KiB;
    peer.engineEnd.high = 0;
    peer.engineEnd.data.hold();
    peer.pullAll(...ids.slice(0, 3));
    equal((await subject.take()).map(({state: name}) => name), ["delivered", "queued", "queued", "queued", "sending"]);
    peer.tell({type: "bye"});
    const events = await subject.take();
    equal(events.map(({id, state: name}) => [id, name]), ids.slice(0, 3).map((id) => [id, "offered"]));
  },
};

const receivedTests = {
  // Interrupted items that are gone

  async failedFileThatIsGone() {
    const {subject, engine, peer} = await receiving();
    peer.tell(fail(id1, "read", 1));
    equal(await subject.states(id1), ["failed:read"]);
    engine.stop([id2]);
    peer.link.lose();
    await subject.take();
    // Another device does not decide about it.
    const other = await subject.handshake("a", "other-device");
    other.tell(offersEnd);
    await subject.expect(offerRemoved(id2), offersEnd);
    other.link.lose();
    const next = await subject.handshake();
    await subject.expect();
    next.tell(offersEnd);
    await subject.expect(offerRemoved(id1), offersEnd);
  },

  async failedFileOfARestartedSender() {
    const {subject, peer, offers} = await receiving();
    peer.tell(fail(id1, "read", 1), withdraw(id2));
    await settle();
    peer.link.lose();
    await subject.take();
    const next = await subject.handshake("b");
    next.tell({...offers[0], id: id3}, offersEnd);
    await subject.expect(
      {type: "offerReceived", id: id3, kind: "file", name: "a", size: 100, held: 0},
      offerRemoved(id1),
      offersEnd,
    );
  },

  // Received items at the end of a session

  async ownEnd() {
    for (const byPeer of [false, true]) {
      const {subject, engine, peer} = await receiving();
      peer.tell(await fileOffer(3, "c", bytes(1)));
      await subject.take();
      if (byPeer) peer.tell({type: "bye"});
      else engine.end(true);
      await subject.expect(state(id1, "failed", "sessionEnded"), state(id2, "failed", "sessionEnded"));
      equal(subject.downloaded(), [["a", "aborted"]]);
    }
  },

  // Items already stored

  async lostAcknowledgement() {
    const {subject, peer, offers} = await receiving();
    peer.send(1, bytes(50));
    peer.end(1);
    await settle();
    peer.link.lose();
    await subject.take();
    const next = await subject.handshake();
    next.tell(offers[0]);
    await next.expect(offersEnd, ack(id1));
    next.link.lose();
    await subject.take();
    // The sender restarted: the tab remembers the content.
    const restarted = await subject.handshake("b");
    restarted.tell({...offers[0], id: id3});
    await restarted.expect(offersEnd, ack(id3));
    equal((await subject.take()).at(-1).state, "done");
  },

  async anotherDeviceIsNew() {
    const {subject, peer, offers} = await receiving();
    peer.link.lose();
    await subject.take();
    const other = await subject.handshake("a", "other-device");
    other.tell(...offers.map((offer, i) => ({...offer, id: repeatId(i + 3)})), offers[0]);
    await other.expect(offersEnd);
    equal((await subject.take()).map(({type, id, replaces}) => [type, id, replaces]), [
      ["offerReceived", id3, undefined],
      ["offerReceived", id4, undefined],
    ]);
  },

  // Declined items after a reconnect

  async declineWasLost() {
    const {subject, engine, peer, offers} = await receiving();
    peer.link.lose();
    engine.dismiss([id1]);
    await subject.expect(
      state(id1, "available", "interrupted"), state(id2, "available", "interrupted"), state(id1, "dismissed"),
    );
    const next = await subject.handshake();
    next.tell(offers[0]);
    await next.expect(offersEnd, decline(id1));
    await subject.expect();
    engine.pull([id1]);
    await next.expect();
  },
};

const refusalTests = {
  // Refused content

  async refusedFilesOfferedAgain() {
    const subject = new Subject({autoDownload: true});
    const {engine, clock} = subject;
    const peer = await subject.handshake();
    const offers = await Promise.all(
      ["failed", "stopped", "declined", "changed", "mate"].map((name, i) => fileOffer(i + 1, name, bytes(100))),
    );
    // Each in a pull of its own, but the last two.
    for (const offer of offers.slice(0, 3)) {
      peer.tell(offer, offersEnd);
      await clock.pass(1000);
    }
    peer.tell(...offers.slice(3));
    await clock.pass(1000);
    peer.end(1);
    engine.stop([id2]);
    engine.dismiss([id3]);
    peer.tell(fail(id4, "changed", 4));
    equal((await subject.states(id1)).at(-1), "failed:size");
    peer.link.lose();

    // Only the changed file is pulled, also when the switch is used again.
    const again = offers.map((offer, i) => ({...offer, id: repeatId(i + 6)}));
    again[4].id = repeatId("e");
    const next = await subject.handshake("b");
    next.tell(...again, offersEnd);
    await clock.pass(1000);
    await next.expect(offersEnd, pull([again[3].id, 1]));
    engine.setAutoDownload(false);
    engine.setAutoDownload(true);
    await next.expect();

    // A pull of the user ends it, whatever becomes of this one.
    const {id} = again[0];
    engine.pull([id]);
    next.tell(withdraw(id), {...offers[0], id: repeatId("f")});
    await clock.pass(1000);
    await next.expect(pull([id, 2]), pull([repeatId("f"), 3]));
  },

  async endOfTheSessionIsARefusal() {
    const {subject, engine, offers} = await receiving();
    engine.setAutoDownload(true);
    engine.end();
    const peer = await subject.handshake();
    peer.tell(offersEnd); // the items are gone
    await peer.expect(offersEnd);
    peer.tell({...offers[0], id: id3});
    await subject.clock.pass(1000);
    await peer.expect();
  },

  async oldestRefusalsAreForgotten() {
    const most = 10_000;
    const subject = new Subject();
    const peer = await subject.handshake();
    const offer = await fileOffer(1, "a", bytes(1));
    const ids = Array.from({length: most + 1}, (_, i) => (i + 1).toString(16).padStart(32, "0"));
    peer.tell(...ids.map((id) => ({...offer, id, name: id})), offersEnd);
    await settle();
    subject.engine.dismiss(ids);
    await settle();
    subject.engine.setAutoDownload(true);
    peer.tell({...offer, id: repeatId("a"), name: ids[0]}, {...offer, id: repeatId("b"), name: ids[1]});
    await subject.clock.pass(1000);
    const messages = (await peer.take()).filter(({type}) => type === "pull");
    equal(messages, [pull([repeatId("a"), 1])]);
  },

  // A stopped id that is gone at offersEnd is forgotten, its content is not.
  async stoppedItemThatIsGone() {
    const {subject, engine, peer, offers} = await receiving();
    engine.stop([id1]);
    peer.link.lose();
    engine.setAutoDownload(true);
    const next = await subject.handshake("b");
    next.tell({...offers[0], id: id3}, offersEnd);
    await subject.clock.pass(1000);
    await next.expect(offersEnd);
    engine.pull([id3]);
    next.tell(withdraw(id3));
    await next.take();
    next.tell(offers[0]);
    await subject.clock.pass(1000);
    await next.expect(pull([id1, 2]));
  },
};

export const tests = {...linkTests, ...handshakeTests, ...offerTests, ...receivedTests, ...refusalTests};
