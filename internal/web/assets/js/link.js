// One WebRTC connection to the peer, with the channel ctrl for messages and the
// channel data for frames.

import {decodeNegotiation, encodeNegotiation, frameSize, roles} from "./wire.js";

const labels = ["ctrl", "data"];

// A frame waits while more than highMark bytes are buffered, until lowMark
// bytes are left. ctrl shares the connection, so a stop waits behind them.
const highMark = 2 << 20;
const lowMark = 512 << 10;

// What a peer can make this side do or store. A correct guest opens exactly two
// channels, a correct host none, and before the handshake a correct peer sends
// one message.
const maxCandidates = 100;
const maxRefused = 8;
const maxEarly = 64;

// How long close() waits for the control messages to arrive.
const closeLimit = 2_000;

/**
 * What the engine does not need of a link, for the session.
 *
 * @typedef {object} Negotiator
 * @property {(data: unknown) => void} negotiate takes the data of a signal from
 *   the peer. It ignores what is not valid or belongs to another link
 * @property {() => void} check ends the link as lost when, by the wall clock, it
 *   was disconnected for too long. Timers stand still in a suspended page
 */

/**
 * Returns a random identifier for a new link. The guest chooses it, and the host
 * takes it from the offer.
 *
 * @returns {string}
 */
export function newLinkId() {
  const bytes = crypto.getRandomValues(new Uint8Array(8));
  return Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
}

/**
 * Creates one side of a connection. The guest sends the offer by itself, the
 * host waits for it in negotiate. The methods for sending work after onOpen.
 *
 * @param {object} config
 * @param {string} config.id
 * @param {"host" | "guest"} config.role
 * @param {RTCIceServer[]} config.iceServers those of the last welcome
 * @param {(data: object) => void} config.send sends the data of a signal to the
 *   peer. It is not called within createLink
 * @param {() => void} config.onOpen both channels are open
 * @param {(reason: "closed" | "lost") => void} config.onEnd called once, when
 *   the connection is released: closed after close(), which calls it itself
 *   before onOpen, and otherwise lost, after the end handler of listen
 * @param {number} [config.disconnectLimit] how long the connection may stay
 *   disconnected, in milliseconds
 * @returns {import("./engine.js").Link & Negotiator}
 * @throws {DOMException} when the browser refuses an ICE server
 */
export function createLink({id, role, iceServers, send, onOpen, onEnd, disconnectLimit = 5_000}) {
  const isGuest = role === roles.guest;
  const pc = new RTCPeerConnection({iceServers});
  const channels = {}; // by label
  const described = Promise.withResolvers(); // our description was sent
  const accepted = Promise.withResolvers(); // that of the peer is set
  let hasDescription = false;
  let candidates = 0;
  let refused = 0;
  let isOpen = false;
  let handlers = null;
  const early = []; // what arrived before listen
  const held = []; // the control messages that wait until ctrl is open again
  let room = null; // resolved when the buffer has room or the link ends
  let reason = null; // set by close() or at the end
  let released = false;
  let disconnectedAt = null;
  let timer; // the limit of being disconnected, or of closing

  function emit(message) {
    if (!reason) send(JSON.parse(encodeNegotiation({...message, link: id})));
  }

  async function describe() {
    await pc.setLocalDescription();
    emit({type: "description", description: pc.localDescription});
    described.resolve();
  }

  async function accept(description) {
    if (hasDescription || description.type !== (isGuest ? "answer" : "offer")) return;
    hasDescription = true;
    await pc.setRemoteDescription(description);
    accepted.resolve();
    if (!isGuest) await describe();
  }

  async function addCandidate(candidate) {
    if (candidates === maxCandidates) return;
    candidates++;
    await accepted.promise;
    // One that cannot be used does not harm the others.
    await pc.addIceCandidate(candidate).catch(() => {});
  }

  function deliver(name, data) {
    if (handlers) handlers[name]?.(data);
    else if (early.push([name, data]) > maxEarly) lose();
  }

  function bind(channel) {
    const isControl = channel.label === "ctrl";
    channels[channel.label] = channel;
    channel.binaryType = "arraybuffer";
    channel.bufferedAmountLowThreshold = lowMark;
    channel.onopen = opened;
    channel.onbufferedamountlow = () => room?.resolve();
    channel.onclose = lose;
    // It can come alone, when the browser could not send a message.
    channel.onerror = lose;
    channel.onmessage = ({data}) => {
      if (released || isControl !== (typeof data === "string")) return;
      deliver(isControl ? "control" : "frame", data);
    };
  }

  // Chrome can report a channel of the host as open, then as connecting, and
  // then as open again. In between it refuses to send. This is over before the
  // first frame, which follows an answer of the peer.
  function opened() {
    const {ctrl} = channels;
    if (ctrl?.readyState === "open") {
      for (const text of held.splice(0)) transmit(ctrl, text);
      if (reason === "closed") ctrl.close();
    }
    if (isOpen || reason || !labels.every((label) => channels[label]?.readyState === "open")) return;
    isOpen = true;
    onOpen();
  }

  // A reliable channel with a missing message is of no use, and the messages
  // behind it must not arrive.
  function transmit(channel, message) {
    try {
      channel.send(message);
    } catch {
      channel.close();
      lose();
    }
  }

  // The messages that arrived before the end are waiting as tasks and go first.
  function lose() {
    if (!released) setTimeout(release);
  }

  function release() {
    if (released) return;
    released = true;
    clearTimeout(timer);
    pc.close();
    if (!reason) {
      reason = "lost";
      deliver("end");
    }
    room?.resolve();
    onEnd(reason);
  }

  // After a suspension, the event of a connection that recovered can still wait
  // behind the timer or the call that finds the limit exceeded.
  function expire() {
    const expired = disconnectedAt;
    setTimeout(() => {
      if (!reason && disconnectedAt === expired) lose();
    });
  }

  pc.onicecandidate = async ({candidate}) => {
    // An empty one marks the end of candidates.
    if (!candidate?.candidate) return;
    await described.promise;
    emit({type: "candidate", candidate});
  };
  pc.ondatachannel = ({channel}) => {
    const {label, ordered, maxRetransmits, maxPacketLifeTime} = channel;
    const isReliable = ordered && maxRetransmits === null && maxPacketLifeTime === null;
    if (!isGuest && labels.includes(label) && !channels[label] && isReliable) {
      bind(channel);
      return;
    }
    channel.close();
    if (++refused > maxRefused) lose();
  };
  pc.onconnectionstatechange = () => {
    if (reason) return;
    switch (pc.connectionState) {
      case "failed":
        lose();
        break;
      case "disconnected":
        if (disconnectedAt !== null) return;
        disconnectedAt = Date.now();
        timer = setTimeout(expire, disconnectLimit);
        break;
      default:
        clearTimeout(timer);
        disconnectedAt = null;
    }
  };
  if (isGuest) {
    for (const label of labels) bind(pc.createDataChannel(label));
    describe().catch(lose);
  }

  return {
    get frameSize() {
      return frameSize(pc.sctp?.maxMessageSize);
    },
    negotiate(data) {
      const message = decodeNegotiation(JSON.stringify(data));
      if (message.link !== id) return;
      if (message.type === "candidate") addCandidate(message.candidate);
      else accept(message.description).catch(lose);
    },
    check() {
      if (disconnectedAt !== null && Date.now() - disconnectedAt > disconnectLimit) expire();
    },
    listen(own) {
      queueMicrotask(() => {
        if (reason === "closed") return;
        handlers = own;
        for (const [name, data] of early.splice(0)) deliver(name, data);
      });
    },
    sendControl(text) {
      if (reason) return;
      if (channels.ctrl.readyState === "connecting") held.push(text);
      else transmit(channels.ctrl, text);
    },
    controlBuffered: () => channels.ctrl?.bufferedAmount ?? 0,
    async ready() {
      if (channels.data.bufferedAmount <= highMark) return;
      while (!reason && channels.data.bufferedAmount > lowMark) {
        room = Promise.withResolvers();
        await room.promise;
      }
    },
    sendFrame(frame) {
      if (!reason) transmit(channels.data, frame);
    },
    close() {
      if (reason) return;
      reason = "closed";
      handlers = {};
      room?.resolve();
      clearTimeout(timer);
      if (!isOpen) {
        release();
        return;
      }
      // The channel closes when the peer has all of its messages, which the
      // buffered amount does not tell: it falls when they are sent.
      timer = setTimeout(release, closeLimit);
      if (held.length === 0) channels.ctrl.close();
    },
  };
}
