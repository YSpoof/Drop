import {equal} from "../harness/assert.js";
import {createClock, memLinks, settle} from "./memLink.js";
import {
  bytes, contentOf, equalBytes, file, fileOffer, KiB, MiB, peerDevice, repeatId, Subject, textOffer,
} from "./scriptPeer.js";

// Each read of a Blob takes milliseconds on a loaded computer.
export const timeout = 60_000;

const id1 = repeatId(1);
const id2 = repeatId(2);
const id3 = repeatId(3);
const id4 = repeatId(4);

const offersEnd = {type: "offersEnd"};
const ack = (id) => ({type: "ack", id});
const pull = (...items) => ({type: "pull", items: items.map(([id, offset, stream]) => ({id, offset, stream}))});
const state = (id, name, reason) => ({type: "receivedState", id, state: name, ...(reason && {reason})});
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

// An engine with a download of 3 MiB that stops after 1 MiB, when the link is
// lost, and a second one that has only been pulled.
async function interrupted(lose = true) {
  const subject = new Subject();
  const peer = await subject.handshake();
  const data = bytes(3 * MiB);
  const offers = [await fileOffer(1, "a", data), await fileOffer(2, "b", bytes(9))];
  await subject.offerAndPull(peer, ...offers);
  peer.send(1, data.subarray(0, MiB));
  equal(await subject.states(id1), ["receiving"]);
  if (lose) {
    peer.link.lose();
    equal(await subject.take(), [state(id1, "interrupted"), state(id2, "interrupted")]);
  }
  return {subject, engine: subject.engine, store: subject.store, peer, offers, data};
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
    peer.tell(ack(ids[0]), {type: "decline", id: ids[1]}, {type: "fail", id: ids[2], reason: "space"});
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
      {type: "offerRemoved", id: id1},
      {type: "offerRemoved", id: id2},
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
  // Interrupted items

  async downloadContinues() {
    const {subject, engine, store, offers, data} = await interrupted();
    // The user can do nothing wrong in the meantime.
    engine.pull([id1]);
    await subject.expect();
    const peer = await subject.handshake();
    peer.tell(...offers, offersEnd);
    await peer.expect(offersEnd, pull([id1, MiB, 1]), pull([id2, 0, 2]));
    await subject.expect(state(id1, "pulled"), state(id2, "pulled"), offersEnd);
    peer.send(1, data.subarray(MiB));
    peer.end(1);
    equal((await peer.take()).at(-1), ack(id1));
    equalBytes(store.finished(id1), data);
  },

  // Interrupted items, Item in the place of an earlier one

  async senderRestarted() {
    const {subject, offers} = await interrupted();
    const peer = await subject.handshake("b");
    peer.tell({...offers[0], id: id3}, offersEnd);
    await peer.expect(offersEnd, pull([id3, MiB, 1]));
    await subject.expect(
      {type: "offerReceived", id: id3, kind: "file", name: "a", size: 3 * MiB, held: MiB, replaces: id1},
      state(id3, "pulled"),
      // Interrupted items that are gone
      {type: "offerRemoved", id: id2},
      offersEnd,
    );
  },

  async sameContentTwice() {
    const subject = new Subject();
    const peer = await subject.handshake();
    const offer = await fileOffer(1, "a", bytes(100));
    await subject.offerAndPull(peer, offer, {...offer, id: id2});
    peer.send(1, bytes(30));
    peer.send(2, bytes(20));
    await subject.take();
    peer.link.lose();
    await subject.take();
    const next = await subject.handshake("b");
    next.tell({...offer, id: id3}, {...offer, id: id4}, offersEnd);
    const pulls = (await next.take()).flatMap(({items = []}) => items);
    equal(pulls.map(({id, offset}) => [id, offset]).toSorted(), [[id3, 30], [id4, 20]]);
    const replaced = (await subject.take()).filter(({type}) => type === "offerReceived").map((event) => event.replaces);
    equal(replaced, [id1, id2]);
  },

  async stoppedWhileOffline() {
    const {subject, engine, offers} = await interrupted();
    engine.setAutoDownload(true);
    engine.stop([id1]);
    await subject.expect(state(id1, "available"));
    const peer = await subject.handshake();
    peer.tell(...offers, offersEnd);
    await peer.expect(offersEnd, pull([id2, 0, 1]));
    equal((await subject.states(id1)), []);
    engine.pull([id1]);
    await peer.expect(pull([id1, MiB, 2]));
  },

  // Interrupted items that are gone

  async deletedWhileOffline() {
    const {subject, store, offers} = await interrupted();
    // Another device does not decide about them.
    const other = await subject.handshake("a", "other-device");
    other.tell(offersEnd);
    await subject.expect(offersEnd);
    other.link.lose();
    const peer = await subject.handshake();
    peer.tell(offers[1]);
    await subject.expect(state(id2, "pulled"));
    peer.tell(offersEnd);
    await subject.expect({type: "offerRemoved", id: id1}, offersEnd);
    equal(store.files[0].durable, MiB);
  },

  async failedFileThatIsGone() {
    const {subject, peer, store} = await interrupted(false);
    peer.tell({type: "fail", id: id1, reason: "read", stream: 1});
    equal(await subject.states(id1), ["failed:read"]);
    peer.link.lose();
    await subject.take();
    // Another device does not decide about it.
    const other = await subject.handshake("a", "other-device");
    other.tell(offersEnd);
    await subject.expect(offersEnd);
    other.link.lose();
    const next = await subject.handshake();
    await subject.expect();
    next.tell(offersEnd);
    await subject.expect({type: "offerRemoved", id: id1}, {type: "offerRemoved", id: id2}, offersEnd);
    equal(store.files[0].durable, MiB);
  },

  async failedFileOfARestartedSender() {
    const {subject, peer, offers} = await interrupted(false);
    peer.tell({type: "fail", id: id1, reason: "read", stream: 1}, {type: "withdraw", id: id2});
    await settle();
    peer.link.lose();
    await subject.take();
    const next = await subject.handshake("b");
    next.tell({...offers[0], id: id3}, offersEnd);
    await subject.expect(
      {type: "offerReceived", id: id3, kind: "file", name: "a", size: 3 * MiB, held: MiB},
      {type: "offerRemoved", id: id1},
      offersEnd,
    );
  },

  // The item is judged when its final step has ended.
  async finalStepEndsAfterOffersEnd() {
    for (const reason of [undefined, "write"]) {
      const {subject, peer, store} = await interrupted(false);
      store.hold("finish");
      store.failures.set("b", {finish: reason});
      peer.send(2, bytes(9));
      peer.end(2);
      await settle();
      peer.link.lose();
      await subject.take();
      const next = await subject.handshake();
      next.tell(offersEnd);
      await subject.expect();
      store.release("finish");
      const gone = (id) => ({type: "offerRemoved", id});
      const events = reason ? [state(id2, "failed", reason), gone(id1), gone(id2)] : [state(id2, "done"), gone(id1)];
      await subject.expect(...events, offersEnd);
    }
  },

  // Received items at the end of a session, Joined again after the end

  async reconnectingGivenUp() {
    const {subject, engine, offers} = await interrupted();
    engine.end();
    const ended = [state(id1, "failed", "sessionEnded"), state(id2, "failed", "sessionEnded")];
    await subject.expect(...ended);
    engine.end();
    await subject.expect();
    const peer = await subject.handshake();
    peer.tell(...offers);
    await peer.expect(offersEnd, pull([id1, MiB, 1]), pull([id2, 0, 2]));
  },

  async ownEnd() {
    for (const byPeer of [false, true]) {
      const {subject, engine, peer} = await interrupted(false);
      peer.tell(await fileOffer(3, "c", bytes(1)));
      await subject.take();
      if (byPeer) peer.tell({type: "bye"});
      else engine.end(true);
      await subject.expect(state(id1, "failed", "sessionEnded"), state(id2, "failed", "sessionEnded"));
    }
  },

  // Items already stored

  async lostAcknowledgement() {
    const {subject, peer, offers} = await interrupted(false);
    peer.send(2, bytes(9));
    peer.end(2);
    await settle();
    peer.link.lose();
    await subject.take();
    const next = await subject.handshake();
    next.tell(offers[1]);
    await next.expect(offersEnd, ack(id2));
    await subject.expect();
    next.link.lose();
    // The sender restarted: the content is still held.
    const restarted = await subject.handshake("b");
    restarted.tell({...offers[1], id: id3});
    await restarted.expect(offersEnd, ack(id3));
    await subject.expect();
    // It is not held any more, so it is a new offer.
    subject.store.files = [];
    restarted.link.lose();
    const last = await subject.handshake("c");
    last.tell({...offers[1], id: id4});
    await last.expect(offersEnd);
    equal((await subject.take()).map(({type, held}) => [type, held]), [["offerReceived", 0]]);
  },

  async anotherDeviceIsNew() {
    const {subject, offers} = await interrupted();
    const other = await subject.handshake("a", "other-device");
    other.tell(...offers.map((offer, i) => ({...offer, id: repeatId(i + 3)})), offers[0]);
    await other.expect(offersEnd);
    equal((await subject.take()).map(({type, id, held}) => [type, id, held]), [
      ["offerReceived", id3, 0],
      ["offerReceived", id4, 0],
    ]);
  },

  // Declined items after a reconnect

  async declineWasLost() {
    const {subject, engine, offers, store} = await interrupted();
    engine.dismiss([id1]);
    await subject.expect(state(id1, "dismissed"));
    equal(store.files.map(({content}) => content.name), ["b"]);
    const peer = await subject.handshake();
    peer.tell(offers[0]);
    await peer.expect(offersEnd, {type: "decline", id: id1});
    await subject.expect();
    engine.pull([id1]);
    await peer.expect();
  },

  // Receiver without its earlier state

  async receiverRestarted() {
    const {store, offers} = await interrupted();
    const subject = new Subject({store});
    const peer = await subject.handshake();
    peer.tell(offers[0]);
    await subject.expect({type: "offerReceived", id: id1, kind: "file", name: "a", size: 3 * MiB, held: MiB});
    subject.engine.pull([id1]);
    await peer.expect(offersEnd, pull([id1, MiB, 1]));
  },

  // Pull without a link

  async pulledWhileReconnecting() {
    const subject = new Subject();
    const peer = await subject.handshake();
    const offers = [await fileOffer(1, "a", bytes(9)), await fileOffer(2, "b", bytes(9)), await fileOffer(3, "c", bytes(9))];
    peer.tell(...offers);
    await settle();
    subject.engine.pull([id2]);
    await settle();
    peer.tell({type: "fail", id: id2, reason: "read", stream: 1});
    await settle();
    peer.link.lose();
    await subject.take();
    subject.engine.pull([id1, id2]);
    await subject.expect(state(id1, "pulled"), state(id2, "pulled"));
    const other = await subject.handshake("a", "other-device");
    other.tell(...offers.map((offer, i) => ({...offer, id: repeatId(i + 5)})), offersEnd);
    await other.expect(offersEnd);
    other.link.lose();
    await subject.take();
    const next = await subject.handshake();
    next.tell(...offers.slice(0, 1), offersEnd);
    await next.expect(offersEnd, pull([id1, 0, 1]));
    equal((await subject.take()).filter(({type}) => type === "offerRemoved").at(-1), {type: "offerRemoved", id: id2});
  },

  // Item in the place of an earlier one

  async fileFinishedBeforeAReload() {
    const subject = new Subject();
    const {engine, store} = subject;
    const offer = await fileOffer(1, "a?", bytes(9));
    store.put(contentOf(offer), bytes(9));
    engine.addFinished([{id: id2, content: contentOf(offer)}]);
    await subject.expect(
      {type: "offerReceived", id: id2, kind: "file", name: "a_", size: 9, held: 9},
      state(id2, "done"),
    );
    const peer = await subject.handshake();
    peer.tell(offer);
    await peer.expect(offersEnd, ack(id1));
    await subject.expect(
      {type: "offerReceived", id: id1, kind: "file", name: "a_", size: 9, held: 9, replaces: id2},
      state(id1, "done"),
    );
  },
};

const refusalTests = {
  // Refused content

  async failedFileOfferedAgain() {
    const subject = new Subject({autoDownload: true});
    const {engine, store} = subject;
    const peer = await subject.handshake();
    const names = ["failed", "stopped", "declined", "changed"];
    const offers = await Promise.all(names.map((name, i) => fileOffer(i + 1, name, bytes(100))));
    store.failures.set("failed", {at: 0, reason: "space"});
    peer.tell(...offers);
    await settle();
    peer.send(1, bytes(100));
    engine.stop([id2]);
    engine.dismiss([id3]);
    peer.tell({type: "fail", id: id4, reason: "changed", stream: 4});
    equal((await subject.states(id1)).at(-1), "failed:space");
    peer.link.lose();

    // Only the changed file is pulled, also when the switch is used again.
    const again = offers.map((offer, i) => ({...offer, id: repeatId(i + 5)}));
    const next = await subject.handshake("b");
    next.tell(...again, offersEnd);
    await next.expect(offersEnd, pull([again[3].id, 0, 1]));
    engine.setAutoDownload(false);
    engine.setAutoDownload(true);
    await next.expect();

    // A pull of the user ends it.
    engine.pull(again.slice(0, 3).map(({id}) => id));
    equal((await next.take()).flatMap(({items}) => items).length, 3);
    next.link.lose();
    const last = await subject.handshake("c");
    engine.stop(again.slice(3).map(({id}) => id));
    last.tell(...offers.map((offer, i) => ({...offer, id: repeatId("abcd"[i])})), offersEnd);
    const pulled = (await last.take()).flatMap(({items = []}) => items.map(({id}) => id[0]));
    equal(pulled, ["a", "b", "c"]);
  },

  async endOfTheSessionIsNoRefusal() {
    const {subject, engine, offers} = await interrupted();
    engine.setAutoDownload(true);
    engine.end();
    const peer = await subject.handshake();
    peer.tell(offersEnd); // the items are gone, and so is their pull
    await peer.expect(offersEnd);
    peer.tell({...offers[0], id: id3});
    await peer.expect(pull([id3, MiB, 1]));
  },

  async oldestRefusalsAreForgotten() {
    const most = 10_000;
    const subject = new Subject();
    const peer = await subject.handshake();
    const offer = await fileOffer(1, "a", bytes(1));
    const ids = Array.from({length: most + 1}, (_, i) => (i + 1).toString(16).padStart(32, "0"));
    peer.tell(...ids.map((id) => ({...offer, id, name: id})));
    await settle();
    subject.engine.dismiss(ids);
    await settle();
    subject.engine.setAutoDownload(true);
    peer.tell({...offer, id: repeatId("a"), name: ids[0]}, {...offer, id: repeatId("b"), name: ids[1]});
    const messages = (await peer.take()).filter(({type}) => type === "pull");
    equal(messages, [pull([repeatId("a"), 0, 1])]);
  },

  // A stopped id that is gone at offersEnd is forgotten, its content is not.
  async stoppedItemThatIsGone() {
    const {subject, engine, peer, offers} = await interrupted(false);
    engine.stop([id1]);
    peer.link.lose();
    engine.setAutoDownload(true);
    const next = await subject.handshake("b");
    next.tell({...offers[0], id: id3}, offersEnd);
    await next.expect(offersEnd);
    engine.pull([id3]);
    next.tell({type: "withdraw", id: id3});
    await next.take();
    next.tell(offers[0]);
    equal((await next.take()).flatMap(({items = []}) => items.map(({id}) => id)), [id1]);
  },
};

export const tests = {...linkTests, ...handshakeTests, ...offerTests, ...receivedTests, ...refusalTests};
