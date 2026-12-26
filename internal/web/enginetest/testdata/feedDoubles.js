// A page with a feed whose network, store, clock and events of the browser are
// replaced. The engine, the session and the storage of the site are the real
// ones. The test speaks for the signaling server and for the peer.

import {equal} from "../harness/assert.js";
import {createFeed} from "../js/feed.js";
import {decodeControl, encodeControl} from "../js/wire.js";
import {createClock, memLinks, settle, track} from "./memLink.js";
import {join, MemStore} from "./memStore.js";
import {bytes, fileOffer, repeatId, textOffer} from "./scriptPeer.js";
import {offerOf, peerHello} from "./sessionDoubles.js";

export const code = "4821";
export const minute = 60_000;

/** The feed messages that every client shares. */
export const examples = await (await fetch("../test/feed.json")).json();

// The feed hashes the heads of files, which takes real time.
const {digest} = SubtleCrypto.prototype;
SubtleCrypto.prototype.digest = function trackedDigest(...args) {
  return track(digest.apply(this, args));
};

/** The names of the downloads, which are only recorded. */
export const downloads = [];
HTMLAnchorElement.prototype.click = function click() {
  downloads.push(this.download);
};

// Fields that tell forms of one type apart.
const forms = ["role", "kind", "state", "storage"];
const kindOf = (value) => (Array.isArray(value) ? "list" : typeof value);

// Fails unless the examples show an event of this form: with no other fields,
// and with all that the examples like it share.
function checkForm(event) {
  const fail = (problem) => {
    throw new Error(`${problem}: ${JSON.stringify(event)}`);
  };
  equal(JSON.parse(JSON.stringify(event)), event);
  const sameType = examples.events.map(({json}) => json).filter(({type}) => type === event.type);
  const known = new Set(sameType.flatMap(Object.entries).map(([name, value]) => `${name} ${kindOf(value)}`));
  for (const [name, value] of Object.entries(event)) {
    if (!known.has(`${name} ${kindOf(value)}`)) fail(`no example with ${name}`);
  }
  const alike = sameType.filter((example) => forms.every((name) => example[name] === event[name]));
  const [first, ...others] = alike.length > 0 ? alike : sameType;
  for (const name of Object.keys(first)) {
    if (!(name in event) && others.every((example) => name in example)) fail(`no ${name}`);
  }
  const isItemState = event.type === "ownState" || event.type === "receivedState";
  if (isItemState && "reason" in event !== (event.state === "failed")) fail("reason belongs to failed");
}

// What several test modules compare events with.
export const noName = {type: "settings", autoDownload: false, name: ""};
export const lost = {type: "sessionEnded", outcome: "lost", reason: "invalid"}; // The code is gone.
export const link = (state, details) => (
  {type: "linkState", state, deviceId: "peer-device", peerName: "Ana", lan: true, ...details}
);
export const typesOf = (events) => events.map(({type}) => type);
export const find = (events, type) => events.find((event) => event.type === type);

/** The store of memStore.js with what the feed needs beyond the receiver. */
export class FeedStore extends MemStore {
  inMemory = false;
  /** Set by the feed. */
  onRemoved = () => {};
  checkpoints = 0;
  #lists = 0;

  #copy(id) {
    return this.files.find(({done, owners}) => done && owners.has(id));
  }

  file(id) {
    const file = this.#copy(id);
    if (!file) return undefined;
    const {identity: key, content, saved = 0} = file;
    return {key, content, crc: 0, saved, file: new Blob([join(file.chunks)])};
  }

  async listUnsaved() {
    const digit = "ef"[this.#lists++ % 2];
    for (const {owners} of this.files) owners.clear();
    return this.files.filter(({done, saved}) => done && !saved).map(({content, owners}, i) => {
      const id = String(i).padStart(32, digit);
      owners.add(id);
      return {id, content};
    });
  }

  async markSaved(ids) {
    for (const id of ids) this.#copy(id).saved = 1;
  }

  /** Deletes the copy of an item for its age. */
  remove(id) {
    this.files = this.files.filter((file) => file !== this.#copy(id));
    this.onRemoved([id]);
  }

  checkpoint() {
    this.checkpoints++;
    super.checkpoint();
  }
}

/** One connection to the signaling server. */
class Connection {
  sent = [];
  hello = null;
  #opened = Promise.withResolvers();
  #config;

  constructor(config) {
    this.#config = config;
  }

  opened = this.#opened.promise;
  ping = () => {};
  send = (message) => void this.sent.push(message);
  close = () => this.#end("closed");

  #end(reason) {
    const {onEnd} = this.#config;
    this.#config.onEnd = () => {};
    this.#opened.resolve(null);
    onEnd(reason);
  }

  async welcome() {
    this.hello = this.#config.hello();
    this.#opened.resolve({version: "server-1", clientVersion: 7, iceServers: []});
    await settle();
  }

  async tell(...messages) {
    for (const message of messages) this.#config.onMessage(message);
    await settle();
  }

  async lose() {
    this.#end("lost");
    await settle();
  }
}

/** A file of the peer, whose content follows from the digit of its id. */
export const peerFile = (digit, name, size = 1000) => ({id: repeatId(digit), digit, name, data: bytes(size, parseInt(digit, 16))});

/** The device at the other end of a link. */
class Peer {
  messages = [];
  /** The stream and the offset of each pulled file, by its id. */
  pulls = new Map();
  /** The last messages of the page are still on their way after its close. */
  isSlow = false;
  #lastStream = 0;
  #config;
  #ends;

  constructor(config, clock) {
    this.#config = config;
    this.#ends = memLinks(clock);
    const [own, theirs] = this.#ends;
    theirs.listen({
      control: (text) => {
        const message = decodeControl(text);
        this.messages.push(message);
        for (const {id, stream, offset} of message.items ?? []) this.pulls.set(id, {stream, offset});
      },
    });
    this.link = {
      id: config.id,
      frameSize: own.frameSize,
      sendControl: (text) => own.sendControl(text),
      controlBuffered: () => own.controlBuffered(),
      ready: () => own.ready(),
      sendFrame: (frame) => own.sendFrame(frame),
      listen: (handlers) => own.listen(handlers),
      negotiate() {},
      check() {},
      close: () => {
        if (own.ended) return;
        own.close();
        if (!this.isSlow) config.onEnd("closed");
      },
    };
  }

  /** The link opens and the handshake is done. */
  async open(hello = {}) {
    this.#config.onOpen();
    await this.tell({...peerHello("a"), deviceId: "peer-device", ...hello});
  }

  async tell(...messages) {
    for (const message of messages) {
      const text = message.v === 3 ? JSON.stringify(message) : encodeControl(message);
      this.#ends[1].sendControl(text);
    }
    await settle();
  }

  async offer(...files) {
    const offers = await Promise.all(files.map(({digit, name, data}) => fileOffer(digit, name, data)));
    await this.tell(...offers);
  }

  offerText(digit, text) {
    return this.tell(textOffer(digit, text));
  }

  /** Sends pulled files, or only their bytes up to `to`. */
  async send(files, to) {
    for (const {id, data} of files) {
      const {stream, offset} = this.pulls.get(id);
      this.#frame(stream, data.subarray(offset, to));
      if (to === undefined) this.#frame(stream, new Uint8Array(0));
    }
    await settle();
  }

  #frame(stream, content) {
    const frame = new Uint8Array(4 + content.length);
    new DataView(frame.buffer).setUint32(0, stream);
    frame.set(content, 4);
    this.#ends[1].sendFrame(frame);
  }

  /** Pulls items of the page. */
  pull(...ids) {
    return this.tell({type: "pull", items: ids.map((id) => ({id, offset: 0, stream: ++this.#lastStream}))});
  }

  /** The messages of one type since the last call. */
  take(type) {
    return this.messages.splice(0).filter((message) => message.type === type);
  }

  async lose() {
    this.#ends[0].lose();
    this.#config.onEnd("lost");
    await settle();
  }

  /** The last messages of a slow link have arrived. */
  async release() {
    this.#config.onEnd("closed");
    await settle();
  }
}

/** Fails for an event that has not the form of an example. */
export class Interface {
  events = [];

  constructor(feed, onEvent = () => {}) {
    this.end = feed.subscribe((event) => {
      this.events.push(event);
      onEvent(event);
    });
  }

  /** The events since the last call, of the given types when there are any. */
  async take(...types) {
    await settle();
    const events = this.events.splice(0);
    events.forEach(checkForm);
    return types.length > 0 ? events.filter(({type}) => types.includes(type)) : events;
  }

  async expect(...events) {
    equal(await this.take(), events);
  }
}

export class FeedPage {
  connections = [];
  peers = [];
  /** Whether the engine asks for the screen to stay on. */
  isRunning = false;

  /**
   * Loads a page of a new tab, or with `earlier` the next page of the same tab.
   * With `keepsStart` its first events are not dropped, and with `keepsStorage`
   * it is another tab, or one where the storage of the site throws.
   */
  static async load({earlier, ...options} = {}) {
    if (earlier) {
      earlier.browser.onClose();
      await settle();
    } else if (!options.keepsStorage) {
      localStorage.clear();
      sessionStorage.clear();
    }
    downloads.length = 0;
    const page = new FeedPage();
    page.clock = earlier?.clock ?? createClock();
    page.store = options.store ?? earlier?.store ?? new FeedStore(page.clock);
    page.feed = createFeed({
      version: "build-1",
      defaultName: "Celular Android",
      parts: {
        openStore: options.openStore ?? (async ({onRemoved}) => Object.assign(page.store, {onRemoved})),
        connectSignaling: (config) => {
          page.connections.push(new Connection(config));
          return page.server;
        },
        createLink: (config) => {
          page.peers.push(new Peer(config, page.clock));
          return page.peer.link;
        },
        createAlive: (browser) => {
          page.browser = browser;
          return {transfers: (running) => (page.isRunning = running)};
        },
        timers: page.clock.timers,
        now: page.clock.now,
      },
    });
    page.ui = new Interface(page.feed);
    if (!options.keepsStart) await page.ui.take();
    return page;
  }

  get server() {
    return this.connections.at(-1);
  }

  get peer() {
    return this.peers.at(-1);
  }

  async send(...commands) {
    for (const command of commands) this.feed.send(command);
    await settle();
  }

  /** Attaches a second interface and returns the state it gets. */
  async attach() {
    const ui = new Interface(this.feed);
    const events = await ui.take();
    ui.end();
    equal([events[0].type, events[1].type, events.at(-1).type], ["reset", "browserInfo", "resetEnd"]);
    return events.slice(2, -1);
  }

  // The usual steps.

  async join() {
    await this.send({type: "join", code});
    await this.server.welcome();
  }

  /** The server has paired this guest, which then opens a link. */
  paired(deviceId = "peer-device") {
    return this.server.tell({type: "paired", role: "guest", peer: {deviceId, name: "Ana"}, lan: true, token: "t"});
  }

  /** Starts a guest with an open link. */
  async linkedGuest(hello) {
    await this.join();
    await this.paired();
    await this.peer.open(hello);
  }

  async host() {
    await this.send({type: "host"});
    await this.server.welcome();
    await this.server.tell({type: "code", code, token: "code-token"});
  }

  /** A guest comes to this host and offers a link. */
  async visited(deviceId = "peer-device", link = "00000000000000aa") {
    await this.server.tell(
      {type: "paired", role: "host", peer: {deviceId, name: "Ana"}, lan: true},
      {type: "signal", data: offerOf(link)},
    );
  }

  /** The link was lost, and the same guest session has a new one. */
  async relinked(hello) {
    await this.peer.lose();
    await this.peer.open(hello);
  }

  /** Adds files, each on its own, and returns the ids of their items. */
  async add(...names) {
    this.feed.addFiles(names.map((name) => new File(["0123456789"], name, {lastModified: 1000})));
    return (await this.ui.take("ownItem")).map(({id}) => id);
  }

  pass(milliseconds) {
    return this.clock.pass(milliseconds);
  }
}

/** A file with a path, as the input for a folder gives it. */
export function folderFile(path) {
  const file = new File(["0123456789"], path.split("/").at(-1), {lastModified: 1000});
  Object.defineProperty(file, "webkitRelativePath", {value: path});
  return file;
}
