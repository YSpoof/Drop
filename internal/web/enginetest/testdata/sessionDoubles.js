// What session.js gets from outside, replaced for its tests: the clock, the
// storage of the tab, the signaling server and the links. The engine is the real
// one. The test speaks for the server and for the peer.

import {equal} from "../harness/assert.js";
import {createEngine} from "../js/engine.js";
import {createSession} from "../js/session.js";
import {decodeControl, decodeSignaling, encodeControl, encodeNegotiation, encodeSignaling} from "../js/wire.js";
import {MemStore} from "./memStore.js";
import {settle, track, turn} from "./memLink.js";

export const second = 1000;
export const minute = 60 * second;

const start = 1_766_680_000_000;
const pongLimit = 5 * second;
const connectLimit = 10 * second;
const longestDelay = 2 ** 31 - 1;

/** A clock whose timers stand still while the page is suspended. */
export class Clock {
  #time = 0; // what the timers go by
  #offset = start;
  #last = 0;
  #running = new Map();

  now = () => this.#time + this.#offset;
  timers = {
    setTimeout: (run, milliseconds) => {
      const delay = milliseconds > longestDelay ? 0 : milliseconds; // as browsers do
      this.#running.set(++this.#last, {run, at: this.#time + delay});
      return this.#last;
    },
    clearTimeout: (timer) => this.#running.delete(timer),
  };

  /** The number of timers that wait. */
  get waiting() {
    return this.#running.size;
  }

  async pass(milliseconds) {
    const end = this.#time + milliseconds;
    await settle();
    for (;;) {
      const due = [...this.#running].filter(([, {at}]) => at <= end).sort(([, a], [, b]) => a.at - b.at)[0];
      if (!due) break;
      const [timer, {run, at}] = due;
      this.#running.delete(timer);
      this.#time = at;
      run();
      await settle();
    }
    this.#time = end;
  }

  /** The page is suspended for this time, or the clock is set back by it. */
  jump(milliseconds) {
    this.#offset += milliseconds;
  }
}

/** The storage of a tab. */
export class TabStorage {
  entries = new Map();
  /** The longest value that it takes, as a quota does. */
  limit = Infinity;
  writes = 0;
  getItem = (key) => this.entries.get(key) ?? null;
  setItem = (key, value) => {
    if (String(value).length > this.limit) throw new DOMException("full", "QuotaExceededError");
    this.writes++;
    this.entries.set(key, String(value));
  };
  removeItem = (key) => void this.entries.delete(key);

  /** The kept entry, or null. */
  get kept() {
    return JSON.parse(this.getItem("session"));
  }
}

/** One connection to the server, as connectSignaling returns it. */
class Connection {
  sent = [];
  /** The network is gone, so nothing answers a ping. */
  isDead = false;
  hello = null;
  /** @type {string | null} */
  ended = null;
  #opened = Promise.withResolvers();
  #config;
  #clock;
  #timer;

  constructor(config, clock) {
    this.#config = config;
    this.#clock = clock;
    this.#timer = clock.timers.setTimeout(() => this.end("lost"), connectLimit);
  }

  opened = this.#opened.promise;
  close = () => this.end("closed");

  send = (message) => {
    if (!this.hello) throw new Error("sent before the welcome");
    if (!this.ended) this.sent.push(decodeSignaling(encodeSignaling(message)));
  };

  ping = () => {
    if (!this.hello || this.ended || !this.isDead) return;
    this.#timer ??= this.#clock.timers.setTimeout(() => this.end("lost"), pongLimit);
  };

  end(reason) {
    if (this.ended) return;
    this.ended = reason;
    this.#clock.timers.clearTimeout(this.#timer);
    this.#opened.resolve(null);
    this.#config.onEnd(reason);
  }

  // What the server does.

  async welcome(iceServers = []) {
    this.#clock.timers.clearTimeout(this.#timer);
    this.#timer = undefined;
    this.hello = this.#config.hello();
    this.#opened.resolve({version: "server-1", clientVersion: 7, iceServers});
    await settle();
  }

  async receive(message) {
    this.#config.onMessage(decodeSignaling(encodeSignaling(message)));
    await settle();
  }

  async lose(reason = "lost") {
    this.end(reason);
    await settle();
  }

  /** Returns what was sent since the last call. */
  take() {
    return this.sent.splice(0);
  }
}

/** One link, as createLink returns it. It opens and ends when the test says so. */
class Link {
  frameSize = 64 << 10;
  sent = [];
  received = []; // the data for negotiate
  /** Keeps the end of close back, as while the last messages are on their way. */
  isSlow = false;
  isClosed = false;
  isReleased = false;
  /** Whether check finds that it was disconnected for too long. */
  isDead = false;
  #handlers = null;
  #waiting = 0;
  #last = Promise.resolve();

  constructor(config) {
    this.config = config;
    this.id = config.id;
  }

  // The session wraps a link, so its methods must not depend on this.
  controlBuffered = () => 0;
  ready = async () => {};
  sendFrame = () => {};
  negotiate = (data) => void this.received.push(data);
  listen = (handlers) => {
    this.#handlers = handlers;
  };
  sendControl = (text) => {
    if (!this.isClosed) this.sent.push(decodeControl(text));
  };
  check = () => {
    if (this.isDead) this.#end();
  };
  close = () => {
    if (this.isClosed) return;
    this.isClosed = true;
    this.#handlers = {};
    if (!this.isSlow) this.release();
  };

  release() {
    if (this.isReleased) return;
    this.isReleased = true;
    this.config.onEnd();
  }

  #end() {
    if (this.isClosed) return;
    this.isClosed = true;
    this.#handlers?.end();
    this.release();
  }

  // What the network and the peer do.

  /** Both channels are open, and the peer sends its hello, if there is one. */
  async open(hello = peerHello()) {
    this.config.onOpen();
    if (hello) this.say(hello);
    await settle();
  }

  say(message) {
    this.#handlers.control?.(typeof message === "string" ? message : encodeControl(message));
  }

  /** Puts messages behind each other, each in a task of its own. */
  queue(...messages) {
    for (const message of messages) this.#later(() => this.say(message));
  }

  /** The number of messages that are not handled. */
  get waiting() {
    return this.#waiting;
  }

  /** The link ends behind the messages that wait. */
  async lose() {
    if (this.#waiting > 0) this.#later(() => this.#end());
    else this.#end();
    await settle();
  }

  #later(run) {
    this.#waiting++;
    this.#last = track(this.#last.then(turn).then(() => {
      this.#waiting--;
      run();
    }));
  }
}

export const host = {deviceId: "host-device", peerName: "Name of host-device", lan: true};
export const guest = {deviceId: "guest-device", peerName: "Name of guest-device", lan: true};
export const other = {deviceId: "other-device", peerName: "Name of other-device", lan: false};

/** The hello of a peer on a link. */
export const peerHello = (digit = "a", v = 2) => ({
  type: "hello", v, deviceId: "peer-device", sessionId: String(digit).repeat(32),
});

export const code = "4821";
export const offerOf = (id) =>
  JSON.parse(encodeNegotiation({type: "description", link: id, description: {type: "offer", sdp: "v=0"}}));

export const linkState = (state, peer, details) => ({type: "linkState", state, ...peer, ...details});
export const connecting = (peer) => linkState("connecting", peer);
export const connected = (peer, known = "new") => linkState("connected", peer, {peer: known});
export const reconnecting = (peer) => linkState("reconnecting", peer);
export const waiting = (peer, reason, details) => linkState("waiting", peer, {reason, ...details});
export const serverUp = {type: "server", state: "connected", version: "server-1", clientVersion: 7};
export const serverDown = {type: "server", state: "disconnected"};
export const joinFailed = (reason, details) => ({type: "joinFailed", reason, ...details});
export const ended = (outcome, details) => ({type: "sessionEnded", outcome, ...details});

// Messages of a client.
export const join = (token) => ({type: "join", code, ...(token && {token})});
export const hostAgain = {type: "host", code, token: "code-token"};
export const leave = {type: "leave"};
export const unhost = {type: "unhost"};

// Messages of the server.
export const away = {type: "joinFailed", reason: "away"};
export const invalid = {type: "joinFailed", reason: "invalid"};
export const left = {type: "peerLeft", reason: "left"};
export const disconnected = {type: "peerLeft", reason: "disconnected"};

/** The page of a client. Without a storage it is a new tab. */
export class Tab {
  events = [];
  connections = [];
  links = [];
  name = "First name";
  /** createLink throws, as for an ICE server that the browser refuses. */
  refusesLinks = false;
  #ids = 0;
  #isGone = false;

  constructor({clock = new Clock(), storage = new TabStorage()} = {}) {
    this.clock = clock;
    this.storage = storage;
    // The timers of a page that is gone do not run.
    const timers = {
      ...clock.timers,
      setTimeout: (run, milliseconds) => clock.timers.setTimeout(() => {
        if (!this.#isGone) run();
      }, milliseconds),
    };
    const emit = (event) => this.events.push(event);
    this.engine = createEngine({
      deviceId: "own-device",
      autoDownload: false,
      store: new MemStore(clock),
      emit,
      hash: async () => "0".repeat(64),
      random: (bytes) => crypto.getRandomValues(bytes),
      timers,
    });
    this.session = createSession({
      engine: this.engine,
      connect: (config) => {
        const connection = new Connection(config, clock);
        this.connections.push(connection);
        return connection;
      },
      createLink: (config) => {
        if (this.refusesLinks) throw new DOMException("refused", "SyntaxError");
        const link = new Link(config);
        this.links.push(link);
        return link;
      },
      newLinkId: () => (++this.#ids).toString(16).padStart(16, "0"),
      hello: () => ({deviceId: "own-device", name: this.name}),
      now: clock.now,
      timers,
      storage,
      emit,
    });
  }

  /** The page is loaded again in the same tab. */
  reload() {
    this.session.closed();
    this.#isGone = true;
    return new Tab({clock: this.clock, storage: this.storage});
  }

  /** @returns {Connection} the newest connection */
  get server() {
    return this.connections.at(-1);
  }

  /** @returns {Link} the newest link */
  get link() {
    return this.links.at(-1);
  }

  /** Compares the events since the last call. */
  expect(...events) {
    equal(this.events.splice(0), events);
  }

  /** Compares what the server got on the newest connection since the last call. */
  expectSent(...messages) {
    equal(this.server.take(), messages);
  }

  async pass(milliseconds) {
    await this.clock.pass(milliseconds);
  }

  // The usual steps. They forget the events and messages before their end.

  async #forget() {
    await settle();
    this.events = [];
    for (const connection of this.connections) connection.take();
  }

  /** Starts a host that has its code. */
  async hosting() {
    this.session.host();
    await this.server.welcome();
    await this.server.receive({type: "code", code, token: "code-token"});
    await this.#forget();
  }

  /** The server has paired this client with a device. */
  async paired(device, token) {
    const {deviceId, peerName: name, lan} = device;
    const role = token ? "guest" : "host";
    await this.server.receive({type: "paired", role, peer: {deviceId, name}, lan, token});
  }

  /** Starts a guest whose join has succeeded. */
  async joined() {
    this.session.join(code);
    await this.server.welcome();
    await this.paired(host, "token-1");
    await this.#forget();
  }

  /** Starts a guest with an open link. */
  async linkedGuest() {
    await this.joined();
    await this.link.open();
    await this.#forget();
  }

  /** Starts a host with an open link. */
  async linkedHost() {
    await this.hosting();
    await this.paired(guest);
    await this.offered("00000000000000aa");
    await this.link.open();
    await this.#forget();
  }

  /** The guest offers a link to this host. */
  async offered(id) {
    await this.server.receive({type: "signal", data: offerOf(id)});
  }
}

/** A guest whose link is lost and whose host is gone. Its join has no answer yet. */
export async function reconnectingGuest() {
  const tab = new Tab();
  await tab.linkedGuest();
  await tab.server.receive(disconnected);
  await tab.link.lose();
  tab.expect(reconnecting(host));
  tab.expectSent(join("token-1"));
  return tab;
}
