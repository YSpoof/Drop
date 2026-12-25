// The tests of signaling.js. signaling_test.go serves the endpoints below
// /signaling/ and the real server at /ws.
import {equal} from "../harness/assert.js";
import {connectSignaling} from "../js/signaling.js";
import {encodeSignaling} from "../js/wire.js";

export const timeout = 40_000;

const second = 1000;

const values = (deviceId = "device-1") => ({kind: "web", version: "test", deviceId, name: `Name of ${deviceId}`});

// Connects and records what the connection reports.
function connect(path, {address = "answers", hello = values} = {}) {
  const messages = [];
  const waiting = [];
  const ended = Promise.withResolvers();
  const ends = [];
  const start = performance.now();
  const connection = connectSignaling({
    url: `ws://${location.host}${path}`,
    addressUrl: `${location.origin}/address/${address}`,
    hello,
    onMessage(message) {
      if (waiting.length > 0) waiting.shift()(message);
      else messages.push(message);
    },
    onEnd(reason) {
      ends.push(reason);
      ended.resolve({reason, after: performance.now() - start});
    },
  });
  return {
    ...connection,
    ends,
    ended: ended.promise,
    next() {
      const {promise, resolve} = Promise.withResolvers();
      if (messages.length > 0) resolve(messages.shift());
      else waiting.push(resolve);
      return promise;
    },
    age: () => performance.now() - start,
  };
}

const pause = (milliseconds) => {
  const {promise, resolve} = Promise.withResolvers();
  setTimeout(resolve, milliseconds);
  return promise;
};

function between(value, min, max) {
  if (value < min || value > max) throw new Error(`${value} is not between ${min} and ${max}`);
}

// The echo endpoint answers with the text of the hello as its version.
async function sentHello(address) {
  const connection = connect("/signaling/echo", {address});
  const {version} = await connection.opened;
  const age = connection.age();
  connection.close();
  return {text: version, age};
}

const wireHello = (publicIpv4) => encodeSignaling({type: "hello", v: 2, ...values(), publicIpv4});

// Two paired connections, on which the host reports the address of a service.
async function pair(address) {
  const host = connect("/ws", {address, hello: () => values("host")});
  await host.opened;
  host.send({type: "host"});
  const {code, token} = await host.next();
  const guest = connect("/ws", {hello: () => values("guest")});
  await guest.opened;
  guest.send({type: "join", code});
  return {host, guest, code, token, toHost: await host.next(), toGuest: await guest.next()};
}

export const tests = {
  async welcome() {
    const connection = connect("/ws");
    equal(await connection.opened, {
      version: "server-1",
      clientVersion: 7,
      iceServers: [{urls: ["stun:stun.example:3478"]}, {urls: ["turn:turn.example"], username: "u", credential: "c"}],
    });
    equal(connection.ends, []);
    connection.close();
    connection.close();
    connection.send({type: "ping"});
    connection.ping();
    equal(connection.ends, ["closed"]);
  },

  async pairedMessages() {
    const {host, guest, toHost, toGuest} = await pair("answers");
    equal(toHost, {type: "paired", role: "host", peer: {deviceId: "guest", name: "Name of guest"}, lan: true});
    equal({...toGuest, token: ""}, {
      type: "paired",
      role: "guest",
      peer: {deviceId: "host", name: "Name of host"},
      lan: true,
      token: "",
    });
    const data = {type: "candidate", nested: [1, {a: null}]};
    guest.send({type: "signal", data});
    equal(await host.next(), {type: "signal", data});
    // What was sent before close() still arrives.
    guest.send({type: "leave"});
    guest.close();
    equal(await host.next(), {type: "peerLeft", reason: "left"});
    host.close();
  },

  async addressAnswers() {
    equal((await sentHello("answers")).text, wireHello("203.0.113.7"));
  },

  async addressRefused() {
    for (const address of ["refuses", "resets", "page"]) {
      const {text, age} = await sentHello(address);
      equal(text, wireHello());
      between(age, 0, 2 * second);
    }
    const {host, guest, toHost} = await pair("refuses");
    equal(toHost.lan, false);
    host.close();
    guest.close();
  },

  async addressSilent() {
    const results = await Promise.all([sentHello("silent"), sentHello("stalls")]);
    for (const {text, age} of results) {
      equal(text, wireHello());
      between(age, 2.9 * second, 5 * second);
    }
  },

  async valuesOfEachConnection() {
    let calls = 0;
    const hello = () => values(`device-${++calls}`);
    for (const deviceId of ["device-1", "device-2"]) {
      const connection = connect("/signaling/echo", {hello});
      const {version} = await connection.opened;
      equal(JSON.parse(version).deviceId, deviceId);
      connection.close();
    }
  },

  // The real server refuses this deviceId in the same way as another version.
  async unsupported() {
    const refused = connect("/ws", {hello: () => values("not valid")});
    equal(await refused.opened, null);
    equal((await refused.ended).reason, "unsupported");
    const newer = connect("/signaling/newer");
    equal(await newer.opened, null);
    await pause(200);
    equal(newer.ends, ["unsupported"]);
  },

  async replaced() {
    const {host, guest, code, token} = await pair("answers");
    const second = connect("/ws", {hello: () => values("host")});
    await second.opened;
    second.send({type: "host", code, token});
    equal(await second.next(), {type: "code", code, token});
    equal((await host.ended).reason, "replaced");
    equal(await guest.next(), {type: "peerLeft", reason: "disconnected"});
    await pause(200);
    equal(host.ends, ["replaced"]);
    second.close();
    guest.close();
  },

  async dropped() {
    const connection = connect("/signaling/drops");
    equal((await connection.opened).version, "drops");
    equal((await connection.ended).reason, "lost");
    const refused = connect("/signaling/missing");
    equal(await refused.opened, null);
    equal(refused.ends, ["lost"]);
  },

  async unknownMessages() {
    const connection = connect("/signaling/odd");
    equal((await connection.opened).version, "odd");
    equal(await connection.next(), {type: "peerLeft", reason: "left"});
    connection.close();
  },

  async closedWhileConnecting() {
    const connection = connect("/signaling/hangs");
    connection.close();
    equal(await connection.opened, null);
    await pause(100);
    equal(connection.ends, ["closed"]);
  },

  async connectionLimit() {
    const attempts = [connect("/signaling/hangs"), connect("/signaling/silent")];
    for (const attempt of attempts) {
      equal(await attempt.opened, null);
      const {reason, after} = await attempt.ended;
      equal(reason, "lost");
      between(after, 9.9 * second, 12 * second);
    }
  },

  // The server answers the first ping only. The next one goes out 15 seconds
  // after this answer. The connection to the real server goes on meanwhile.
  async silentServer() {
    const real = connect("/ws");
    await real.opened;
    const checked = connect("/signaling/deaf?pongs=0");
    await checked.opened;
    const checkedAt = checked.age();
    checked.ping();
    checked.ping();
    const connection = connect("/signaling/deaf?pongs=1");
    await connection.opened;
    connection.ping();

    const first = await checked.ended;
    equal(first.reason, "lost");
    between(first.after - checkedAt, 4.9 * second, 7 * second);
    const {reason, after} = await connection.ended;
    equal(reason, "lost");
    between(after, 19.9 * second, 24 * second);
    equal(real.ends, []);
    real.close();
  },
};
