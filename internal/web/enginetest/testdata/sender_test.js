import {equal} from "../harness/assert.js";
import {settle} from "./memLink.js";
import {brokenFile, bytes, equalBytes, file, KiB, MiB, repeatId, sha256, Subject} from "./scriptPeer.js";

// Each read of a Blob takes milliseconds on a loaded computer.
export const timeout = 60_000;

const mostContent = 64 * KiB - 4;
// Frames that fill the window to the last byte.
const exactFrames = 64 * KiB + 4;

// An engine with an open link that has offered these files. The peer has taken
// the offers.
async function offering(...files) {
  const subject = new Subject();
  const peer = await subject.handshake();
  const ids = await subject.add(...files);
  await peer.take();
  return {subject, peer, engine: subject.engine, ids};
}

const total = (streams) => streams.reduce((sum, {content}) => sum + content.length, 0);

// Checks that streams are these whole files, in this order.
function equalStreams(streams, ...wanted) {
  equal(streams.map(({stream, ended}) => [stream, ended]), wanted.map(([stream]) => [stream, true]));
  streams.forEach(({content}, i) => equalBytes(content, wanted[i][1]));
}

const fail = (id, reason, stream) => ({type: "fail", id, reason, stream});
const withdraw = (id) => ({type: "withdraw", id});

export const tests = {
  // Offers of chosen files, File offers

  async offersInOrder() {
    const subject = new Subject();
    const {engine} = subject;
    const data = bytes(100_000);
    const addedId = engine.addFiles([
      {file: file("a.jpg", data, 1234), name: "photos/a.jpg"},
      {file: file("b.jpg", new Uint8Array(0)), name: "photos/trip/b.jpg"},
    ]);
    const text = engine.addText("hi\u0007");
    const events = await subject.take();
    const [a, b, c] = events.map(({id}) => id);
    equal(events, [
      {type: "ownItem", id: a, addedId, kind: "file", name: "photos/a.jpg", size: 100_000},
      {type: "ownItem", id: b, addedId, kind: "file", name: "photos/trip/b.jpg", size: 0},
      {type: "ownItem", id: c, addedId: text, kind: "text", text: "hi"},
    ]);
    const peer = await subject.handshake();
    const head = await sha256(data.slice(0, 64 * KiB));
    const empty = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855";
    await peer.expect(
      {type: "offer", kind: "file", id: a, name: "photos/a.jpg", size: 100_000, mtime: 1234, head},
      {type: "offer", kind: "file", id: b, name: "photos/trip/b.jpg", size: 0, mtime: 1000, head: empty},
      {type: "offer", kind: "text", id: c, text: "hi"},
      {type: "offersEnd"},
    );
    await subject.expect();
  },

  async largeFileIsOfferedByItsFirstBytes() {
    const head = bytes(64 * KiB);
    const {peer, subject} = await offering();
    // Any other read would fail.
    const large = {size: 10 * 2 ** 30, lastModified: 5, name: "large", slice: brokenFile("", head, 64 * KiB, "Error").slice};
    await subject.add(large);
    const [offer] = await peer.take();
    equal([offer.size, offer.head], [10 * 2 ** 30, await sha256(head)]);
  },

  async unreadableFileIsAProblem() {
    const {subject, engine, peer} = await offering();
    const good = file("good", bytes(5));
    const addedId = engine.addFiles([
      {file: brokenFile("bad", bytes(5), 0, "NotFoundError"), name: "x/bad"},
      {file: good, name: "x/good"},
    ]);
    const events = await subject.take();
    equal(events[0], {type: "addedProblem", addedId, path: "x/bad", reason: "read"});
    equal(events.slice(1).map(({type, name}) => [type, name]), [["ownItem", "x/good"]]);
    equal((await peer.take()).map(({name}) => name), ["x/good"]);
  },

  async pausesOffersWithAFullControlChannel() {
    const subject = new Subject();
    for (let i = 0; i < 80; i++) subject.engine.addText("x".repeat(16 << 10));
    await settle();
    const peer = await subject.handshake();
    await peer.take();
    const {clock, engine} = subject;
    peer.link.lose();
    const next = subject.connect((p) => p.engineEnd.control.hold());
    next.hello("b");
    await settle();
    const {buffered} = next.engineEnd.control;
    equal(buffered > MiB && buffered < MiB + 20 * KiB, true);
    next.engineEnd.control.release();
    await settle();
    engine.addText("last");
    await clock.pass(20);
    const messages = await next.take();
    equal(messages.length, 1 + 80 + 2);
    equal(messages.slice(-2).map(({type, text}) => text ?? type), ["offersEnd", "last"]);
  },

  // Own names that are too long

  async longNamesAreNotOffered() {
    const {subject, engine, peer} = await offering();
    const long = "ü".repeat(512) + "x";
    const files = ["ok", long, "ü".repeat(512), ""].map((name) => ({file: file("f", bytes(1)), name}));
    const addedId = engine.addFiles(files);
    const events = await subject.take();
    equal(events.filter(({type}) => type === "addedProblem"), [
      {type: "addedProblem", addedId, path: long, reason: "name"},
      {type: "addedProblem", addedId, path: "", reason: "name"},
    ]);
    equal((await peer.take()).map(({name}) => name), ["ok", "ü".repeat(512)]);
    engine.addFiles([{file: file("f", bytes(1)), name: "a\ud800b"}]);
    equal((await peer.take()).map(({name}) => name), ["a\ufffdb"]);
  },

  // Text items

  async textIsDelivered() {
    const {subject, engine, peer} = await offering();
    const addedId = engine.addText("https://example.com");
    const [{id}] = await subject.take();
    await peer.expect({type: "offer", kind: "text", id, text: "https://example.com"});
    peer.pull(id, 0, 1);
    await subject.expect();
    peer.tell({type: "ack", id});
    await subject.expect({type: "ownState", id, addedId, state: "delivered"});
    equal(await peer.takeStreams(), []);
  },

  async textTooLongIsRefused() {
    const {subject, engine, peer} = await offering();
    equal([engine.addText("x".repeat(20_000)), engine.addText(""), engine.addText("\u0000")], [null, null, null]);
    await subject.expect();
    await peer.expect();
    equal(typeof engine.addText("é".repeat(8 << 10)), "string");
  },

  // Pull, Resume point, Data frames

  async nothingIsSentWithoutAPull() {
    const {peer} = await offering(file("a", bytes(10)));
    equal(await peer.takeStreams(), []);
  },

  async pulledItem() {
    const data = bytes(150_000);
    const {subject, peer, ids: [id]} = await offering(file("a", data));
    peer.pull(id, 0, 7);
    equal(await subject.states(id), ["queued", "sending", "sent"]);
    equal(peer.frames.map(({content}) => content.length), [mostContent, mostContent, 150_000 - 2 * mostContent, 0]);
    equalStreams(await peer.takeStreams(), [7, data]);
    peer.tell({type: "ack", id});
    equal(await subject.states(id), ["delivered"]);
    await peer.expect();
  },

  async pullOfADeliveredItem() {
    const {subject, peer, ids: [id]} = await offering(file("a", bytes(10)));
    for (const stream of [1, 2]) {
      peer.pull(id, 0, stream);
      equalStreams(await peer.takeStreams(), [stream, bytes(10)]);
      peer.tell({type: "ack", id});
      equal(await subject.states(id), ["queued", "sending", "sent", "delivered"]);
      await peer.expect();
    }
  },

  // What the peer has acknowledged stays delivered when a later pull of it ends
  // without an ack, and a returned peer does not get it again.
  async secondPullEndsEarly() {
    const ends = {
      stopped: (peer, id) => peer.tell({type: "stop", id}),
      failed: (peer, id) => peer.tell(fail(id, "space", 2)),
      failedWithoutAStream: (peer, id) => peer.tell({type: "fail", id, reason: "inUse"}),
      declined: (peer, id) => peer.tell({type: "decline", id}),
      linkLost: (peer) => peer.link.lose(),
      sessionEnded: (peer) => peer.tell({type: "bye"}),
    };
    for (const [name, end] of Object.entries(ends)) {
      const {subject, peer, ids: [id]} = await offering(file("a", bytes(10)));
      peer.pull(id, 0, 1);
      await settle();
      peer.tell({type: "ack", id});
      await settle();
      peer.pull(id, 0, 2);
      await subject.take();
      end(peer, id);
      equal([name, await subject.states(id)], [name, ["delivered"]]);
      peer.link.lose();
      const returned = await subject.handshake();
      await returned.expect({type: "offersEnd"});
      await subject.expect();
      returned.link.lose();
      const restarted = await subject.handshake("b");
      equal((await restarted.take()).map(({type}) => type), ["offer", "offersEnd"]);
      equal(await subject.states(id), ["offered"]);
      restarted.pull(id, 0, 1);
      restarted.tell({type: "stop", id});
      equal((await subject.states(id)).at(-1), "offered");
    }
  },

  async secondPullStoppedThenAcknowledged() {
    const {subject, peer, ids: [id]} = await offering(file("a", bytes(10)));
    peer.tell({type: "ack", id});
    await subject.take();
    peer.pull(id, 0, 1);
    await subject.take();
    peer.tell({type: "stop", id}, {type: "stop", id});
    equal(await subject.states(id), ["delivered"]);
    await peer.takeStreams();
    peer.pull(id, 0, 2);
    equalStreams(await peer.takeStreams(), [2, bytes(10)]);
    peer.tell({type: "ack", id});
    equal(await subject.states(id), ["queued", "sending", "sent", "delivered"]);
    // Without a pull, nothing changes what the peer has.
    peer.tell({type: "fail", id, reason: "space"}, {type: "decline", id}, {type: "ack", id});
    await subject.expect();
  },

  async secondPullFailsAtTheSender() {
    const good = file("a", bytes(10));
    let isBroken = false;
    const source = {name: "a", size: 10, lastModified: 1, slice(from, to) {
      if (isBroken) throw new Error("broken");
      return good.slice(from, to);
    }};
    const {subject, peer, ids: [id]} = await offering(source);
    peer.tell({type: "ack", id});
    await subject.take();
    peer.pull(id, 0, 1);
    await subject.take();
    peer.pull(id, 0, 2);
    await peer.expect(fail(id, "protocol", 2));
    equal(await subject.states(id), ["delivered"]);
    isBroken = true;
    peer.pull(id, 0, 3);
    await peer.expect(fail(id, "read", 3));
    equal(await subject.states(id), ["queued", "sending", "delivered"]);
  },

  async firstPullStopped() {
    const {subject, peer, ids: [id]} = await offering(file("a", bytes(10)));
    peer.pull(id, 0, 1);
    await subject.take();
    peer.tell({type: "stop", id});
    equal(await subject.states(id), ["offered"]);
    peer.link.lose();
    const returned = await subject.handshake();
    equal((await returned.take()).map(({type}) => type), ["offer", "offersEnd"]);
  },

  async pullFromAnOffset() {
    const data = bytes(100_000);
    const {peer, ids: [a, b]} = await offering(file("a", data), file("empty", bytes(0)));
    peer.pull(a, 70_000, 4);
    peer.pull(b, 0, 5);
    equalStreams(await peer.takeStreams(), [4, data.subarray(70_000)], [5, bytes(0)]);
    peer.tell({type: "stop", id: a});
    peer.pull(a, 100_000, 6);
    equal((await peer.takeStreams()), [{stream: 6, content: new Uint8Array(0), ended: true}]);
  },

  async pullOfAWithdrawnItem() {
    const {subject, engine, peer, ids: [id]} = await offering(file("a", bytes(10)));
    peer.engineEnd.control.hold();
    engine.remove([id]);
    peer.pull(id, 0, 1);
    await settle();
    peer.engineEnd.control.release();
    await peer.expect(withdraw(id));
    equal(await peer.takeStreams(), []);
    equal((await subject.take()).map(({type}) => type), ["ownItemRemoved"]);
  },

  async pullAgainstTheProtocol() {
    const {subject, peer, ids: [a, b]} = await offering(file("a", bytes(10)), file("b", bytes(10)));
    peer.pull(a, 11, 3);
    await peer.expect(fail(a, "protocol", 3));
    equal(await subject.states(a), ["failed:protocol"]);
    peer.pull(b, 0, 3);
    await peer.expect(fail(b, "protocol", 3));
    // An unknown item uses up its number too.
    peer.pull(repeatId(1), 0, 9);
    peer.pull(b, 0, 8);
    await peer.expect(fail(b, "protocol", 8));
    equal(await peer.takeStreams(), []);
    peer.pull(b, 0, 10);
    equalStreams(await peer.takeStreams(), [10, bytes(10)]);
    peer.pull(b, 0, 11);
    await peer.expect(fail(b, "protocol", 11));
  },

  // Order of sending

  async pullOrder() {
    const [a, b, c] = [bytes(200_000, 1), bytes(200_000, 2), bytes(200_000, 3)];
    const {peer, ids} = await offering(file("a", a), file("b", b), file("c", c));
    peer.pullAll(ids[1], ids[0], ids[2]);
    equalStreams(await peer.takeStreams(), [1, b], [2, a], [3, c]);
  },

  async manySmallFilesWithoutARoundTripEach() {
    const files = Array.from({length: 1000}, (_, i) => file(`${i}`, bytes(KiB, i)));
    const {subject, peer, ids} = await offering(...files);
    for (const end of [peer.link, peer.engineEnd]) end.control.delay = end.data.delay = 25;
    peer.pullAll(...ids);
    await subject.clock.pass(50);
    const streams = await peer.takeStreams();
    equal([streams.length, total(streams)], [1000, 1000 * KiB]);
  },

  // Send window

  async windowOverAllStreams() {
    const {peer, ids} = await offering(...Array.from({length: 10}, (_, i) => file(`${i}`, bytes(2 * MiB, i))));
    peer.pullAll(...ids);
    const first = total(await peer.takeStreams());
    equal(first <= 8 * MiB && first > 8 * MiB - 64 * KiB, true);
    // Neither an ack nor a credit against the protocol frees it.
    peer.tell({type: "ack", id: ids[0]}, {type: "credit", bytes: 20 * MiB});
    equal(await peer.takeStreams(), []);
    peer.tell({type: "credit", bytes: 3 * MiB}, {type: "credit", bytes: MiB});
    const all = first + total(await peer.takeStreams());
    equal(all <= 11 * MiB && all > 11 * MiB - 64 * KiB, true);
  },

  async stopWithAFullWindow() {
    const {subject, peer, ids: [a, b]} = await offering(file("a", bytes(9 * MiB)), file("b", bytes(10)));
    peer.engineEnd.frameSize = exactFrames;
    peer.pullAll(a, b);
    equal(total(await peer.takeStreams()), 8 * MiB);
    peer.tell({type: "stop", id: a});
    equal(await peer.takeStreams(), []);
    equal(await subject.states(a), ["queued", "sending", "offered"]);
    peer.tell({type: "credit", bytes: 8 * MiB});
    equalStreams(await peer.takeStreams(), [2, bytes(10)]);
  },

  async nextItemWaitsForACredit() {
    for (const end of ["withdraw", "fail"]) {
      const first = end === "fail" ? brokenFile("a", bytes(8 * MiB + 1), 8 * MiB, "Error") : file("a", bytes(8 * MiB + 1));
      const {engine, peer, ids: [a, b]} = await offering(first, file("b", bytes(10)));
      peer.engineEnd.frameSize = exactFrames;
      peer.pullAll(a, b);
      if (end === "withdraw") {
        await settle();
        engine.remove([a]);
      }
      await peer.expect(end === "fail" ? fail(a, "read", 1) : withdraw(a));
      const streams = await peer.takeStreams();
      equal(streams.map(({stream, content, ended}) => [stream, content.length, ended]), [[1, 8 * MiB, false]]);
      peer.tell({type: "credit", bytes: 9});
      equal(await peer.takeStreams(), []);
      peer.tell({type: "credit", bytes: 10});
      equalStreams(await peer.takeStreams(), [2, bytes(10)]);
    }
  },

  // A peer that pulls and stops items again and again, without a credit.
  async pullsAndStopsWithoutACredit() {
    const {subject, peer, ids: [one, two, big]} = await offering(
      file("one", bytes(1)), file("two", bytes(2)), file("big", bytes(16 * MiB)),
    );
    const rounds = 100;
    let stream = 0;
    async function churn() {
      for (let i = 0; i < rounds; i++) {
        peer.pull(one, 0, ++stream);
        peer.pull(two, 0, ++stream);
        await settle();
        peer.tell({type: "stop", id: two}, {type: "stop", id: one});
        await settle();
      }
    }
    // The lists of the sender are not visible: watch what is put into them.
    const {push} = Array.prototype;
    const {add} = Set.prototype;
    let mostRanges = 0;
    let mostQueued = 0;
    Array.prototype.push = function watched(...values) {
      const length = push.apply(this, values);
      if (values[0]?.stream?.own) mostRanges = Math.max(mostRanges, length);
      return length;
    };
    Set.prototype.add = function watched(value) {
      add.call(this, value);
      if (value?.own) mostQueued = Math.max(mostQueued, this.size);
      return this;
    };
    try {
      await churn(); // each one is sent
      equal(total(await peer.takeStreams()), 3 * rounds);
      peer.pull(big, 0, ++stream); // fills the window
      await churn();
    } finally {
      Array.prototype.push = push;
      Set.prototype.add = add;
    }
    equal([mostRanges > 0 && mostRanges <= 4, mostQueued], [true, 2]);
    // The count still fits.
    await subject.clock.pass(100);
    await subject.take();
    peer.tell({type: "credit", bytes: 3 * rounds + 1000});
    await subject.clock.pass(100);
    await subject.expect({type: "progress", id: big, own: true, bytes: 1000, size: 16 * MiB});
  },

  // Memory while sending

  async littleIsReadAhead() {
    const data = bytes(6 * MiB);
    let read = 0;
    const counted = {
      name: "a",
      size: data.length,
      lastModified: 0,
      slice(from, to) {
        read = to;
        return new Blob([data.subarray(from, to)]);
      },
    };
    const {peer, ids: [id]} = await offering(counted);
    peer.engineEnd.data.hold();
    peer.pull(id, 0, 1);
    await settle();
    equal(read > MiB && read <= 4 * MiB, true);
    peer.engineEnd.data.release();
    equalStreams(await peer.takeStreams(), [1, data]);
  },

  async fourFramesForEachRead() {
    // Six frames with content and the end: a read of four and a shorter one.
    const data = bytes(5 * mostContent + 1001);
    const {arrayBuffer} = Blob.prototype;
    const sent = [];
    const reads = [];
    for (const framesPerRead of [1, 4]) {
      const {peer, ids: [id]} = await offering(file("a", data));
      const frames = [];
      const sendFrame = peer.engineEnd.sendFrame.bind(peer.engineEnd);
      peer.engineEnd.sendFrame = (frame) => {
        frames.push(new Uint8Array(frame).slice());
        sendFrame(frame);
      };
      peer.engineEnd.framesPerRead = framesPerRead;
      let count = 0;
      Blob.prototype.arrayBuffer = function counted() {
        count++;
        return arrayBuffer.call(this);
      };
      try {
        peer.pull(id, 0, 7);
        equalStreams(await peer.takeStreams(), [7, data]);
      } finally {
        Blob.prototype.arrayBuffer = arrayBuffer;
      }
      sent.push(frames);
      reads.push(count);
    }
    const [one, four] = sent;
    equal(reads, [6, 2]);
    equal([one.length, four.length], [7, 7]);
    one.forEach((frame, i) => equalBytes(four[i], frame));
  },

  // Progress of a sent item

  async progressFollowsTheCredit() {
    const {subject, peer, ids: [a, b]} = await offering(file("a", bytes(3 * MiB)), file("b", bytes(5 * MiB)));
    peer.pull(a, 0, 1);
    peer.pull(b, MiB, 2);
    await subject.take();
    peer.tell({type: "credit", bytes: 2 * MiB});
    await settle();
    peer.tell({type: "credit", bytes: 4 * MiB});
    await subject.expect();
    await subject.clock.pass(100);
    await subject.expect(
      {type: "progress", id: a, own: true, bytes: 3 * MiB, size: 3 * MiB},
      {type: "progress", id: b, own: true, bytes: 2 * MiB, size: 5 * MiB},
    );
    peer.tell({type: "credit", bytes: 5 * MiB}, {type: "ack", id: b});
    await subject.clock.pass(1000);
    equal(await subject.states(b), ["delivered"]);
    equal((await subject.take()).length, 0);
  },

  // Withdrawing an offer

  async withdrawnBeforeAPull() {
    const {subject, engine, peer, ids: [a, b]} = await offering(file("a", bytes(1)), file("b", bytes(1)));
    engine.remove([a]);
    await peer.expect(withdraw(a));
    peer.tell({type: "ack", id: a}, {type: "ack", id: b});
    const events = await subject.take();
    equal(events.map(({type, id}) => [type, id]), [["ownItemRemoved", a], ["ownState", b]]);
    engine.remove([b]);
    await peer.expect(withdraw(b));
  },

  // The peer learns of every removed item that was offered on its link, whatever
  // became of it.
  async removedAfterItWasOffered() {
    const answers = {
      sent: () => [],
      delivered: (id) => [{type: "ack", id}],
      declined: (id) => [{type: "decline", id}],
      "failed:space": (id) => [fail(id, "space", 1)],
    };
    for (const [state, answer] of Object.entries(answers)) {
      const {subject, engine, peer, ids: [id]} = await offering(file("a", bytes(10)));
      peer.pull(id, 0, 1);
      equalStreams(await peer.takeStreams(), [1, bytes(10)]);
      peer.tell(...answer(id));
      equal((await subject.states(id)).at(-1), state);
      engine.remove([id]);
      await peer.expect(withdraw(id));
      equal((await subject.take()).map(({type}) => type), ["ownItemRemoved"]);
      peer.pull(id, 0, 2);
      await peer.expect();
      equal(await peer.takeStreams(), []);
      await subject.expect();
    }
  },

  // A returned peer does not get the answered items again, so it learns nothing
  // of their end. A restarted one gets them.
  async removedItemThatThisLinkDidNotOffer() {
    const {subject, engine, peer, ids: [a, b, c]} = await offering(...["a", "b", "c"].map((name) => file(name, bytes(1))));
    peer.tell({type: "ack", id: a}, {type: "decline", id: b}, {type: "ack", id: c});
    await settle();
    peer.link.lose();
    const returned = await subject.handshake();
    await returned.expect({type: "offersEnd"});
    engine.remove([a, b]);
    await returned.expect();
    returned.link.lose();
    const restarted = await subject.handshake("b");
    equal((await restarted.take()).map(({type, id}) => id ?? type), [c, "offersEnd"]);
    restarted.tell({type: "ack", id: c});
    await settle();
    engine.remove([c]);
    await restarted.expect(withdraw(c));
  },

  async withdrawnDuringTheTransfer() {
    const {engine, peer, ids: [a, b]} = await offering(file("a", bytes(9 * MiB)), file("b", bytes(9)));
    peer.engineEnd.frameSize = exactFrames;
    peer.pullAll(a, b);
    equal(total(await peer.takeStreams()), 8 * MiB);
    engine.remove([a]);
    await peer.expect(withdraw(a));
    peer.tell({type: "credit", bytes: 8 * MiB});
    equalStreams(await peer.takeStreams(), [2, bytes(9)]);
  },

  async removeEverythingThatWasAdded() {
    const {subject, engine, peer} = await offering();
    const files = ["f/a", "f/b"].map((name) => ({file: file("x", bytes(1)), name}));
    const addedId = engine.addFiles(files);
    const ids = (await subject.take()).map(({id}) => id);
    await peer.take();
    engine.remove([addedId]);
    await peer.expect(...ids.map(withdraw));
    equal((await subject.take()).map(({type}) => type), ["ownItemRemoved", "ownItemRemoved"]);
    // Also while the files are still read.
    engine.remove([engine.addFiles(files), engine.addText("x")]);
    await subject.expect();
    await peer.expect();
  },

  // Failure of an item, Stream of a failure

  async unreadableSource() {
    const {subject, peer, ids: [a, b]} = await offering(brokenFile("a", bytes(200_000), 100_000, "Error"), file("b", bytes(9)));
    // The head is read with the first 64 KiB, the second frame fails.
    peer.pullAll(a, b);
    await peer.expect(fail(a, "read", 1));
    const [first, second] = await peer.takeStreams();
    equal([first.ended, first.content.length], [false, mostContent]);
    equalStreams([second], [2, bytes(9)]);
    equal(await subject.states(a), ["queued", "sending", "failed:read"]);
    peer.pull(a, 0, 3);
    equal(await subject.states(a), ["queued", "sending", "failed:read"]);
  },

  async failureAtTheReceiver() {
    const {subject, peer, ids: [a, b]} = await offering(file("a", bytes(9 * MiB)), file("b", bytes(9)));
    peer.pull(a, 0, 1);
    await subject.take();
    peer.tell(fail(a, "space", 2));
    await subject.expect();
    peer.tell(fail(a, "space", 1));
    equal(await subject.states(a), ["failed:space"]);
    peer.tell({type: "fail", id: b, reason: "diskOnFire"});
    equal(await subject.states(b), ["failed:unknown"]);
  },

  // A returned peer repeats its fail, which can be lost with the link.
  async failureIsRepeated() {
    const {subject, peer, ids: [a]} = await offering(file("a", bytes(9)));
    peer.tell({type: "fail", id: a, reason: "space"});
    equal(await subject.states(a), ["failed:space"]);
    peer.link.lose();
    const next = await subject.handshake();
    await next.take();
    next.tell({type: "fail", id: a, reason: "space"});
    await subject.expect();
    next.tell({type: "fail", id: a, reason: "inUse"});
    equal(await subject.states(a), ["failed:inUse"]);
    next.pull(a, 0, 1);
    await subject.take();
    next.tell({type: "stop", id: a}, {type: "fail", id: a, reason: "inUse"});
    equal((await subject.states(a)).at(-1), "failed:inUse");
    await next.expect();
  },

  async stopAndDecline() {
    const {subject, peer, ids: [a, b]} = await offering(file("a", bytes(9 * MiB)), file("b", bytes(9)));
    peer.pull(a, 0, 1);
    await subject.take();
    peer.tell({type: "stop", id: a}, {type: "stop", id: a}, {type: "decline", id: b});
    equal((await subject.take()).map(({id, state}) => [id, state]), [[a, "offered"], [b, "declined"]]);
    peer.pull(a, 9 * MiB - 1, 2);
    await peer.takeStreams();
    peer.tell({type: "decline", id: a});
    equal((await subject.states(a)).at(-1), "declined");
    await peer.expect();
  },

  // Chosen file changed

  async changedFile() {
    const short = file("short", bytes(100_000));
    const changes = {
      edited: brokenFile("a", bytes(100_000), 65_536, "NotReadableError"),
      gone: brokenFile("a", bytes(100_000), 65_536, "NotFoundError"),
      short: {name: "a", size: 200_000, lastModified: 1, slice: (from, to) => short.slice(from, to)},
    };
    for (const changed of Object.values(changes)) {
      const {subject, peer, ids: [id]} = await offering(changed);
      peer.pull(id, 0, 1);
      await peer.expect(fail(id, "changed", 1), withdraw(id));
      equal(await subject.states(id), ["queued", "sending", "failed:changed"]);
      equal((await peer.takeStreams()).filter(({ended}) => ended), []);
      peer.pull(id, 0, 2);
      await peer.expect();
      // Another peer does not get it.
      peer.link.lose();
      const next = await subject.handshake("b", "other-device");
      await next.expect({type: "offersEnd"});
      await subject.expect();
    }
  },

  async changedFileThatWasDelivered() {
    for (const name of ["NotReadableError", "NotFoundError"]) {
      const good = file("a", bytes(10));
      let isBroken = false;
      const source = {name: "a", size: 10, lastModified: 1, slice(from, to) {
        if (isBroken) throw new DOMException("broken", name);
        return good.slice(from, to);
      }};
      const {subject, engine, peer, ids: [id]} = await offering(source);
      peer.pull(id, 0, 1);
      await peer.takeStreams();
      peer.tell({type: "ack", id});
      equal((await subject.states(id)).at(-1), "delivered");
      isBroken = true;
      peer.pull(id, 0, 2);
      await peer.expect(fail(id, "changed", 2), withdraw(id));
      equal(await subject.states(id), ["queued", "sending", "failed:changed"]);
      equal(await peer.takeStreams(), []);
      // The peer knows already that it is gone.
      engine.remove([id]);
      await peer.expect();
    }
  },

  // The end of a link while the sender waits for the window or the link

  async lostLinkWhileSending() {
    for (const hold of [false, true]) {
      const data = bytes(9 * MiB);
      const {subject, peer, ids: [id]} = await offering(file("a", data));
      if (hold) peer.engineEnd.data.hold();
      peer.pull(id, 0, 1);
      await settle();
      peer.link.lose();
      equal(await subject.states(id), ["queued", "sending", "offered"]);
      const next = await subject.handshake();
      equal((await next.take()).map(({type}) => type), ["offer", "offersEnd"]);
      next.pull(id, 5 * MiB, 1);
      equalStreams(await next.takeStreams(), [1, data.subarray(5 * MiB)]);
    }
  },
};
