// The tests of link.js with two links in one page.
import {equal, throws} from "../harness/assert.js";
import {createLink, newLinkId} from "../js/link.js";
import {closeAll, connections, createPair, createSide, openPair, pause, retry, sendAll, until} from "./linkPair.js";

export const timeout = 30_000;

const mebibyte = 1 << 20;

const kinds = (sent) => sent.map(({type, description}) => description?.type ?? type);

// The description without the candidates that it already names.
const withoutCandidates = (data) => data.type === "description"
  ? {...data, description: {...data.description, sdp: data.description.sdp.replace(/^a=candidate.*\r\n/gm, "")}}
  : data;

const withLimit = (line) => (data) => data.type === "description"
  ? {...data, description: {...data.description, sdp: data.description.sdp.replace(/^a=max-message-size.*\r\n/m, line)}}
  : data;

// A candidate with an address where nobody answers.
const candidate = (link, port) => ({
  type: "candidate",
  link,
  candidate: {candidate: `candidate:1 1 udp 1 127.0.0.1 ${port} typ host`, sdpMid: "0", sdpMLineIndex: 0},
});

const complete = ({pc}) => until(() => pc.iceGatheringState === "complete", 15_000);

// The handler is called: Firefox does not give an event that a script dispatched
// to the handler of an attribute of a connection.
function setState({pc}, state) {
  Object.defineProperty(pc, "connectionState", {value: state, configurable: true});
  pc.onconnectionstatechange(new Event("connectionstatechange"));
}

// A connection without a link as the guest, for channels that link.js does not
// create.
async function connectBare(prepare) {
  const id = newLinkId();
  const pc = new RTCPeerConnection();
  const host = createSide("host", {
    id,
    async send(data) {
      if (data.type === "description") await pc.setRemoteDescription(data.description);
      else await pc.addIceCandidate(data.candidate);
    },
  });
  prepare(pc);
  await pc.setLocalDescription();
  await complete({pc});
  host.link.negotiate({type: "description", link: id, description: {type: "offer", sdp: pc.localDescription.sdp}});
  return {pc, host};
}

const cases = {
  linkIds() {
    const ids = new Set(Array.from({length: 100}, newLinkId));
    equal(ids.size, 100);
    equal([...ids].every((id) => /^[0-9a-f]{16}$/.test(id)), true);
  },

  async channels() {
    const {guest, host} = await openPair();
    for (const {pc, opens} of [guest, host]) {
      equal(opens, 1);
      equal(pc.channels.map(({label}) => label).sort(), ["ctrl", "data"]);
      for (const {ordered, maxRetransmits, maxPacketLifeTime, binaryType} of pc.channels) {
        equal([ordered, maxRetransmits, maxPacketLifeTime, binaryType], [true, null, null, "arraybuffer"]);
      }
    }
    equal(kinds(guest.sent)[0], "offer");
    equal(kinds(host.sent)[0], "answer");
    closeAll(guest, host);
  },

  // Neither browser blocks this port, which is reserved: nothing answers there.
  async iceServers() {
    const iceServers = [{urls: ["stun:127.0.0.1:1024"]}, {urls: ["turn:127.0.0.1:1024"], username: "u", credential: "c"}];
    const side = createSide("host", {iceServers});
    const used = side.pc.getConfiguration().iceServers;
    // Firefox leaves out a name and a credential that Chrome returns as empty.
    equal(used.map(({urls, username = "", credential = ""}) => [urls, username, credential]), [
      [["stun:127.0.0.1:1024"], "", ""],
      [["turn:127.0.0.1:1024"], "u", "c"],
    ]);
    closeAll(side);
    await throws(() => createLink({id: newLinkId(), role: "host", iceServers: [{urls: ["http://x"]}]}));
  },

  async messagesBothWays() {
    const {guest, host} = await openPair();
    equal([guest.link.frameSize, host.link.frameSize], [1 << 18, 1 << 18]);
    const texts = Array.from({length: 500}, (_, i) => `${i} ação 😀`);
    const frames = Array.from({length: 40}, (_, i) => new Uint8Array(1 + i * 1000).fill(i));
    const large = new Uint8Array(1 << 18).map((_, i) => i * 31);
    frames.push(large);
    for (const {link} of [guest, host]) {
      texts.forEach(link.sendControl);
      for (const [i, frame] of frames.entries()) {
        await link.ready();
        link.sendFrame(i % 2 ? frame : frame.buffer);
      }
    }
    for (const side of [guest, host]) {
      await until(() => side.control.length === texts.length && side.frames.length === frames.length);
      equal(side.control, texts);
      equal(side.frames.every((frame, i) => {
        const bytes = new Uint8Array(frame);
        return bytes.length === frames[i].length && bytes.every((byte, at) => byte === frames[i][at]);
      }), true);
      equal(side.link.controlBuffered(), 0);
    }
    closeAll(guest, host);
  },

  async wrongKindOfMessage() {
    const {guest, host} = await openPair();
    guest.channel("data").send("300000000");
    guest.channel("ctrl").send(new Uint8Array(8));
    guest.link.sendFrame(Uint8Array.of(1));
    guest.link.sendControl("text");
    await until(() => host.frames.length > 0 && host.control.length > 0);
    equal([host.frames, host.control], [[Uint8Array.of(1).buffer], ["text"]]);
    closeAll(guest, host);
  },

  async frameSizes() {
    for (const [line, size] of [["a=max-message-size:1000\r\n", 1000], ["", 65_536]]) {
      const {guest, host} = await openPair({pass: withLimit(line)});
      equal([guest.link.frameSize, host.link.frameSize], [size, size]);
      closeAll(guest, host);
    }
  },

  async messagesBeforeListen() {
    const {guest, host} = await openPair({host: {listen: false}});
    guest.link.sendControl("first");
    guest.link.sendControl("second");
    await pause(200);
    host.listen();
    equal(host.control, []);
    await until(() => host.control.length === 2);
    equal(host.control, ["first", "second"]);
    closeAll(guest, host);
  },

  async endBeforeListen() {
    const {guest, host} = await openPair({host: {listen: false}});
    guest.link.sendControl("last");
    guest.link.close();
    await until(() => host.ends.length > 0);
    host.listen();
    await pause(0);
    equal([host.control, host.ends], [["last"], ["lost", "end"]]);
  },

  async tooManyMessagesBeforeListen() {
    const {guest, host} = await openPair({host: {listen: false}});
    for (let i = 0; i < 65; i++) guest.link.sendControl("x");
    await until(() => host.ends.length > 0);
    equal(host.ends, ["lost"]);
    guest.link.close();
  },

  // The candidates are found while the description still waits to be sent.
  async descriptionFirst() {
    const pair = createPair({pass: withoutCandidates});
    for (const side of [pair.guest, pair.host]) side.pc.held = complete(side);
    await Promise.all([pair.guest.opened, pair.host.opened]);
    for (const [{sent, id}, type] of [[pair.guest, "offer"], [pair.host, "answer"]]) {
      equal(kinds(sent).slice(0, 2), [type, "candidate"]);
      equal(kinds(sent).slice(1).every((kind) => kind === "candidate"), true);
      equal(sent.every((data) => data.link === id), true);
      equal(sent.slice(1).every((data) => data.candidate.candidate !== ""), true);
    }
    closeAll(pair.guest, pair.host);
  },

  // All candidates of one side arrive before its description, and none of the
  // other side: the link opens only when the early ones are applied.
  async earlyCandidates() {
    for (const early of ["guest", "host"]) {
      const id = newLinkId();
      const guest = createSide("guest", {id});
      const host = createSide("host", {id});
      const pass = async (from, to) => {
        if (from.role === early) {
          await complete(from);
          equal(from.sent.length > 1, true);
          from.sent.slice(1).forEach(to.link.negotiate);
        }
        to.link.negotiate(withoutCandidates(await until(() => from.sent[0])));
      };
      await pass(guest, host);
      await pass(host, guest);
      await Promise.all([guest.opened, host.opened]);
      closeAll(guest, host);
    }
  },

  async candidateLimit() {
    const id = newLinkId();
    const guest = createSide("guest", {id});
    const host = createSide("host", {id, send: (data) => guest.link.negotiate(data)});
    await complete(guest);
    const real = guest.sent.slice(1);
    real.forEach(host.link.negotiate);
    for (let i = real.length; i < 90; i++) host.link.negotiate(candidate(id, 10_000 + i));
    await pause(50);
    equal(host.pc.candidates, 0);
    host.link.negotiate(withoutCandidates(guest.sent[0]));
    for (let i = 0; i < 100; i++) host.link.negotiate(candidate(id, 20_000 + i));
    await Promise.all([guest.opened, host.opened]);
    await pause(100);
    equal(host.pc.candidates, 100);
    closeAll(guest, host);
  },

  async foreignLink() {
    const guest = createSide("guest", {id: "00000000000000bb"});
    const host = createSide("host", {id: "00000000000000aa"});
    await complete(guest);
    guest.sent.forEach(host.link.negotiate);
    for (const data of [null, "text", {type: "somethingNew", link: host.id}, {type: "candidate"}]) {
      host.link.negotiate(data);
    }
    await pause(200);
    equal([host.sent, host.pc.signalingState, host.pc.candidates], [[], "stable", 0]);

    // The same messages under the right identifier. The second offer and an
    // answer to the host are ignored.
    const right = guest.sent.map((data) => ({...data, link: host.id}));
    for (const data of [...right, right[0]]) host.link.negotiate(data);
    host.link.negotiate({...right[0], description: {type: "answer", sdp: "v=0"}});
    for (const data of await until(() => host.sent.length > 1 && host.sent)) {
      guest.link.negotiate(data);
      guest.link.negotiate({...data, link: guest.id});
    }
    await Promise.all([guest.opened, host.opened]);
    equal(kinds(host.sent).filter((kind) => kind === "answer").length, 1);
    closeAll(guest, host);
  },

  async badDescription() {
    const host = createSide("host");
    host.link.negotiate({type: "description", link: host.id, description: {type: "offer", sdp: "nonsense"}});
    await until(() => host.ends.length > 0);
    equal(host.ends, ["lost"]);
  },

  async refusedChannel() {
    const {guest, host} = await openPair();
    // The host opens none, so its peer refuses even a right one.
    for (const [from, to] of [[guest, host], [host, guest]]) {
      const extras = ["extra", "ctrl"].map((label) => from.pc.createDataChannel(label));
      await until(() => extras.every(({readyState}) => readyState === "closed"));
      to.link.sendControl("still here");
      to.link.sendFrame(Uint8Array.of(1, 2));
      await until(() => from.control.length === 1 && from.frames.length === 1);
    }
    closeAll(guest, host);
  },

  async tooManyChannels() {
    const {guest, host} = await openPair();
    for (let i = 0; i < 8; i++) guest.pc.createDataChannel("extra");
    await until(() => host.pc.channels.length === 10);
    await pause(200);
    equal(host.ends, []);
    guest.pc.createDataChannel("extra");
    await until(() => host.ends.length > 0);
    equal(host.ends, ["end", "lost"]);
    await until(() => guest.ends.length > 0);
    equal(guest.ends, ["end", "lost"]);
  },

  async unreliableChannels() {
    let right;
    const {pc, host} = await connectBare((bare) => {
      bare.createDataChannel("ctrl", {ordered: false});
      bare.createDataChannel("ctrl", {maxRetransmits: 1000});
      bare.createDataChannel("data", {maxPacketLifeTime: 1000});
      right = [bare.createDataChannel("ctrl"), bare.createDataChannel("data")];
    });
    await host.opened;
    await until(() => pc.channels.slice(0, 3).every(({readyState}) => readyState === "closed"));
    equal(right.map(({readyState}) => readyState), ["open", "open"]);
    right[0].send("hello");
    await until(() => host.control.length > 0);
    closeAll(host);
    pc.close();
  },

  async closeEndsBothSides() {
    const {guest, host} = await openPair();
    guest.link.close();
    // It waits for the peer to have all messages, also when none is buffered.
    equal([guest.ends, guest.channel("ctrl").readyState], [[], "closing"]);
    await until(() => guest.ends.length > 0);
    const start = performance.now();
    await until(() => host.ends.length > 0);
    equal(performance.now() - start < 3000, true);
    for (const {link, pc} of [guest, host]) {
      equal(pc.signalingState, "closed");
      link.close();
      link.sendControl("late");
      link.sendFrame(Uint8Array.of(1));
      await link.ready();
    }
    await pause(100);
    equal([guest.ends, host.ends], [["closed"], ["end", "lost"]]);
  },

  async closeBeforeOpen() {
    const {guest, host} = createPair();
    guest.link.close();
    equal([guest.ends, guest.link.controlBuffered()], [["closed"], 0]);
    await pause(200);
    equal([guest.sent, guest.opens], [[], 0]);
    closeAll(host);
  },

  // The host is slow, so most messages are still waiting when the guest closes.
  async goodbyeBehindOffers() {
    const {guest, host} = await openPair();
    host.onControl = () => {
      for (const end = performance.now() + 1; performance.now() < end;);
    };
    const texts = Array.from({length: 1000}, (_, i) => `${i} ${"x".repeat(200)}`);
    texts.push("bye");
    texts.forEach(guest.link.sendControl);
    guest.link.sendFrame(new Uint8Array(1 << 18));
    let atEnd;
    guest.onControl = () => guest.ends.push("handler after close");
    host.link.sendControl("too late");
    guest.link.close();
    equal(guest.ends, []);
    await until(() => {
      atEnd ??= host.ends.length > 0 ? host.control.length : undefined;
      return atEnd;
    });
    equal([atEnd, host.control], [1001, texts]);
    equal(host.ends, ["end", "lost"]);
    await until(() => guest.ends.length > 0);
    equal(guest.ends, ["closed"]);
  },

  // The peer does not take the messages, so the limit ends the link.
  async closeWithoutPeer() {
    const {guest, host} = await openPair();
    guest.channel("ctrl").close = () => {};
    guest.link.sendControl("x");
    const start = performance.now();
    guest.link.close();
    await until(() => guest.ends.length > 0);
    const after = performance.now() - start;
    equal([guest.ends, after > 1900 && after < 4000], [["closed"], true]);
    host.link.close();
  },

  async closedChannel() {
    for (const label of ["ctrl", "data"]) {
      const {guest, host} = await openPair();
      guest.link.sendControl("before");
      guest.channel(label).close();
      await until(() => guest.ends.length > 0 && host.ends.length > 0);
      equal([guest.ends, host.ends, host.control], [["end", "lost"], ["end", "lost"], ["before"]]);
    }
  },

  // The limit is stated, because that of Firefox is 1 GiB.
  async oversizedMessage() {
    const {guest, host} = await openPair({pass: withLimit(`a=max-message-size:${1 << 18}\r\n`)});
    guest.link.sendFrame(new Uint8Array(guest.link.frameSize + 1));
    await until(() => guest.ends.length > 0);
    equal(guest.ends, ["end", "lost"]);
    host.link.close();
  },

  // The messages behind one that was not sent must not arrive.
  async failedSend() {
    const {guest, host} = await openPair({pass: withLimit("a=max-message-size:1000\r\n")});
    guest.link.sendControl("before");
    guest.link.sendControl("x".repeat(2000));
    guest.link.sendControl("after");
    await until(() => guest.ends.length > 0 && host.ends.length > 0);
    equal([host.control, guest.ends, host.ends], [["before"], ["end", "lost"], ["end", "lost"]]);
  },

  // Chrome reports a message that it could not send after all with this event.
  async channelError() {
    for (const label of ["ctrl", "data"]) {
      const {guest, host} = await openPair();
      guest.channel(label).dispatchEvent(new Event("error"));
      await until(() => guest.ends.length > 0);
      equal(guest.ends, ["end", "lost"]);
      host.link.close();
    }
  },

  async shortInterruption() {
    const {guest, host} = await openPair({guest: {disconnectLimit: 400}});
    for (let i = 0; i < 3; i++) {
      setState(guest, "disconnected");
      await pause(200);
      setState(guest, "connected");
      await pause(50);
    }
    await pause(500);
    guest.link.sendControl("kept");
    await until(() => host.control.length > 0);
    closeAll(guest, host);
  },

  async longInterruption() {
    const {guest, host} = await openPair();
    const start = performance.now();
    setState(guest, "disconnected");
    await pause(2000);
    setState(guest, "disconnected");
    await until(() => guest.ends.length > 0);
    const after = performance.now() - start;
    equal([guest.ends, after > 4900 && after < 6500], [["end", "lost"], true]);
    host.link.close();
  },

  // A second report of the same state starts no second limit, which would outlive
  // the recovery and end the link.
  async repeatedInterruption() {
    const {guest, host} = await openPair({guest: {disconnectLimit: 400}});
    setState(guest, "disconnected");
    await pause(200);
    setState(guest, "disconnected");
    setState(guest, "connected");
    await pause(500);
    equal(guest.ends, []);
    guest.link.sendControl("kept");
    await until(() => host.control.length > 0);
    closeAll(guest, host);
  },

  // The page was suspended: the clock went on, and no timer ran.
  async checkAfterSuspension() {
    const {guest, host} = await openPair();
    const now = Date.now;
    const jump = (milliseconds) => {
      Date.now = () => now() + milliseconds;
    };
    const check = async () => {
      guest.link.check();
      await pause(50);
      return guest.ends;
    };
    try {
      jump(60_000);
      equal(await check(), []); // connected
      setState(guest, "disconnected");
      jump(64_000);
      equal(await check(), []);
      setState(guest, "connected");
      jump(120_000);
      equal(await check(), []); // connected again
      setState(guest, "disconnected");
      jump(126_000);
      equal(await check(), ["end", "lost"]);
      equal(await check(), ["end", "lost"]);
    } finally {
      Date.now = now;
    }
    host.link.close();
  },

  // The connection recovered while the page was suspended, and the event still
  // waits when the limit is found exceeded.
  async recoveryBehindTheLimit() {
    const {guest, host} = await openPair({guest: {disconnectLimit: 100}});
    const block = (milliseconds) => {
      for (const end = performance.now() + milliseconds; performance.now() < end;);
    };
    setState(guest, "disconnected");
    block(150);
    setTimeout(() => setState(guest, "connected"));
    guest.link.check();
    await pause(100);
    equal(guest.ends, []);

    // The timer is due before the event.
    setState(guest, "disconnected");
    await pause(50);
    block(100);
    setTimeout(() => setState(guest, "connected"));
    await pause(300);
    equal(guest.ends, []);
    closeAll(guest, host);
  },

  async failedConnection() {
    const {guest, host} = await openPair();
    setState(guest, "failed");
    await until(() => guest.ends.length > 0);
    equal(guest.ends, ["end", "lost"]);
    host.link.close();
  },

  async readyWaits() {
    const {guest, host} = await openPair();
    const data = guest.channel("data");
    const frame = new Uint8Array(1 << 18);
    while (data.bufferedAmount <= 2 * mebibyte) guest.link.sendFrame(frame);
    await guest.link.ready();
    equal(data.bufferedAmount <= mebibyte / 2, true);
    const largest = await sendAll(guest.link, data, 40);
    equal(largest <= 2.25 * mebibyte, true);
    closeAll(guest, host);
  },

  async readyEndsWithTheLink() {
    const ends = {
      close: ({guest}) => guest.link.close(),
      peerClosed: ({host}) => host.link.close(),
      channelClosed: ({guest}) => guest.channel("data").close(),
    };
    for (const end of Object.values(ends)) {
      const pair = await openPair();
      const data = pair.guest.channel("data");
      // Without this event only the end of the link can wake it.
      data.onbufferedamountlow = null;
      while (data.bufferedAmount <= 2 * mebibyte) pair.guest.link.sendFrame(new Uint8Array(1 << 18));
      const ready = pair.guest.link.ready();
      end(pair);
      await ready;
      pair.guest.link.sendFrame(Uint8Array.of(1));
      await until(() => pair.guest.ends.length > 0);
      pair.host.link.close();
    }
  },

  async refusedCandidate() {
    const id = newLinkId();
    const sides = {};
    sides.host = createSide("host", {id, send: (data) => sides.guest.link.negotiate(data)});
    sides.guest = createSide("guest", {id, send: (data) => sides.host.link.negotiate(data)});
    const {guest, host} = sides;
    // Both browsers refuse this one. Firefox takes "candidate:nonsense".
    for (const {link} of [guest, host]) {
      link.negotiate({...candidate(id, 9), candidate: {candidate: "nonsense", sdpMid: "0"}});
    }
    await Promise.all([guest.opened, host.opened]);
    equal([guest.pc.refusedCandidates, host.pc.refusedCandidates], [1, 1]);
    closeAll(guest, host);
  },

  async brokenConnection() {
    const fail = () => Promise.reject(new DOMException("x", "OperationError"));
    const real = RTCPeerConnection.prototype.setLocalDescription;
    RTCPeerConnection.prototype.setLocalDescription = fail;
    const broken = createSide("guest");
    RTCPeerConnection.prototype.setLocalDescription = real;

    const guest = createSide("guest");
    const host = createSide("host", {id: guest.id});
    host.pc.setLocalDescription = fail; // the answer
    host.link.negotiate(await until(() => guest.sent[0]));
    for (const side of [broken, host]) {
      await until(() => side.ends.length > 0);
      equal([side.sent, side.opens, side.ends, side.pc.signalingState], [[], 0, ["lost"], "closed"]);
    }
    closeAll(guest);
  },

  // Chrome does this now and then to the channels of the host.
  async controlOpensTwice() {
    for (const closes of [false, true]) {
      const {guest, host} = await openPair();
      const ctrl = host.channel("ctrl");
      Object.defineProperty(ctrl, "readyState", {value: "connecting", configurable: true});
      host.link.sendControl("first");
      host.link.sendControl("second");
      if (closes) host.link.close();
      host.channel("data").dispatchEvent(new Event("open"));
      await pause(50);
      equal([host.ends, guest.control], [[], []]);
      delete ctrl.readyState;
      ctrl.dispatchEvent(new Event("open"));
      await until(() => guest.control.length === 2);
      equal([guest.control, host.opens], [["first", "second"], 1]);
      if (closes) {
        await until(() => host.ends.length > 0 && guest.ends.length > 0);
        equal([host.ends, guest.ends], [["closed"], ["end", "lost"]]);
      } else {
        closeAll(guest, host);
      }
    }
  },
};

export const tests = Object.fromEntries(Object.entries(cases).map(([name, test]) => [name, () => retry(test)]));

/** Runs last: every link has released its connection. */
tests.nothingLeft = () => until(() => connections.every((pc) => pc.signalingState === "closed"));
