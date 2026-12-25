// An engine with a store in memory and a log of its events, and a scripted peer
// for it: the test writes each message of the peer, which answers nothing by
// itself.

import {equal} from "../harness/assert.js";
import {createEngine} from "../js/engine.js";
import {decodeControl, encodeControl, endFrame, parseFrame, putFrameHeader, splitPull} from "../js/wire.js";
import {createClock, memLinks, settle, track} from "./memLink.js";
import {join, MemStore} from "./memStore.js";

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

/** The content that the engine knows an offer of the scripted peer by. */
export const contentOf = ({name, size, mtime, head}, deviceId = peerDevice) => ({deviceId, name, size, mtime, head});

/** The offer of a file by the scripted peer. */
export async function fileOffer(digit, name, data) {
  const head = await sha256(data.slice(0, 64 * KiB));
  return {type: "offer", kind: "file", id: repeatId(digit), name, size: data.length, mtime: 1000, head};
}

export const textOffer = (digit, text) => ({type: "offer", kind: "text", id: repeatId(digit), text});

export class Subject {
  events = [];

  constructor({autoDownload = false, store, deviceId = "engine-device", clock = createClock()} = {}) {
    this.clock = clock;
    this.store = store ?? new MemStore(clock);
    this.engine = createEngine({
      deviceId,
      autoDownload,
      store: this.store,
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

  /** The states of one item since the last call, as "state" or "state:reason". */
  async states(id) {
    const states = (await this.take()).filter((event) => event.id === id && event.state);
    return states.map(({state, reason}) => (reason ? `${state}:${reason}` : state));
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

  /** Lets the peer offer files, which the user pulls. Drops all messages. */
  async offerAndPull(peer, ...offers) {
    peer.tell(...offers);
    await settle();
    this.engine.pull(offers.map(({id}) => id));
    const pulled = (await peer.take()).flatMap(({items = []}) => items);
    equal(pulled.map(({id}) => id), offers.map(({id}) => id));
    await this.take();
    return pulled;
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

  /** The messages since the last call, when nothing moves any more. */
  async take() {
    await settle();
    return this.messages.splice(0);
  }

  async expect(...messages) {
    equal(await this.take(), messages);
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
