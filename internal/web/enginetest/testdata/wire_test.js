import {equal, throws} from "../harness/assert.js";
import * as wire from "../js/wire.js";

const {invalid, unknownType} = wire;
const id = "0cc175b9c0f1b6a831c399e269772661";
const head = "0a".repeat(32);
const link = "00000000000000aa";
const max = Number.MAX_SAFE_INTEGER;
const absent = Symbol("absent");

const vectors = async (name) => (await fetch(`/vectors/${name}.json`)).json();
const hex = (bytes) => [...bytes].map((byte) => byte.toString(16).padStart(2, "0")).join("");
const unhex = (text) => Uint8Array.from(text.match(/../g), (byte) => Number.parseInt(byte, 16));
const length = (text) => new TextEncoder().encode(text).length;

// Returns a copy of object with one field set, or removed when value is absent.
function withField(object, name, value) {
  const copy = {...object, [name]: value};
  if (value === absent) delete copy[name];
  return copy;
}

function roundTrip(decode, encode, value) {
  const message = decode(JSON.stringify(value));
  equal(typeof message, "object");
  const text = encode(message);
  equal(text.startsWith(`{"type":"${value.type}"`), true);
  equal(JSON.parse(text), value);
}

// Changes one field of a valid message at a time. Each of the required fields
// must be there and not be null, each bad value is refused, and each good one
// accepted.
async function checkFields(decode, encode, message, {required = [], bad = {}, good = {}}) {
  const decoded = (name, value) => decode(JSON.stringify(withField(message, name, value)));
  equal(typeof decode(JSON.stringify(message)), "object");
  for (const name of required) {
    for (const value of [absent, null]) {
      equal([name, value === null, decoded(name, value)], [name, value === null, invalid]);
    }
  }
  for (const [name, values] of Object.entries(bad)) {
    for (const value of values) {
      equal([name, value, decoded(name, value)], [name, value, invalid]);
      await throws(() => encode(withField(message, name, value)), /invalid message/);
    }
  }
  for (const [name, values] of Object.entries(good)) {
    for (const value of values) {
      equal([name, value, typeof decoded(name, value)], [name, value, "object"]);
    }
  }
}

const badIds = ["", id.slice(1), `${id}0`, id.toUpperCase(), `g${id.slice(1)}`, `${id.slice(1)}\n`, 1, [id]];
const badCounts = [-1, max + 1, 1.5, "1"];
const badStreams = [0, -1, 2 ** 32, 1.5, "1"];

export const tests = {
  async signalingVectors() {
    const examples = await vectors("signaling");
    const types = new Set();
    for (const {json} of examples) {
      roundTrip(wire.decodeSignaling, wire.encodeSignaling, json);
      types.add(json.type);
    }
    equal(types.size, 16);
  },

  async controlVectors() {
    const {messages} = await vectors("transfer");
    const types = new Set();
    for (const {json} of messages) {
      roundTrip(wire.decodeControl, wire.encodeControl, json);
      types.add(json.type);
    }
    equal(types.size, 11);
  },

  async frameVectors() {
    const {frames} = await vectors("transfer");
    equal(frames.length > 0, true);
    for (const {stream, hex: expected} of frames) {
      const bytes = unhex(expected);
      const parsed = wire.parseFrame(bytes);
      equal(parsed.stream, stream);
      const frame = new Uint8Array(4 + parsed.content.length);
      wire.putFrameHeader(frame, stream);
      frame.set(parsed.content, 4);
      equal(hex(frame), expected);
      equal(wire.parseFrame(bytes.buffer), parsed);
    }
  },

  async negotiationVectors() {
    const examples = Object.values(await vectors("signals"));
    equal(examples.length >= 3, true);
    for (const json of examples) roundTrip(wire.decodeNegotiation, wire.encodeNegotiation, json);
  },

  // What holds for the JSON of every protocol.
  async messageFormat() {
    for (const decode of [wire.decodeSignaling, wire.decodeControl, wire.decodeNegotiation]) {
      for (const text of [
        '{"type":', "hello", "", '["bye"]', '"bye"', "2", '{"type":2}', '{"type":"bye"}{}', '\ufeff{}',
        '{"type":"ping","a":1,"a":2}', '{"type":"ping","a":[{"b":{},"\\u0062":1}]}',
        '{"type":"ping","a":"\\ud800"}', '{"type":"ping","\\udc00":1}', "{\"type\":\"ping\",\"a\":\"\ud800\"}",
      ]) {
        equal([text, decode(text)], [text, invalid]);
      }
      for (const text of ["{}", "null", '{"type":null}', '{"type":"somethingNew"}', '{"type":"constructor"}',
        '{"type":"__proto__"}', '{"type":"toString","a":{"a":1},"b":[{"a":"a:"},{"a":"{"}],"c":"\\"a\\":"}']) {
        equal([text, decode(text)], [text, unknownType]);
      }
    }
    equal(wire.decodeControl(new ArrayBuffer(8)), invalid);
    for (const type of ["somethingNew", "constructor", undefined]) {
      await throws(() => wire.encodeControl({type}), /invalid message/);
    }
  },

  // The deliberate deviations from Go: see the number check of wire.js.
  numberSpelling() {
    for (const [spelled, value] of [["1.0", 1], ["1e3", 1000], ["9007199254740991.4", max]]) {
      equal([spelled, wire.decodeControl(`{"type":"credit","bytes":${spelled}}`)],
        [spelled, {type: "credit", bytes: value}]);
    }
    const huge = "9007199254740992";
    equal(wire.decodeControl(`{"type":"hello","v":${huge}}`), invalid);
    for (const text of [
      `{"type":"hello","v":${huge}}`, `{"type":"welcome","clientVersion":${huge}}`,
      `{"type":"unsupported","v":${huge}}`, `{"type":"joinFailed","retryAfter":${huge}}`,
    ]) {
      equal([text, wire.decodeSignaling(text)], [text, invalid]);
    }
  },

  unknownFields() {
    equal(wire.decodeControl(`{"extra":{"a":[1]},"kind":5,"stream":0,"type":"ack","id":"${id}"}`), {type: "ack", id});
    equal(wire.decodeSignaling('{"type":"join","code":"4821","Code":1}'), {type: "join", code: "4821"});
    equal(wire.decodeControl(`{"type":"pull","items":[{"id":"${id}","offset":0,"stream":1,"x":true}]}`),
      {type: "pull", items: [{id, offset: 0, stream: 1}]});
    equal(wire.decodeControl('{"type":"credit","Bytes":1}'), invalid);
    equal(wire.encodeControl({type: "ack", id, path: "/home/a"}), `{"type":"ack","id":"${id}"}`);
  },

  signalingFields() {
    const decode = (value) => wire.decodeSignaling(JSON.stringify(value));
    equal(decode({type: "hello"}), {type: "hello", v: 0, kind: "", version: "", deviceId: "", name: ""});
    equal(decode({type: "welcome", iceServers: null}), {type: "welcome", version: "", clientVersion: 0, iceServers: []});
    equal(decode({type: "welcome", iceServers: [null, {urls: [null]}]}).iceServers, [{urls: []}, {urls: [""]}]);
    equal(decode({type: "paired", peer: null}),
      {type: "paired", role: "", peer: {deviceId: "", name: ""}, lan: false});
    equal(decode({type: "host", code: "", token: null}), {type: "host"});
    equal(decode({type: "joinFailed", reason: "away", retryAfter: 0}), {type: "joinFailed", reason: "away"});
    equal(decode({type: "signal"}), {type: "signal", data: null});
    equal(decode({type: "signal", data: [1.5, {a: null}]}), {type: "signal", data: [1.5, {a: null}]});
    const wrong = {
      hello: {v: "2", kind: 1, version: 1, deviceId: 1, name: {}, publicIpv4: 0},
      welcome: {version: 1, clientVersion: 1.5, iceServers: {}},
      unsupported: {v: max + 1},
      host: {code: 4821, token: false},
      code: {code: 1, token: 1},
      hostFailed: {reason: 1},
      join: {code: 4821, token: 0},
      joinFailed: {reason: 1, retryAfter: "60"},
      paired: {role: 1, peer: "a", lan: "true", token: 1},
      peerLeft: {reason: []},
    };
    for (const [type, fields] of Object.entries(wrong)) {
      for (const [name, value] of Object.entries(fields)) {
        equal([type, name, decode({type, [name]: value})], [type, name, invalid]);
      }
    }
    equal(decode({type: "welcome", iceServers: [{urls: "stun:a"}]}), invalid);
    equal(decode({type: "welcome", iceServers: [{urls: [1]}]}), invalid);
    equal(decode({type: "paired", peer: {name: 1}}), invalid);
  },

  async helloFields() {
    const hello = {type: "hello", v: 2, deviceId: "d", sessionId: id};
    await checkFields(wire.decodeControl, wire.encodeControl, hello, {
      required: ["v", "deviceId", "sessionId"],
      bad: {v: ["2", 2.5], deviceId: ["", "a b", "a".repeat(65), 1], sessionId: badIds},
      good: {deviceId: ["a".repeat(64), "A_-9"]},
    });
    const newer = (fields) => wire.decodeControl(JSON.stringify({type: "hello", v: 3, ...fields}));
    equal(newer({}), {type: "hello", v: 3, deviceId: "", sessionId: ""});
    equal(newer({deviceId: "a b", sessionId: "x"}), {type: "hello", v: 3, deviceId: "a b", sessionId: "x"});
    equal(newer({deviceId: 1}), invalid);
  },

  async offerFields() {
    const file = {type: "offer", kind: "file", id, name: "a", size: 1, mtime: 1, head};
    await checkFields(wire.decodeControl, wire.encodeControl, file, {
      required: ["kind", "id", "name", "size", "mtime", "head"],
      bad: {
        kind: ["folder", "", 1, ["file"], "constructor"],
        id: badIds,
        name: [1],
        size: badCounts,
        mtime: [max + 1, -max - 1, 1.5, "1"],
        head: ["", head.slice(2), `${head}0a`, head.toUpperCase(), id],
      },
      good: {name: ["", "a".repeat(1025), "../x"], size: [0, max], mtime: [0, -1, max, -max]},
    });
    const text = {type: "offer", kind: "text", id, text: "a"};
    await checkFields(wire.decodeControl, wire.encodeControl, text, {
      required: ["kind", "id", "text"],
      bad: {id: badIds, text: ["", "a".repeat(wire.maxTextSize + 1), "é".repeat(wire.maxTextSize / 2 + 1), 1]},
      good: {text: ["a".repeat(wire.maxTextSize), "é".repeat(wire.maxTextSize / 2)]},
    });
    const cleaned = (value) => wire.decodeControl(JSON.stringify({...text, text: value})).text;
    equal(cleaned("a\u001b[2Jb\u0000\u007f\u009b\t\r\n é\u202e"), "a[2Jb\t\r\n é\u202e");
    equal(cleaned("\u0001"), "");
    equal(wire.cleanText("a\x00\x08\x0b\x1f\x7f\u0085\u009fb"), "ab");
  },

  async itemFields() {
    for (const type of ["withdraw", "ack", "stop", "decline"]) {
      await checkFields(wire.decodeControl, wire.encodeControl, {type, id}, {required: ["id"], bad: {id: badIds}});
    }
    await checkFields(wire.decodeControl, wire.encodeControl, {type: "credit", bytes: 1}, {
      required: ["bytes"],
      bad: {bytes: badCounts},
      good: {bytes: [0, max]},
    });
    await checkFields(wire.decodeControl, wire.encodeControl, {type: "fail", id, reason: "read", stream: 1}, {
      required: ["id", "reason"],
      bad: {id: badIds, reason: [1], stream: [...badStreams, null]},
      good: {reason: ["", "melted"], stream: [absent, 2 ** 32 - 1]},
    });
  },

  async pullFields() {
    const item = {id, offset: 0, stream: 1};
    await checkFields(wire.decodeControl, wire.encodeControl, {type: "pull", items: [item]}, {
      required: ["items"],
      bad: {items: [{}, [null], [1], [item, {...item, stream: 0}]]},
      good: {items: [[], [{id, offset: max, stream: 2 ** 32 - 1}]]},
    });
    const pull = (changed) => wire.decodeControl(JSON.stringify({type: "pull", items: [changed]}));
    for (const [name, values] of Object.entries({id: badIds, offset: badCounts, stream: badStreams})) {
      for (const value of [...values, absent, null]) {
        equal([name, value === absent, pull(withField(item, name, value))], [name, value === absent, invalid]);
      }
    }
  },

  async negotiationFields() {
    const {decodeNegotiation: decode, encodeNegotiation: encode} = wire;
    const description = {type: "offer", sdp: "v=0"};
    await checkFields(decode, encode, {type: "description", link, description}, {
      required: ["link", "description"],
      bad: {
        link: [1, "", "aa", `${link}0`, link.toUpperCase()],
        description: [
          "v=0", {sdp: "v=0"}, {type: "offer"}, {type: "offer", sdp: ""}, {type: "pranswer", sdp: "v=0"},
          {type: "rollback", sdp: "v=0"}, {type: "x", sdp: "v=0"},
        ],
      },
    });
    equal(decode(JSON.stringify({type: "description", link, description: {type: "ANSWER", sdp: "v=0"}})).description,
      {type: "answer", sdp: "v=0"});
    const candidate = {candidate: "candidate:1", sdpMid: "0", sdpMLineIndex: 0, usernameFragment: "a"};
    await checkFields(decode, encode, {type: "candidate", link, candidate}, {
      required: ["link", "candidate"],
      bad: {
        candidate: [
          "candidate:1", {}, {candidate: ""}, {candidate: 1}, {...candidate, sdpMid: 0},
          {...candidate, sdpMLineIndex: -1}, {...candidate, sdpMLineIndex: 65536},
          {...candidate, sdpMLineIndex: "0"}, {...candidate, usernameFragment: 1},
        ],
      },
      good: {candidate: [{candidate: "c"}, {candidate: "c", sdpMid: null, sdpMLineIndex: null, usernameFragment: null}]},
    });
    // Platform objects hold their fields on the prototype.
    const ice = new RTCIceCandidate(candidate);
    equal(JSON.parse(encode({type: "candidate", link, candidate: ice})).candidate, candidate);
  },

  async controlMessageSize() {
    const padded = (size, padding = "a") => {
      const count = Math.floor((size - length('{"type":"bye","pad":""}')) / length(padding));
      const text = `{"type":"bye","pad":"${padding.repeat(count)}"}`;
      return text.replace('"}', `${"a".repeat(size - length(text))}"}`);
    };
    for (const padding of ["a", "é"]) {
      equal(length(padded(65536, padding)), 65536);
      equal(wire.decodeControl(padded(65536, padding)), {type: "bye"});
      equal(wire.decodeControl(padded(65537, padding)), invalid);
    }
    const offer = {type: "offer", kind: "file", id, name: '"'.repeat(wire.maxControlSize / 2), size: 0, mtime: 0, head};
    await throws(() => wire.encodeControl(offer), /invalid message/);
    await throws(() => wire.encodeControl({...offer, name: "\ud800"}), /invalid message/);
  },

  // 744 items of the longest form fit into one message, whatever the form of
  // the items at hand, as in Go.
  splitPull() {
    const items = Array.from({length: 5000}, (_, i) => ({
      id: i.toString(16).padStart(32, "0"),
      offset: max,
      stream: 2 ** 32 - 1 - i,
    }));
    const pulls = wire.splitPull(items);
    equal(pulls.map((pull) => pull.items.length), [744, 744, 744, 744, 744, 744, 536]);
    const got = pulls.flatMap((pull) => {
      const text = wire.encodeControl(pull);
      equal(length(text) <= 65536, true);
      return wire.decodeControl(text).items;
    });
    equal(got, items);
    equal(wire.splitPull(items.map((item) => ({...item, offset: 0, stream: 1})))[0].items.length, 744);
    equal(wire.splitPull(items.slice(0, 744)).length, 1);
    equal(wire.splitPull(items.slice(0, 745)).length, 2);
    equal(wire.splitPull([]), []);
  },

  dataFrames() {
    const frame = new Uint8Array(7);
    wire.putFrameHeader(frame, 7);
    frame.set([0x61, 0x62, 0x63], 4);
    equal(hex(frame), "00000007616263");
    equal(hex(wire.endFrame(7)), "00000007");
    equal(wire.parseFrame(wire.endFrame(7)), {stream: 7, content: new Uint8Array()});
    for (const short of [new ArrayBuffer(0), new Uint8Array(3)]) equal(wire.parseFrame(short), null);

    // A frame inside a longer buffer, of which the content is a view.
    const buffer = new Uint8Array(12);
    const inner = buffer.subarray(3, 10);
    wire.putFrameHeader(inner, 2 ** 32 - 1);
    const parsed = wire.parseFrame(inner);
    equal(parsed.stream, 2 ** 32 - 1);
    equal([parsed.content.buffer === buffer.buffer, parsed.content.byteOffset, parsed.content.length], [true, 7, 3]);
    equal(wire.parseFrame(buffer.buffer).content.buffer === buffer.buffer, true);
  },

  // A text message on the data channel arrives as a string, which new Uint8Array
  // would take for a length.
  noFrame() {
    for (const data of [
      "", "-1", "2000000000", "abcdefgh", -1, 8, null, undefined, {}, {length: 8}, [0, 0, 0, 1],
      new DataView(new ArrayBuffer(8)), new Uint32Array(2), new Blob(["abcdefgh"]),
    ]) {
      equal([String(data), wire.parseFrame(data)], [String(data), null]);
    }
  },

  frameSize() {
    for (const [peerMax, size] of [
      [undefined, 65536], [null, 65536], [0, 65536], [Number.NaN, 65536],
      [1, 5], [4, 5], [5, 5], [1200, 1200], [65535, 65535], [65536, 65536],
      [262144, 262144], [262145, 262144], [1073741823, 262144], [Infinity, 262144],
    ]) {
      equal([peerMax, wire.frameSize(peerMax)], [peerMax, size]);
    }
  },

  constants() {
    equal([wire.protocolVersion, wire.windowSize, wire.creditStep, wire.maxControlSize, wire.maxTextSize],
      [2, 8 * 1024 * 1024, 1024 * 1024, 65536, 16384]);
    equal([wire.headSize, wire.idLength, wire.frameHeaderSize, wire.defaultFrameSize, wire.maxFrameSize],
      [65536, 32, 4, 65536, 262144]);
    equal([wire.codeLength, wire.maxSignalingSize, wire.pingInterval], [4, 16384, 15000]);
    for (const names of [
      wire.clientKinds, wire.hostReasons, wire.joinReasons, wire.roles, wire.peerLeftReasons, wire.itemKinds,
      wire.failReasons,
    ]) {
      equal(Object.isFrozen(names) && Object.entries(names).every(([key, value]) => key === value), true);
    }
    equal(["0482", "482", "04821", "04a2", "١٢٣٤", "0482\n", 1234].map(wire.validCode),
      [true, false, false, false, false, false, false]);
  },
};
