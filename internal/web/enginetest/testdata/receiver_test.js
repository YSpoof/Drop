import {equal} from "../harness/assert.js";
import {settle} from "./memLink.js";
import {
  bytes, contentOf, equalBytes, file, fileOffer, KiB, MiB, repeatId, Subject, textOffer,
} from "./scriptPeer.js";

// Each read of a Blob takes milliseconds on a loaded computer.
export const timeout = 60_000;

// An engine with an open link. The peer has taken offersEnd.
async function receiving(config) {
  const subject = new Subject(config);
  const peer = await subject.handshake();
  await peer.expect({type: "offersEnd"});
  return {subject, peer, engine: subject.engine, store: subject.store};
}

const fail = (id, reason, stream) => ({type: "fail", id, reason, ...(stream && {stream})});
const ack = (id) => ({type: "ack", id});
const credit = (count) => ({type: "credit", bytes: count});
const pull = (...items) => ({type: "pull", items: items.map(([id, offset, stream]) => ({id, offset, stream}))});
const state = (id, name, reason) => ({type: "receivedState", id, state: name, ...(reason && {reason})});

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

// Identifiers and offers of many files.
const numbered = (count) => Array.from({length: count}, (_, i) => (i + 256).toString(16).padStart(32, "0"));
const numberedOffer = async (id, i, data) => ({...(await fileOffer(1, `${i}`, data)), id});

export const tests = {
  // Offers

  async offerIsShown() {
    const {subject, peer} = await receiving();
    const offer = await fileOffer(1, "notes/what?.txt", bytes(10));
    peer.tell(offer, offer, {type: "offersEnd"});
    await subject.expect(
      {type: "offerReceived", id: id1, kind: "file", name: "notes/what_.txt", size: 10, held: 0},
      {type: "offersEnd"},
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

  async offersKeepTheirOrder() {
    const {subject, peer, store} = await receiving();
    const offers = [await fileOffer(1, "a", bytes(5)), textOffer(2, "b"), await fileOffer(3, "c", bytes(5))];
    store.hold("find");
    peer.tell(...offers, {type: "offersEnd"});
    await subject.expect();
    store.release("find");
    const events = await subject.take();
    equal(events.map(({type, id}) => id ?? type), [id1, id2, id2, id3, "offersEnd"]);
  },

  async withdrawnDuringTheLookup() {
    const {subject, engine, peer, store} = await receiving({autoDownload: true});
    store.hold("find");
    peer.tell(await fileOffer(1, "a", bytes(5)), {type: "withdraw", id: id1});
    await settle();
    store.release("find");
    equal((await subject.take()).at(-1), {type: "offerRemoved", id: id1});
    engine.pull([id1]);
    await subject.expect();
    equal(store.files, []);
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
    const {subject, engine, peer, store} = await receiving();
    const data = bytes(100_000);
    peer.tell(await fileOffer(1, "a", data));
    await subject.take();
    engine.pull([id1, id1, id2]);
    await subject.expect(state(id1, "pulled"));
    await peer.expect(pull([id1, 0, 1]));
    store.hold("finish");
    peer.send(1, data);
    peer.end(1);
    await subject.expect(state(id1, "receiving"));
    equal((await peer.take()).filter(({type}) => type !== "credit"), []);
    equal(store.finished(id1), undefined);
    store.release("finish");
    await subject.expect(state(id1, "done"));
    await peer.expect(ack(id1));
    equalBytes(store.finished(id1), data);
  },

  async emptyFile() {
    const {subject, peer} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(0)));
    peer.end(1);
    await peer.expect(ack(id1));
    await subject.expect(state(id1, "done"));
  },

  async missingBytes() {
    const {subject, peer, store} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(1000)));
    peer.send(1, bytes(900));
    peer.end(1);
    await peer.expect(credit(900), fail(id1, "size", 1));
    equal(await subject.states(id1), ["receiving", "failed:size"]);
    equal(store.files, []);
  },

  // Size limit of a received item

  async tooManyBytes() {
    const {subject, peer, store} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(1000)));
    peer.send(1, bytes(1200), 600);
    equal(lastCredit(await peer.take()), 1200);
    equal(await subject.states(id1), ["receiving", "failed:size"]);
    equal(store.files, []);
  },

  async framesAfterTheEnd() {
    const {subject, peer, store} = await receiving();
    store.hold("write");
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(10)));
    peer.send(1, bytes(10));
    peer.end(1);
    peer.send(1, bytes(7));
    peer.end(1);
    await settle();
    store.release("write");
    const messages = await peer.take();
    equal(messages.filter(({type}) => type !== "credit"), [ack(id1)]);
    equalBytes(store.finished(id1), bytes(10));
  },

  // Stream numbers

  async sameItemTwice() {
    const {subject, engine, peer} = await receiving();
    const offers = await Promise.all([1, 2, 3].map((n) => fileOffer(n, `${n}`, bytes(9))));
    await subject.offerAndPull(peer, ...offers);
    engine.stop([id3]);
    engine.pull([id3]);
    await peer.expect({type: "stop", id: id3}, pull([id3, 0, 4]));
    equal(await subject.states(id3), ["available", "pulled"]);
    // A new link starts again.
    peer.link.lose();
    const next = await subject.handshake();
    next.tell(offers[1]);
    await next.expect({type: "offersEnd"}, pull([id2, 0, 1]));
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
    const {subject, engine, peer, store} = await receiving();
    const [a, b] = [bytes(100_000, 1), bytes(50_000, 2)];
    await subject.offerAndPull(peer, await fileOffer(1, "a", a), await fileOffer(2, "b", b));
    peer.send(1, a.subarray(0, 1000));
    await settle();
    engine.stop([id1]);
    peer.send(1, a.subarray(1000));
    peer.send(2, b);
    peer.end(2);
    equal(lastCredit(await peer.take()), 150_000);
    equalBytes(store.finished(id2), b);
    equal(store.files.map(({stored}) => stored), [1000, 50_000]);
  },

  async unknownStream() {
    const {peer} = await receiving();
    peer.send(77, bytes(1000));
    await peer.expect(credit(1000));
    peer.link.sendFrame(new Uint8Array(3));
    await peer.expect();
  },

  // Credit

  async creditOfAResumedItem() {
    const {subject, peer, store} = await receiving();
    const offer = await fileOffer(1, "a", bytes(5_000_000 + 3 * MiB));
    store.put(contentOf(offer), bytes(5_000_000));
    equal(await subject.offerAndPull(peer, offer), [{id: id1, offset: 5_000_000, stream: 1}]);
    store.hold("write");
    peer.send(1, bytes(2 * MiB));
    await settle();
    const {length} = store.files;
    store.release("write");
    const credits = (await peer.take()).map((message) => message.bytes);
    equal([length, credits], [1, [MiB, 2 * MiB]]);
  },

  async creditOfTwoItems() {
    const {subject, engine, peer} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(300)), await fileOffer(2, "b", bytes(300)));
    engine.stop([id2]);
    peer.send(1, bytes(300));
    peer.send(2, bytes(200));
    equal(lastCredit(await peer.take()), 500);
  },

  async nothingIsCreditedBeforeItIsStored() {
    const {subject, engine, peer, store} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(4 * MiB)));
    store.hold("write");
    peer.send(1, bytes(4 * MiB));
    await peer.expect();
    engine.stop([id1]);
    await peer.expect({type: "stop", id: id1});
    store.release("write");
    equal(lastCredit(await peer.take()), 4 * MiB);
  },

  // Window overrun

  async senderIgnoresTheWindow() {
    const {subject, peer, store} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(20 * MiB)));
    store.hold("write");
    peer.send(1, bytes(20 * MiB));
    // What is dropped counts, but no more than the step at a time.
    const early = await peer.take();
    equal(early.filter(({type}) => type !== "credit"), [fail(id1, "protocol", 1)]);
    equal(lastCredit(early), 12 * MiB);
    equal(store.mostWaiting, 8 * MiB);
    equal(await subject.states(id1), ["receiving", "failed:protocol"]);
    store.release("write");
    equal(lastCredit(await peer.take()), 20 * MiB);
  },

  // Finishing an item

  async nothingCancelsTheFinalStep() {
    const {subject, engine, peer, store} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(9)));
    store.hold("finish");
    peer.send(1, bytes(9));
    peer.end(1);
    await settle();
    engine.stop([id1]);
    engine.dismiss([id1]);
    peer.tell({type: "withdraw", id: id1}, fail(id1, "read", 1));
    equal(await subject.states(id1), ["receiving"]);
    store.release("finish");
    equal(await subject.states(id1), ["done"]);
    await peer.expect(credit(9), ack(id1));
  },

  async linkLostDuringTheFinalStep() {
    for (const reason of [undefined, "write"]) {
      const {subject, peer, store} = await receiving();
      const offer = await fileOffer(1, "a", bytes(9));
      await subject.offerAndPull(peer, offer);
      store.hold("finish");
      store.failures.set("a", {finish: reason});
      peer.send(1, bytes(9));
      peer.end(1);
      await settle();
      peer.link.lose();
      const next = await subject.handshake();
      next.tell(offer);
      await next.expect({type: "offersEnd"});
      store.release("finish");
      await next.expect(reason ? fail(id1, "write") : ack(id1));
      equal(await subject.states(id1), ["receiving", reason ? "failed:write" : "done"]);
      equal(store.files.length, 1);
    }
  },

  async senderRestartsDuringTheFinalStep() {
    const {subject, peer, store} = await receiving();
    const offer = await fileOffer(1, "a", bytes(9));
    await subject.offerAndPull(peer, offer);
    store.hold("finish");
    peer.send(1, bytes(9));
    peer.end(1);
    await settle();
    peer.link.lose();
    const next = await subject.handshake("b");
    next.tell({...offer, id: id2});
    await next.expect({type: "offersEnd"});
    store.release("finish");
    await next.expect(ack(id2));
    equal((await subject.take()).filter(({type}) => type === "offerReceived"), []);
  },

  async finalStepOfAWithdrawnItemFails() {
    const {subject, peer, store} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(9)));
    store.hold("finish");
    store.failures.set("a", {finish: "write"});
    peer.send(1, bytes(9));
    peer.end(1);
    await subject.take();
    peer.tell({type: "withdraw", id: id1});
    store.release("finish");
    await subject.expect({type: "offerRemoved", id: id1});
    equal(store.files, []);
  },

  // Stop by the receiver, Resume point

  async stopAndContinue() {
    const {subject, engine, peer, store} = await receiving();
    const data = bytes(3 * MiB);
    await subject.offerAndPull(peer, await fileOffer(1, "a", data));
    peer.send(1, data.subarray(0, MiB));
    await peer.take();
    engine.stop([id1]);
    engine.stop([id1]);
    engine.pull([id1]);
    await peer.expect({type: "stop", id: id1}, pull([id1, MiB, 2]));
    equal(await subject.states(id1), ["receiving", "available", "pulled"]);
    peer.send(2, data.subarray(MiB));
    peer.end(2);
    equal((await peer.take()).at(-1), ack(id1));
    equalBytes(store.finished(id1), data);
  },

  async stopBeforeThePull() {
    const {subject, engine, peer, store} = await receiving();
    peer.tell(await fileOffer(1, "a", bytes(9)), await fileOffer(2, "b", bytes(9)));
    await subject.take();
    store.hold("open");
    engine.pull([id1, id2]);
    await settle();
    engine.stop([id1]);
    store.release("open");
    await peer.expect(pull([id2, 0, 1]));
    equal(store.files.filter(({open}) => open === id1), []);
  },

  async changedFirstBytes() {
    const {subject, peer, store} = await receiving();
    const old = await fileOffer(1, "a", bytes(100, 1));
    store.put(contentOf(old), bytes(50, 1));
    equal(await subject.offerAndPull(peer, await fileOffer(2, "a", bytes(100, 2))), [{id: id2, offset: 0, stream: 1}]);
    peer.tell(old);
    const [offered] = await subject.take();
    equal(offered.held, 50);
  },

  async allBytesHeld() {
    const {subject, peer, store} = await receiving();
    const offer = await fileOffer(1, "a", bytes(100));
    Object.assign(store.put(contentOf(offer), bytes(100)), {done: false});
    equal(await subject.offerAndPull(peer, offer), [{id: id1, offset: 100, stream: 1}]);
    peer.end(1);
    await peer.expect(ack(id1));
  },

  // The store has to wait for another page

  async lockedItemIsPulledLater() {
    const {subject, engine, peer, store} = await receiving();
    peer.tell(await fileOffer(1, "a", bytes(9)), await fileOffer(2, "b", bytes(9)), await fileOffer(3, "c", bytes(9)));
    await subject.take();
    store.locked.add("a");
    store.locked.add("c");
    engine.pull([id1, id2, id3]);
    await peer.expect(pull([id2, 0, 1]));
    store.locked.delete("a");
    await subject.clock.pass(250);
    await peer.expect(pull([id1, 0, 2]));
    await subject.clock.pass(9750);
    await peer.expect(fail(id3, "inUse"));
    equal((await subject.states(id3)), ["pulled", "failed:inUse"]);
  },

  // Declining an offer, Dismissing a finished item

  async dismiss() {
    const {subject, engine, peer, store} = await receiving();
    peer.tell(await fileOffer(1, "a", bytes(MiB)), await fileOffer(2, "b", bytes(9)));
    await subject.take();
    engine.dismiss([id2, id2]);
    await peer.expect({type: "decline", id: id2});
    await subject.expect(state(id2, "dismissed"));
    engine.pull([id2, id1]);
    peer.send(1, bytes(KiB));
    await settle();
    engine.dismiss([id1]);
    await peer.expect(pull([id1, 0, 1]), credit(KiB), {type: "decline", id: id1});
    equal(await subject.states(id1), ["pulled", "receiving", "dismissed"]);
    await settle();
    equal(store.files, []);
  },

  async dismissAFinishedItem() {
    const {subject, engine, peer, store} = await receiving();
    const offer = await fileOffer(1, "a", bytes(9));
    await subject.offerAndPull(peer, offer);
    peer.send(1, bytes(9));
    peer.end(1);
    await peer.take();
    engine.dismiss([id1]);
    equal(await subject.states(id1), ["receiving", "done", "dismissed"]);
    equal(store.files, []);
    await peer.expect();
    peer.link.lose();
    const next = await subject.handshake();
    next.tell(offer);
    await next.expect({type: "offersEnd"}, ack(id1));
    await subject.expect();
  },

  // Failure of an item, Stream of a failure

  async fullStore() {
    const {subject, engine, peer, store} = await receiving();
    const data = bytes(3 * 64 * KiB);
    store.failures.set("a", {at: 64 * KiB, reason: "space"});
    await subject.offerAndPull(peer, await fileOffer(1, "a", data), await fileOffer(2, "b", bytes(9)));
    peer.send(1, data);
    peer.end(1);
    peer.send(2, bytes(9));
    peer.end(2);
    const messages = await peer.take();
    equal(messages.filter(({type}) => type !== "credit"), [fail(id1, "space", 1), ack(id2)]);
    equal(lastCredit(messages), data.length + 9);
    equal(await subject.states(id1), ["receiving", "failed:space"]);
    store.failures.clear();
    engine.pull([id1]);
    await peer.expect(pull([id1, 64 * KiB, 3]));
  },

  // The end has arrived before the store answers: the final step has the error.
  async fullStoreDuringTheFinalStep() {
    const {subject, engine, peer, store} = await receiving();
    store.failures.set("a", {at: 64 * KiB, reason: "space"});
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(192 * KiB)));
    store.hold("write");
    peer.send(1, bytes(192 * KiB));
    peer.end(1);
    await settle();
    store.release("write");
    const messages = await peer.take();
    equal(messages.filter(({type}) => type !== "credit"), [fail(id1, "space", 1)]);
    equal(lastCredit(messages), 192 * KiB);
    equal(await subject.states(id1), ["receiving", "failed:space"]);
    engine.pull([id1]);
    await peer.expect(pull([id1, 64 * KiB, 2]));
  },

  async refusedBeforeThePull() {
    const {subject, engine, peer, store} = await receiving();
    peer.tell(await fileOffer(1, "a", bytes(9)));
    await subject.take();
    store.open = () => Promise.reject(Object.assign(new Error("full"), {reason: "space"}));
    engine.pull([id1]);
    await peer.expect(fail(id1, "space"));
    store.open = () => Promise.reject(new Error("unknown"));
    engine.pull([id1]);
    await peer.expect(fail(id1, "write"));
    equal(await subject.states(id1), ["pulled", "failed:space", "pulled", "failed:write"]);
  },

  async failureAtTheSender() {
    const {subject, engine, peer} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(9)));
    engine.stop([id1]);
    engine.pull([id1]);
    peer.tell(fail(id1, "read", 1), fail(id1, "read"), fail(id2, "read", 2));
    equal(await subject.states(id1), ["available", "pulled"]);
    peer.tell(fail(id1, "diskOnFire", 2));
    equal(await subject.states(id1), ["failed:unknown"]);
  },

  // Failure repeated to a returned peer

  async failureOfAnEarlierLink() {
    const data = bytes(9);
    const offer = await fileOffer(1, "a", data);
    const full = {at: 0, reason: "space"};
    const failures = [
      [[full], "space", [fail(id1, "space")]],
      // The peer knows its own failures, also one after a failure of this side.
      [["read"], "read", []],
      [[full, "read"], "read", []],
    ];
    for (const [steps, reason, repeated] of failures) {
      const {subject, engine, peer: first, store} = await receiving();
      let peer = first;
      peer.tell(offer);
      await settle();
      for (const [i, step] of steps.entries()) {
        engine.pull([id1]);
        await settle();
        if (step === full) {
          store.failures.set("a", full);
          peer.send(i + 1, data);
        } else {
          peer.tell(fail(id1, step, i + 1));
        }
        await settle();
        store.failures.clear();
      }
      equal((await subject.states(id1)).at(-1), `failed:${reason}`);
      for (let i = 0; i < 2; i++) {
        peer.link.lose();
        peer = await subject.handshake();
        peer.tell(offer, offer, {type: "offersEnd"});
        await peer.expect({type: "offersEnd"}, ...repeated);
        await subject.expect({type: "offersEnd"});
      }
      // The user can still pull it, and a success ends the failure.
      engine.pull([id1]);
      await peer.expect(pull([id1, 0, 1]));
      peer.send(1, data);
      peer.end(1);
      equal(await subject.states(id1), ["pulled", "receiving", "done"]);
    }
  },

  async endOfTheSessionIsNotRepeated() {
    const {subject, engine, peer} = await receiving();
    const offer = await fileOffer(1, "a", bytes(9));
    await subject.offerAndPull(peer, offer);
    engine.end();
    equal(await subject.states(id1), ["failed:sessionEnded"]);
    const next = await subject.handshake();
    next.tell(offer);
    await next.expect({type: "offersEnd"}, pull([id1, 0, 1]));
  },

  // Withdrawing an offer

  async withdrawnItems() {
    const {subject, peer, store} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(100)), await fileOffer(2, "b", bytes(9)));
    peer.tell(await fileOffer(3, "c", bytes(9)));
    peer.send(1, bytes(50));
    await subject.take();
    peer.tell({type: "withdraw", id: id1}, {type: "withdraw", id: id3});
    await subject.expect({type: "offerRemoved", id: id1}, {type: "offerRemoved", id: id3});
    equal(store.files.map(({content}) => content.name), ["b"]);
    peer.send(1, bytes(50));
    peer.send(2, bytes(9));
    peer.end(2);
    const messages = await peer.take();
    equal([lastCredit(messages), messages.at(-1)], [109, ack(id2)]);
    peer.tell({type: "withdraw", id: id2});
    equal(await subject.states(id2), ["receiving", "done"]);
  },

  // Automatic download

  async automaticDownload() {
    const {subject, engine, peer} = await receiving({autoDownload: true});
    const offers = await Promise.all([1, 2, 3].map((n) => fileOffer(n, `${n}`, bytes(9))));
    peer.tell(...offers);
    const pulled = (await peer.take()).flatMap(({items}) => items);
    equal(pulled.map(({id, stream}) => [id, stream]), [[id1, 1], [id2, 2], [id3, 3]]);
    peer.tell(fail(id1, "read", 1));
    await settle();
    engine.stop([id2]);
    await peer.expect({type: "stop", id: id2});
    engine.setAutoDownload(true);
    await peer.expect();
    // Not by itself on the next link either.
    peer.link.lose();
    const next = await subject.handshake();
    next.tell(...offers);
    await next.expect({type: "offersEnd"}, pull([id3, 0, 1]));
  },

  async automaticDownloadSwitchedOn() {
    const {engine, peer} = await receiving();
    peer.tell(await fileOffer(1, "1", bytes(9)), await fileOffer(2, "2", bytes(9)));
    await peer.expect();
    engine.setAutoDownload(true);
    await peer.expect(pull([id1, 0, 1], [id2, 0, 2]));
    engine.setAutoDownload(false);
    peer.tell(await fileOffer(3, "3", bytes(9)));
    await peer.expect();
  },

  // Files the browser already holds

  async heldFiles() {
    const {subject, engine, peer, store} = await receiving();
    const [a, b] = [await fileOffer(1, "a", bytes(9)), await fileOffer(2, "b", bytes(9))];
    store.put(contentOf(a), bytes(9));
    peer.tell(a, b);
    await subject.expect(
      {type: "offerReceived", id: id1, kind: "file", name: "a", size: 9, held: 9},
      state(id1, "done"),
      {type: "offerReceived", id: id2, kind: "file", name: "b", size: 9, held: 0},
    );
    await peer.expect(ack(id1));
    // Finished by another page between the offer and the pull.
    store.put(contentOf(b), bytes(9));
    engine.pull([id2]);
    await peer.expect(ack(id2));
    equal(await subject.states(id2), ["pulled", "done"]);
    // The copy of a dismissed file is gone.
    engine.dismiss([id1]);
    await settle();
    equal(store.files.map(({content}) => content.name), ["b"]);
    peer.tell({...a, id: id3});
    equal((await subject.take()).at(-1).held, 0);
  },

  // The copy belongs only to the item that the user sees, so it goes with it.

  async dismissAfterTheSenderRestarted() {
    const {subject, engine, peer, store} = await receiving();
    const offer = await fileOffer(1, "a", bytes(9));
    await subject.offerAndPull(peer, offer);
    peer.send(1, bytes(9));
    peer.end(1);
    await settle();
    peer.link.lose();
    // The link ends during the lookup of the first restarted sender.
    const lost = await subject.handshake("b");
    store.hold("find");
    lost.tell({...offer, id: id2});
    await settle();
    lost.link.lose();
    await settle();
    store.release("find");
    const next = await subject.handshake("c");
    next.tell({...offer, id: id3});
    await next.expect({type: "offersEnd"}, ack(id3));
    equalBytes(store.finished(id1), bytes(9));
    equal([store.finished(id2), store.finished(id3)], [undefined, undefined]);
    engine.dismiss([id1]);
    await settle();
    equal(store.files, []);
  },

  async dismissAfterAnEarlierRun() {
    const subject = new Subject();
    const {engine, store} = subject;
    const offer = await fileOffer(1, "a", bytes(9));
    store.put(contentOf(offer), bytes(9)).owners.add(id2);
    engine.addFinished([{id: id2, content: contentOf(offer)}]);
    const peer = await subject.handshake();
    peer.tell(offer);
    await peer.expect({type: "offersEnd"}, ack(id1));
    equalBytes(store.finished(id1), bytes(9));
    engine.dismiss([id1]);
    await settle();
    equal(store.files, []);
  },

  // A finished file of a page that is gone must not get lost with the link.
  async foundWithoutTheLink() {
    const {subject, engine, peer, store} = await receiving();
    const offer = await fileOffer(1, "a", bytes(9));
    store.put(contentOf(offer), bytes(9));
    store.hold("find");
    peer.tell(offer);
    await settle();
    peer.link.lose();
    await settle();
    store.release("find");
    equal(await subject.states(id1), ["done"]);
    const next = await subject.handshake();
    next.tell(offer);
    await next.expect({type: "offersEnd"}, ack(id1));
    engine.dismiss([id1]);
    await settle();
    equal(store.files, []);
  },

  // Two items have the same content, and the first one leaves. What is held stays
  // for the second one.
  async heldBytesOfASecondItem() {
    const leave = {
      dismissed: ({engine}) => engine.dismiss([id1]),
      withdrawn: ({peer}) => peer.tell({type: "withdraw", id: id1}),
      async beforeItsPull({engine, store}) {
        store.hold("open");
        engine.pull([id1]);
        engine.dismiss([id1]);
        await settle();
        store.release("open");
      },
      async afterItsPull({engine, peer}) {
        engine.pull([id1]);
        await peer.take();
        engine.dismiss([id1]);
      },
    };
    for (const run of Object.values(leave)) {
      const all = await receiving();
      const {subject, engine, peer, store} = all;
      const data = bytes(1000);
      const offer = await fileOffer(1, "a", data);
      await subject.offerAndPull(peer, offer);
      peer.send(1, data.subarray(0, 400));
      await settle();
      peer.tell(fail(id1, "read", 1));
      await peer.take();
      equal(await subject.offerAndPull(peer, {...offer, id: id2}), [{id: id2, offset: 400, stream: 2}]);
      peer.send(2, data.subarray(400, 600));
      await settle();
      engine.stop([id2]);
      await run(all);
      await peer.take();
      engine.pull([id2]);
      const [{items: [{offset}]}] = await peer.take();
      equal(offset, 600);
      engine.dismiss([id2]); // the last one
      await settle();
      equal(store.files, []);
    }
  },

  // An open item with a file of its own takes only this one with it.
  async ownBytesOfAnOpenItem() {
    const {subject, engine, peer, store} = await receiving();
    const offer = await fileOffer(1, "a", bytes(1000));
    await subject.offerAndPull(peer, offer, {...offer, id: id2});
    peer.send(1, bytes(300));
    peer.send(2, bytes(500));
    await settle();
    engine.stop([id2]);
    engine.dismiss([id1]);
    await settle();
    equal(store.files.map(({stored}) => stored), [500]);
  },

  // Limits against a peer, and with a slow store

  async smallFilesWithASlowStore() {
    const {subject, peer, store} = await receiving();
    const count = 100;
    const offers = await Promise.all(numbered(count).map((id, i) => numberedOffer(id, i, bytes(10))));
    await subject.offerAndPull(peer, ...offers);
    store.hold("write");
    for (let i = 1; i <= count; i++) {
      peer.send(i, bytes(10));
      peer.end(i);
    }
    await settle();
    store.release("write");
    equal((await peer.take()).filter(({type}) => type === "ack").length, count);
    equal(store.mostOpen, 1);
  },

  async stopAfterTheEnd() {
    const {subject, engine, peer, store} = await receiving();
    await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(9)));
    store.hold("write");
    peer.send(1, bytes(9));
    peer.end(1);
    await settle();
    engine.stop([id1]);
    store.release("write");
    await peer.expect(credit(9), ack(id1));
    equal(await subject.states(id1), ["receiving", "done"]);
  },

  async smallFramesWithASlowStore() {
    const {subject, peer, store} = await receiving();
    const size = 100_000;
    const small = 16 * KiB;
    const data = bytes(size);
    await subject.offerAndPull(peer, await fileOffer(1, "a", data));
    store.hold("write");
    peer.send(1, data.subarray(0, 5000), 1);
    peer.send(1, data.subarray(5000, 5000 + small), small); // behind the small ones
    peer.send(1, data.subarray(5000 + small), 37);
    await settle();
    equal(store.mostCalls <= size / small + 3, true);
    peer.end(1);
    await settle();
    store.release("write");
    equal(lastCredit(await peer.take()), size);
    equalBytes(store.finished(id1), data);
    equal(store.writes <= size / small + 4, true);
  },

  // What waits for a write counts in the credit however the stream ends.
  async smallFramesOfAClosedStream() {
    const ends = {
      stop: ({engine}) => engine.stop([id1]),
      withdraw: ({peer}) => peer.tell({type: "withdraw", id: id1}),
      full: ({store}) => store.failures.set("a", {at: 0, reason: "space"}),
    };
    for (const end of Object.values(ends)) {
      const all = await receiving();
      const {subject, peer, store} = all;
      await subject.offerAndPull(peer, await fileOffer(1, "a", bytes(1000)));
      store.hold("write");
      peer.send(1, bytes(500), 1);
      await settle();
      end(all);
      await settle();
      store.release("write");
      equal(lastCredit(await peer.take()), 500);
      equal(store.writes, 1);
    }
  },

  async tooManyBegunStreams() {
    const {peer, store} = await receiving({autoDownload: true});
    const most = 32;
    const ids = numbered(most + 2);
    peer.tell(...(await Promise.all(ids.map((id, i) => numberedOffer(id, i, bytes(2))))));
    await peer.take();
    for (let i = 1; i <= most + 1; i++) peer.send(i, bytes(1));
    const fails = (await peer.take()).filter(({type}) => type === "fail");
    equal(fails, [fail(ids[most], "protocol", most + 1)]);
    equal(store.mostOpen, most);
    // The end of one makes room for another.
    peer.send(1, bytes(2).subarray(1));
    peer.end(1);
    peer.send(most + 2, bytes(2));
    peer.end(most + 2);
    const messages = (await peer.take()).filter(({type}) => type !== "credit");
    equal(messages, [ack(ids[0]), ack(ids[most + 1])]);
  },

  async lookupsOfALostLinkAreSkipped() {
    const {subject, peer, store} = await receiving();
    const offers = await Promise.all(numbered(100).map((id, i) => numberedOffer(id, i, bytes(1))));
    store.hold("find");
    peer.tell(...offers);
    await settle();
    peer.link.lose();
    const next = await subject.handshake();
    next.tell(await fileOffer("a", "b", bytes(1)));
    await settle();
    store.release("find");
    equal((await subject.take()).map(({type, name}) => [type, name]), [["offerReceived", "b"]]);
    equal(store.finds, 2);
  },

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
    await subject.expect(state(id1, "interrupted"));
    const next = await subject.handshake();
    next.tell(offer);
    await next.expect({type: "offersEnd"}, pull([id1, 0, 1]));
  },

  // Progress

  async progress() {
    const {subject, peer, store} = await receiving();
    const offer = await fileOffer(1, "a", bytes(1000));
    store.put(contentOf(offer), bytes(300));
    await subject.offerAndPull(peer, offer);
    peer.send(1, bytes(200), 50);
    await subject.expect(state(id1, "receiving"));
    await subject.clock.pass(100);
    await subject.expect({type: "progress", id: id1, own: false, bytes: 500, size: 1000});
    await subject.clock.pass(1000);
    await subject.expect();
  },

  async offerWithAnOwnId() {
    const {subject, peer} = await receiving();
    const [id] = await subject.add(file("a", bytes(1)));
    peer.tell({...(await fileOffer(1, "b", bytes(1))), id});
    await subject.expect();
  },
};
