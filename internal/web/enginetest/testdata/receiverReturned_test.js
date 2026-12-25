// The receiver with a peer that has returned or restarted, and with content that
// is held from before: for another item, or from an earlier page.

import {equal} from "../harness/assert.js";
import {settle} from "./memLink.js";
import {bytes, contentOf, equalBytes, fileOffer, repeatId, Subject} from "./scriptPeer.js";

// Each read of a Blob takes milliseconds on a loaded computer.
export const timeout = 60_000;

// An engine with an open link. The peer has taken offersEnd.
async function receiving() {
  const subject = new Subject();
  const peer = await subject.handshake();
  await peer.expect({type: "offersEnd"});
  return {subject, peer, engine: subject.engine, store: subject.store};
}

const fail = (id, reason, stream) => ({type: "fail", id, reason, ...(stream && {stream})});
const ack = (id) => ({type: "ack", id});
const pull = (...items) => ({type: "pull", items: items.map(([id, offset, stream]) => ({id, offset, stream}))});
const state = (id, name, reason) => ({type: "receivedState", id, state: name, ...(reason && {reason})});

const id1 = repeatId(1);
const id2 = repeatId(2);
const id3 = repeatId(3);

export const tests = {
  // Finishing an item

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
};
