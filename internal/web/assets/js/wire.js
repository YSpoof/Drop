// The wire protocols of Drop, as the Go packages signaling, transfer and rtc
// define them: signaling messages, control messages between peers, negotiation
// messages and data frames.

/** @type {number} The version of the signaling and of the peer protocol. */
export const protocolVersion = 2;

/** @type {number} The number of decimal digits of a pairing code. */
export const codeLength = 4;
/** @type {number} The largest signaling message a client may send, in bytes. */
export const maxSignalingSize = 16 << 10;
/** @type {number} How often a client sends ping, in milliseconds. */
export const pingInterval = 15_000;
/**
 * A frozen map in which each of the keys stands for itself.
 *
 * @template {string} K
 * @param {...K} keys
 * @returns {Readonly<{[P in K]: P}>}
 */
const names = (...keys) => Object.freeze(/** @type {any} */ (Object.fromEntries(keys.map((key) => [key, key]))));

/** Kinds of hello. */
export const clientKinds = names("web", "cli", "desktop");
/** Reasons of hostFailed. */
export const hostReasons = names("unavailable");
/** Reasons of joinFailed. */
export const joinReasons = names("invalid", "away", "busy", "state", "rateLimited");
/** Roles of paired. */
export const roles = names("host", "guest");
/** Reasons of peerLeft. */
export const peerLeftReasons = names("left", "disconnected");

/** @type {number} The most content bytes a sender may be ahead of the last credit. */
export const windowSize = 8 << 20;
/** @type {number} How many bytes a receiver may dispose of before the next credit. */
export const creditStep = 1 << 20;
/** @type {number} The largest control message, in bytes of UTF-8. */
export const maxControlSize = 64 << 10;
/** @type {number} The longest text of a text item, in bytes of UTF-8. */
export const maxTextSize = 16 << 10;
/** @type {number} How many first bytes of a file its head hash covers. */
export const headSize = 64 << 10;
/** @type {number} The number of hexadecimal digits of an item or session identifier. */
export const idLength = 32;
/** Item kinds of an offer. */
export const itemKinds = names("file", "text");
/** Reasons of fail. */
export const failReasons = names("read", "changed", "write", "space", "size", "name", "inUse", "protocol");

/** @type {number} The length of the stream number of a data frame. */
export const frameHeaderSize = 4;
/** @type {number} The largest frame for a peer that states no maximum. */
export const defaultFrameSize = 64 << 10;
/** @type {number} The largest frame for any peer. */
export const maxFrameSize = 256 << 10;

/** @type {unique symbol} A decode function returns it for a message that is not valid. */
export const invalid = Symbol("invalid");
/** @type {unique symbol} A decode function returns it for an unknown type. */
export const unknownType = Symbol("unknownType");

// A check returns the value it accepts and throws on any other. An absent field
// is checked as undefined, and a check that returns undefined leaves it out.
function demand(ok) {
  if (!ok) throw new TypeError("wire: invalid message");
}
const that = (test) => (value) => {
  demand(test(value));
  return value;
};
const string = that((value) => typeof value === "string");
const filled = that((value) => typeof value === "string" && value !== "");
const boolean = that((value) => typeof value === "boolean");
const matching = (pattern) => that((value) => typeof value === "string" && pattern.test(value));
// Two deliberate deviations from Go, which no known sender runs into. JSON.parse
// drops the spelling of a number, so 1.0, 1e3 and 9007199254740991.4, which it
// rounds, pass as integers, where Go refuses them. Go takes integers above 2^53-1
// in the signaling fields and in v of a peer hello, which are refused here.
const integer = (min, max = Number.MAX_SAFE_INTEGER) =>
  that((value) => Number.isSafeInteger(value) && value >= min && value <= max);
const anyInteger = integer(-Number.MAX_SAFE_INTEGER);
const isObject = (value) => typeof value === "object" && value !== null && !Array.isArray(value);
const object = (fields) => (value) => {
  demand(isObject(value));
  const checked = {};
  for (const [name, check] of Object.entries(fields)) {
    const result = check(value[name]);
    if (result !== undefined) checked[name] = result;
  }
  return checked;
};
const list = (check) => (value) => {
  demand(Array.isArray(value));
  return value.map(check);
};

// Signaling: an absent or null field is its zero value, as in Go, and an
// optional one that holds its zero value is left out.
const zeroed = (check, zero) => (value) => check(value ?? zero);
const omitZero = (check, zero) => (value) => (value ?? zero) === zero ? undefined : check(value);
const str = zeroed(string, "");
const num = zeroed(anyInteger, 0);
const optionalStr = omitZero(string, "");
const iceServer = object({urls: zeroed(list(str), []), username: optionalStr, credential: optionalStr});
const nothing = object({});

const signalingMessages = {
  hello: object({v: num, kind: str, version: str, deviceId: str, name: str, publicIpv4: optionalStr}),
  welcome: object({version: str, clientVersion: num, iceServers: zeroed(list(zeroed(iceServer, {})), [])}),
  unsupported: object({v: num}),
  host: object({code: optionalStr, token: optionalStr}),
  unhost: nothing,
  code: object({code: str, token: str}),
  hostFailed: object({reason: str}),
  join: object({code: str, token: optionalStr}),
  joinFailed: object({reason: str, retryAfter: omitZero(anyInteger, 0)}),
  paired: object({
    role: str,
    peer: zeroed(object({deviceId: str, name: str}), {}),
    lan: zeroed(boolean, false),
    token: optionalStr,
  }),
  signal: object({data: (value) => value ?? null}),
  leave: nothing,
  peerLeft: object({reason: str}),
  replaced: nothing,
  ping: nothing,
  pong: nothing,
};

// Control messages: every field but the stream of a fail is required.
const utf8Length = (text) => new TextEncoder().encode(text).length;
const id = matching(/^[0-9a-f]{32}$/);
const count = integer(0);
const stream = integer(1, 0xffff_ffff);
const byId = object({id});
const hello = object({v: anyInteger, deviceId: matching(/^[A-Za-z0-9_-]{1,64}$/), sessionId: id});
// Another version may define the other fields otherwise.
const otherHello = object({v: anyInteger, deviceId: str, sessionId: str});
const offers = {
  file: object({
    kind: string,
    id,
    name: string,
    size: count,
    mtime: anyInteger,
    head: matching(/^[0-9a-f]{64}$/),
  }),
  text: object({
    kind: string,
    id,
    text: that((value) => filled(value) && utf8Length(value) <= maxTextSize),
  }),
};

const controlMessages = {
  hello: (message) => (message.v === protocolVersion ? hello : otherHello)(message),
  offer: (message) => {
    demand(Object.hasOwn(offers, message.kind));
    return offers[message.kind](message);
  },
  offersEnd: nothing,
  withdraw: byId,
  pull: object({items: list(object({id, offset: count, stream}))}),
  credit: object({bytes: count}),
  ack: byId,
  stop: byId,
  decline: byId,
  fail: object({id, reason: string, stream: (value) => value === undefined ? value : stream(value)}),
  bye: nothing,
};

// Negotiation: the fields of RTCSessionDescriptionInit and RTCIceCandidateInit.
const linkId = matching(/^[0-9a-f]{16}$/);
const nullable = (check) => (value) => value === undefined || value === null ? value : check(value);
const sdpType = (value) => {
  const type = string(value).toLowerCase();
  demand(type === "offer" || type === "answer");
  return type;
};

const negotiationMessages = {
  description: object({link: linkId, description: object({type: sdpType, sdp: filled})}),
  candidate: object({
    link: linkId,
    candidate: object({
      // An empty candidate marks the end of candidates, which is not signaled.
      candidate: filled,
      sdpMid: nullable(string),
      sdpMLineIndex: nullable(integer(0, 0xffff)),
      usernameFragment: nullable(string),
    }),
  }),
};

// Go refuses a lone surrogate, which is no UTF-8. This serves as the reviver of
// JSON.parse and as the replacer of JSON.stringify.
function wellFormed(key, value) {
  demand(key.isWellFormed() && (typeof value !== "string" || value.isWellFormed()));
  return value;
}

// Go also refuses an object that names a field twice, where JSON.parse keeps the
// last one. The text has to be valid JSON.
function hasUniqueNames(text) {
  const open = [];
  for (const [token, name, colon] of text.matchAll(/("[^"\\]*(?:\\.[^"\\]*)*")(\s*:)?|[{}]/g)) {
    if (token === "{") {
      open.push(new Set());
    } else if (token === "}") {
      open.pop();
    } else if (colon) {
      const field = JSON.parse(name);
      if (open.at(-1).has(field)) return false;
      open.at(-1).add(field);
    }
  }
  return true;
}

function decode(messages, text) {
  try {
    const value = JSON.parse(text, wellFormed);
    demand(hasUniqueNames(text));
    if (value === null) return unknownType;
    demand(isObject(value));
    const type = string(value.type ?? "");
    return Object.hasOwn(messages, type) ? {type, ...messages[type](value)} : unknownType;
  } catch {
    return invalid;
  }
}

// The wire form holds the type first and only the fields of the message.
function encode(messages, message) {
  const {type} = message;
  demand(Object.hasOwn(messages, type));
  return JSON.stringify({type, ...messages[type](message)}, wellFormed);
}

/**
 * A message of any of the three protocols.
 *
 * @typedef {{type: string, [field: string]: any}} Message
 */

/** @param {Message} message @returns {string} */
export const encodeSignaling = (message) => encode(signalingMessages, message);

/** @param {string} text @returns {Message | typeof invalid | typeof unknownType} */
export const decodeSignaling = (text) => decode(signalingMessages, text);

/** @param {Message} message @returns {string} */
export function encodeControl(message) {
  const text = encode(controlMessages, message);
  demand(utf8Length(text) <= maxControlSize);
  return text;
}

/** @param {string} text @returns {Message | typeof invalid | typeof unknownType} */
export function decodeControl(text) {
  if (utf8Length(text) > maxControlSize) return invalid;
  const message = decode(controlMessages, text);
  // The name of a file offer stays as the peer sent it: see cleanName.
  if (message.kind === itemKinds.text) message.text = cleanText(message.text);
  return message;
}

/** @param {Message} message @returns {string} */
export const encodeNegotiation = (message) => encode(negotiationMessages, message);

/** @param {string} text @returns {Message | typeof invalid | typeof unknownType} */
export const decodeNegotiation = (text) => decode(negotiationMessages, text);

// How many items of the longest possible form fit into one pull message.
const maxPullItems = 744;

/**
 * Puts items, in their order, into as many pull messages as needed for each to
 * stay within maxControlSize.
 *
 * @param {{id: string, offset: number, stream: number}[]} items
 * @returns {{type: "pull", items: {id: string, offset: number, stream: number}[]}[]}
 */
export function splitPull(items) {
  const pulls = [];
  for (let start = 0; start < items.length; start += maxPullItems) {
    pulls.push({type: "pull", items: items.slice(start, start + maxPullItems)});
  }
  return pulls;
}

/**
 * Removes the control characters that a text item must not hold: all but tab,
 * line feed and carriage return.
 *
 * @param {string} text
 * @returns {string}
 */
export function cleanText(text) {
  return text.replace(/[^\P{Cc}\t\n\r]/gu, "");
}

/**
 * Reports whether code has the form of a pairing code.
 *
 * @param {string} code
 * @returns {boolean}
 */
export function validCode(code) {
  return typeof code === "string" && /^[0-9]{4}$/.test(code);
}

/**
 * Writes the stream number into the first frameHeaderSize bytes of frame.
 *
 * @param {Uint8Array} frame
 * @param {number} stream
 */
export function putFrameHeader(frame, stream) {
  new DataView(frame.buffer, frame.byteOffset, frame.byteLength).setUint32(0, stream);
}

/**
 * Returns the frame that marks the end of a stream.
 *
 * @param {number} stream
 * @returns {Uint8Array<ArrayBuffer>}
 */
export function endFrame(stream) {
  const frame = new Uint8Array(frameHeaderSize);
  putFrameHeader(frame, stream);
  return frame;
}

/**
 * Splits a frame into its stream number and its content, which shares the
 * memory of data and is empty at the end of the stream. It returns null for a
 * message that is no binary data or too short to be a frame.
 *
 * @param {ArrayBuffer | Uint8Array} data
 * @returns {{stream: number, content: Uint8Array} | null}
 */
export function parseFrame(data) {
  // new Uint8Array reads a string, as a text message arrives, as a length.
  if (!(data instanceof ArrayBuffer || data instanceof Uint8Array)) return null;
  const frame = data instanceof Uint8Array ? data : new Uint8Array(data);
  if (frame.length < frameHeaderSize) return null;
  const header = new DataView(frame.buffer, frame.byteOffset, frameHeaderSize);
  return {stream: header.getUint32(0), content: frame.subarray(frameHeaderSize)};
}

/**
 * Returns the largest frame, header included, for a peer with the given maximum
 * message size. It is 0 or absent when the peer states none, and Infinity when
 * it has no limit. The result always has room for one content byte.
 *
 * @param {number} [peerMax]
 * @returns {number}
 */
export function frameSize(peerMax) {
  if (!peerMax) return defaultFrameSize;
  return Math.max(frameHeaderSize + 1, Math.min(Math.floor(peerMax), maxFrameSize));
}
