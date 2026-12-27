// An engine with downloads that only record, and a log of its events, and a
// scripted peer for it: the test writes each message of the peer, which answers
// nothing by itself.

import {equal} from "../harness/assert.js";
import {createEngine} from "../js/engine.js";
import {decodeControl, encodeControl, endFrame, parseFrame, putFrameHeader, splitPull} from "../js/wire.js";
import {createDownloadDouble} from "./downloadDouble.js";
import {createClock, memLinks, settle, track} from "./memLink.js";

export const KiB = 1 << 10;
export const MiB = 1 << 20;
export const peerDevice = "peer-device";

/** An identifier that consists of one repeated digit. */
export const repeatId = (digit) => String(digit).repeat(32);

export async function sha256(data) {
  const digest = new Uint8Array(await track(crypto.subtle.digest("SHA-256", data)));
  return Array.from(digest, (byte) => byte.toString(16).padStart(2, "0")).join("");
}

/** Content that differs at every position and for every seed. */
export function bytes(size, seed = 1) {
  const words = new Uint32Array(Math.ceil(size / 4));
  for (let i = 0; i < words.length; i++) words[i] = Math.imul(i + 1, 2654435761) ^ (seed * 40503);
  return new Uint8Array(words.buffer, 0, size);
}

/** Joins pieces of content. */
function join(chunks) {
  const joined = new Uint8Array(chunks.reduce((sum, chunk) => sum + chunk.length, 0));
  let at = 0;
  for (const chunk of chunks) {
    joined.set(chunk, at);
    at += chunk.length;
  }
  return joined;
}

/** Fails unless both hold the same bytes; equal is slow for large ones. */
export function equalBytes(actual, expected) {
  equal(actual?.length, expected.length);
  const at = actual.findIndex((byte, i) => byte !== expected[i]);
  if (at >= 0) throw new Error(`byte ${at} is ${actual[at]}, want ${expected[at]}`);
}

export const file = (name, data, lastModified = 1000) => new File([data], name, {lastModified});

/** A file whose reads beyond a byte fail with an error of this name. */
export function brokenFile(name, data, at, errorName) {
  const good = file(name, data);
  return {
    name,
    size: good.size,
    lastModified: good.lastModified,
    slice(from, to) {
      if (to > at) throw new DOMException("broken", errorName);
      return good.slice(from, to);
    },
  };
}

/** The key by which a tab remembers the content of an offer. */
export const keyOf = ({name, size, mtime, head}, deviceId = peerDevice) => (
  sha256(new TextEncoder().encode(JSON.stringify([deviceId, name, size, mtime, head])))
);

/** The offer of a file by the scripted peer. */
export async function fileOffer(digit, name, data) {
  const head = await sha256(data.slice(0, 64 * KiB));
  return {type: "offer", kind: "file", id: repeatId(digit), name, size: data.length, mtime: 1000, head};
}

export const textOffer = (digit, text) => ({type: "offer", kind: "text", id: repeatId(digit), text});

// The other messages of a peer, and the events of a received item.

export const offersEnd = {type: "offersEnd"};
export const ack = (id) => ({type: "ack", id});
export const stop = (id) => ({type: "stop", id});
export const decline = (id) => ({type: "decline", id});
export const withdraw = (id) => ({type: "withdraw", id});
export const credit = (count) => ({type: "credit", bytes: count});
export const fail = (id, reason, stream) => ({type: "fail", id, reason, ...(stream && {stream})});

/** A pull of whole files, each as [id, stream]. */
export const pull = (...items) => ({type: "pull", items: items.map(([id, stream]) => ({id, offset: 0, stream}))});

export const state = (id, name, reason) => ({type: "receivedState", id, state: name, ...(reason && {reason})});

/** The state of a finished file that can be pulled again. */
export const doneAgain = (id, reason) => ({...state(id, "done", reason), again: true});
export const offerRemoved = (id) => ({type: "offerRemoved", id});
export const refusedPull = (reason) => ({type: "commandFailed", command: "pull", reason});

export class Subject {
  events = [];

  /** The arguments of each call of addFinished. */
  remembered = [];

  /**
   * `finished` holds the keys that the tab remembers. `limit` is given as null for
   * one that is not known yet.
   */
  constructor({
    autoDownload = false,
    deviceId = "engine-device",
    clock = createClock(),
    downloads = createDownloadDouble(),
    finished = new Set(),
    limit = Infinity,
  } = {}) {
    this.clock = clock;
    this.downloads = downloads;
    this.engine = createEngine({
      deviceId,
      autoDownload,
      open: downloads.downloads.open,
      now: clock.now,
      limit: limit ?? undefined,
      hasFinished: (key) => finished.has(key),
      addFinished: (keys) => {
        this.remembered.push(keys);
        for (const key of keys) finished.add(key);
      },
      emit: (event) => this.events.push(event),
      hash: sha256,
      random: (target) => crypto.getRandomValues(target),
      timers: this.clock.timers,
    });
  }

  /** The events since the last call, when nothing moves any more. */
  async take() {
    await settle();
    return this.events.splice(0);
  }

  async expect(...events) {
    equal(await this.take(), events);
  }

  /**
   * The states of one item since the last call, as "state" or "state:reason", with
   * "+again" when it can be pulled again.
   */
  async states(id) {
    const states = (await this.take()).filter((event) => event.id === id && event.state);
    return states.map((event) => [event.state, event.reason].filter(Boolean).join(":") + (event.again ? "+again" : ""));
  }

  /** The names and the ends of the downloads so far. */
  downloaded() {
    return this.downloads.opened.map(({name, state: end}) => [name, end]);
  }

  /** Adds files and returns the ids of their items. */
  async add(...files) {
    for (const one of files) this.engine.addFiles([{file: one, name: one.name}]);
    return (await this.take()).filter(({type}) => type === "ownItem").map(({id}) => id);
  }

  /** Gives the engine a new link, on which the peer has sent nothing yet. */
  connect(prepare = () => {}) {
    return new ScriptPeer(this, prepare);
  }

  /** Gives the engine a new open link and drops its hello. */
  async handshake(session = "a", deviceId = peerDevice) {
    const peer = this.connect();
    peer.hello(session, deviceId);
    await settle();
    equal(peer.messages.shift().type, "hello");
    return peer;
  }

  /** Lets the peer offer files, which one command pulls. Drops all messages. */
  async offerAndPull(peer, ...offers) {
    peer.tell(...offers);
    await settle();
    this.engine.pull(offers.map(({id}) => id));
    const pulled = (await peer.take()).flatMap(({items = []}) => items);
    equal(pulled.map(({id}) => id), offers.map(({id}) => id));
    await this.take();
    return pulled.map(({stream}) => stream);
  }

  /** As offerAndPull, with a command for each file. */
  async offerAndPullEach(peer, ...offers) {
    for (const offer of offers) await this.offerAndPull(peer, offer);
  }
}

class ScriptPeer {
  messages = [];
  frames = [];
  opened = [];
  ends = [];

  constructor(subject, prepare) {
    [this.engineEnd, this.link] = memLinks(subject.clock);
    prepare(this);
    this.link.listen({
      control: (text) => {
        const message = decodeControl(text);
        equal(typeof message, "object");
        this.messages.push(message);
      },
      frame: (frame) => this.frames.push(parseFrame(frame)),
      end: () => this.ends.push("closed"),
    });
    subject.engine.serve(this.engineEnd, {
      onOpen: (peer) => this.opened.push(peer),
      onEnd: (end) => this.ends.push(end),
    });
  }

  hello(session = "a", deviceId = peerDevice) {
    this.tell({type: "hello", v: 2, deviceId, sessionId: repeatId(session)});
  }

  tell(...messages) {
    for (const message of messages) this.link.sendControl(encodeControl(message));
  }

  pull(id, offset, stream) {
    this.tell({type: "pull", items: [{id, offset, stream}]});
  }

  /** Pulls whole items, on the streams from 1. */
  pullAll(...ids) {
    this.tell(...splitPull(ids.map((id, i) => ({id, offset: 0, stream: i + 1}))));
  }

  /** Sends content on a stream in frames of at most size content bytes. */
  send(stream, content, size = 64 * KiB) {
    for (let at = 0; at < content.length; at += size) {
      const part = content.subarray(at, at + size);
      const frame = new Uint8Array(4 + part.length);
      putFrameHeader(frame, stream);
      frame.set(part, 4);
      this.link.sendFrame(frame);
    }
  }

  end(stream) {
    this.link.sendFrame(endFrame(stream));
  }

  /** Sends all content of a stream and its end. */
  sendAll(stream, content) {
    this.send(stream, content);
    this.end(stream);
  }

  /** The messages since the last call, when nothing moves any more. */
  async take() {
    await settle();
    return this.messages.splice(0);
  }

  async expect(...messages) {
    equal(await this.take(), messages);
  }

  /** As expect, without the credits. */
  async expectAnswers(...messages) {
    equal((await this.take()).filter(({type}) => type !== "credit"), messages);
  }

  /** The frames since the last call, joined by stream, in their order. */
  async takeStreams() {
    await settle();
    const streams = [];
    for (const {stream, content} of this.frames.splice(0)) {
      if (streams.at(-1)?.stream !== stream) streams.push({stream, chunks: [], ended: false});
      if (content.length === 0) streams.at(-1).ended = true;
      else streams.at(-1).chunks.push(content);
    }
    return streams.map(({stream, chunks, ended}) => ({stream, content: join(chunks), ended}));
  }
}
