// Two links in one page, wired back to back, and a look behind them.
import {equal} from "../harness/assert.js";
import {createLink, newLinkId} from "../js/link.js";

/** Every connection of the page, with the channels it created or got. */
export const connections = [];

// On a busy computer about one of 300 connections of Chrome cannot set a local
// description, also when it tries again. link.js ends such a link as lost.
const knownFailure = /Fingerprint provided but no identity available/;

/** The messages of this failure in this page. */
export const browserFailures = [];

globalThis.RTCPeerConnection = class extends RTCPeerConnection {
  channels = [];
  candidates = 0;
  refusedCandidates = 0;
  /** Resolves before the local description counts as set. */
  held = Promise.resolve();

  constructor(configuration) {
    super(configuration);
    connections.push(this);
    this.addEventListener("datachannel", ({channel}) => this.channels.push(channel));
  }

  createDataChannel(...options) {
    const channel = super.createDataChannel(...options);
    this.channels.push(channel);
    return channel;
  }

  async setLocalDescription(...description) {
    try {
      await super.setLocalDescription(...description);
    } catch (error) {
      if (knownFailure.test(error.message)) {
        browserFailures.push(error.message);
        broken.resolve("broken");
      }
      throw error;
    }
    await this.held;
  }

  async addIceCandidate(candidate) {
    this.candidates++;
    try {
      await super.addIceCandidate(candidate);
    } catch (error) {
      this.refusedCandidates++;
      throw error;
    }
  }
};

let broken = Promise.withResolvers();

/** Runs a test, again only when Chrome broke one of its connections. */
export async function retry(test) {
  for (let attempt = 1; attempt <= 3; attempt++) {
    broken = Promise.withResolvers();
    const result = await Promise.race([Promise.resolve(test()).then((value) => ({value})), broken.promise]);
    if (result !== "broken") return result.value;
    for (const pc of connections) pc.close();
  }
  throw new Error("Chrome broke a connection 3 times");
}

export const pause = (milliseconds) => {
  const {promise, resolve} = Promise.withResolvers();
  setTimeout(resolve, milliseconds);
  return promise;
};

/** Waits until condition returns a truthy value, and returns it. */
export async function until(condition, limit = 8000) {
  for (const end = performance.now() + limit; performance.now() < end; await pause(5)) {
    const value = condition();
    if (value) return value;
  }
  throw new Error(`not within ${limit} ms: ${condition}`);
}

/** Creates a link that records what it reports. sent holds its negotiation. */
export function createSide(role, {id = newLinkId(), iceServers = [], send = () => {}, listen = true, ...config} = {}) {
  const opened = Promise.withResolvers();
  const side = {
    id,
    role,
    sent: [],
    control: [],
    frames: [],
    ends: [], // "end" for the handler of listen, and the reasons of onEnd
    opens: 0,
    opened: opened.promise,
    onControl: () => {},
  };
  side.listen = () => side.link.listen({
    control(text) {
      side.control.push(text);
      side.onControl(text);
    },
    frame: (frame) => side.frames.push(frame),
    end: () => side.ends.push("end"),
  });
  side.link = createLink({
    id,
    role,
    iceServers,
    send(data) {
      side.sent.push(data);
      send(data);
    },
    onOpen() {
      side.opens++;
      if (listen) side.listen();
      opened.resolve();
    },
    onEnd: (reason) => side.ends.push(reason),
    ...config,
  });
  side.pc = connections.at(-1);
  side.channel = (label) => side.pc.channels.find((channel) => channel.label === label);
  return side;
}

/** Returns a guest and a host that negotiate, each message changed by pass. */
export function createPair({guest = {}, host = {}, pass = (data) => data} = {}) {
  const id = newLinkId();
  const sides = {};
  sides.host = createSide("host", {id, send: (data) => sides.guest.link.negotiate(pass(data)), ...host});
  sides.guest = createSide("guest", {id, send: (data) => sides.host.link.negotiate(pass(data)), ...guest});
  return sides;
}

/**
 * Returns a guest and a host with an open link, on which something has arrived,
 * as after the handshake: only then the channels of the host stay open.
 */
export async function openPair(config) {
  const sides = createPair(config);
  await Promise.all([sides.guest.opened, sides.host.opened]);
  // link.js ignores a message of the wrong kind.
  const arrived = [["ctrl", new Uint8Array(1)], ["data", "x"]].map(([label, message]) => {
    const {promise, resolve} = Promise.withResolvers();
    sides.host.channel(label).addEventListener("message", resolve, {once: true});
    sides.guest.channel(label).send(message);
    return promise;
  });
  await Promise.all(arrived);
  return sides;
}

/** Closes the links and checks that they did not end before. */
export function closeAll(...sides) {
  for (const {link, ends, role} of sides) {
    equal([role, ends], [role, []]);
    link.close();
  }
}

/**
 * Sends frames of the largest size and measures the buffer after each.
 *
 * @returns {Promise<number>} the largest buffered amount
 */
export async function sendAll(link, channel, count) {
  const frame = new Uint8Array(link.frameSize);
  let largest = 0;
  for (let i = 0; i < count; i++) {
    new DataView(frame.buffer).setUint32(0, i);
    await link.ready();
    link.sendFrame(frame);
    largest = Math.max(largest, channel.bufferedAmount);
  }
  return largest;
}

/** Sends mebibytes from the guest to the host and returns the measurements. */
export const measure = (mebibytes) => retry(async () => {
  const {guest, host} = await openPair({host: {listen: false}});
  const count = mebibytes * 4;
  const done = Promise.withResolvers();
  let received = 0;
  let inOrder = true;
  host.link.listen({
    frame(frame) {
      inOrder &&= frame.byteLength === 1 << 18 && new DataView(frame).getUint32(0) === received;
      if (++received === count) done.resolve();
    },
    end: () => done.reject(new Error("link lost")),
  });
  const start = performance.now();
  const largest = await sendAll(guest.link, guest.channel("data"), count);
  await done.promise;
  const speed = mebibytes / ((performance.now() - start) / 1000);
  closeAll(guest, host);
  return {largest, speed, received, inOrder};
});
