// Two engines that send to each other while their users, their stores and the
// link do random things. The seed is in the address of the page. The browser
// decides when a file is read, so a seed gives the same steps, but not always
// the same order of all events.

import {equal} from "../harness/assert.js";
import {decodeControl} from "../js/wire.js";
import {createClock, memLinks, settle, turn} from "./memLink.js";
import {MemStore} from "./memStore.js";
import {brokenFile, bytes, equalBytes, file, KiB, MiB, Subject} from "./scriptPeer.js";

export const timeout = 240_000;

const seed = Number(new URLSearchParams(location.search).get("seed") ?? 1);
const steps = 1000;
const mostItems = 25;

function randomFrom(start) {
  let state = start >>> 0;
  const next = () => {
    state = (state + 0x6d2b79f5) >>> 0;
    let t = Math.imul(state ^ (state >>> 15), state | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 2 ** 32;
  };
  const below = (limit) => Math.floor(next() * limit);
  return {below, chance: (part) => next() < part, pick: (list) => list[below(list.length)]};
}

const random = randomFrom(seed);
const contents = new Map(); // the bytes of every file by its name
const files = new Map(); // every file by its name

// A device with its user: the lists show what the events of its engine say.
class Side {
  own = new Map();
  received = new Map();
  chosen = new Map(); // the files of the user by name, also those not in the list
  added = []; // the names that are being added
  resumed = 0; // pulls with an offset
  refused = new Set(); // the names that were stopped, declined or failed
  linked = false;

  constructor(name, clock) {
    this.name = name;
    this.clock = clock;
    this.store = new MemStore(clock);
    this.start();
  }

  start() {
    this.own.clear();
    this.received.clear();
    this.refused.clear();
    const subject = new Subject({
      store: this.store, clock: this.clock, deviceId: `device-${this.name}`, autoDownload: random.chance(0.3),
    });
    this.engine = subject.engine;
    subject.events.push = (event) => {
      if (subject.engine === this.engine) this.show(event);
    };
  }

  show(event) {
    const {type, id, state, reason, replaces} = event;
    const list = type.startsWith("own") ? this.own : this.received;
    switch (type) {
      case "ownItem":
        list.set(id, {...event, state: "offered"});
        break;
      case "offerReceived":
        equal(list.has(id), false);
        if (replaces) equal(list.delete(replaces), true);
        // The user pulled it, or it continues an earlier pull.
        list.set(id, {...event, state: "available", wanted: replaces !== undefined});
        break;
      case "ownState":
      case "receivedState":
        equal(list.has(id), true);
        if (list === this.received) this.checkWish(list.get(id), state, reason);
        Object.assign(list.get(id), {state, reason});
        break;
      case "ownItemRemoved":
      case "offerRemoved":
        equal(list.delete(id), true);
        break;
      default:
    }
  }

  // Remembers what the user refused and what failed. Only the user may pull that
  // again.
  checkWish(item, state, reason) {
    if (state === "pulled") {
      if (this.refused.has(item.name) && !item.wanted) {
        throw new Error(`${JSON.stringify(item)} is pulled against the wish of the user`);
      }
      item.wanted = true;
    } else if (["available", "dismissed", "failed"].includes(state) && item.state !== "done") {
      if (reason === "sessionEnded") return;
      item.wanted = false;
      if (reason !== "changed") this.refused.add(item.name);
    }
  }

  pull(ids) {
    for (const item of ids.map((id) => this.received.get(id))) {
      if (!["available", "failed"].includes(item.state)) continue;
      item.wanted = true;
      this.refused.delete(item.name);
    }
    this.engine.pull(ids);
  }

  // Adds a new file, or one that is not in the list any more.
  add() {
    if (this.own.size >= mostItems) return;
    const listed = new Set(Array.from(this.own.values(), ({name}) => name));
    const earlier = [...this.chosen.keys()].filter((name) => !listed.has(name));
    const name = random.chance(0.4) && earlier.length > 0 ? random.pick(earlier) : this.choose();
    this.engine.addFiles([{file: this.chosen.get(name), name}]);
    // Not again before it is in the list.
    this.chosen.delete(name);
    this.added.push(name);
  }

  choose() {
    const name = `${this.name}/${contents.size}`;
    const most = random.pick([1, KiB, 200 * KiB, 200 * KiB, 3 * MiB]);
    const data = bytes(random.below(most + 1), contents.size + 1);
    contents.set(name, data);
    const broken = random.chance(0.1) && data.length > 64 * KiB;
    const at = Math.max(64 * KiB, random.below(data.length + 1));
    const error = random.pick(["Error", "NotReadableError"]);
    const one = broken ? brokenFile(name, data, at, error) : file(name, data);
    files.set(name, one);
    this.chosen.set(name, one);
    return name;
  }

  // Files that are in the list now can be added again when they leave it.
  settled() {
    const listed = new Set(Array.from(this.own.values(), ({name}) => name));
    for (const name of this.added.filter((one) => listed.has(one))) this.chosen.set(name, files.get(name));
    this.added = this.added.filter((one) => !listed.has(one));
  }

  /** Some items of a list, also ones that do not allow the command. */
  some(list) {
    const ids = [...list.keys()];
    return ids.filter(() => random.chance(2 / Math.max(ids.length, 2)));
  }

  /** The page is gone and comes back. */
  restart() {
    this.start();
    this.store.crash();
    this.linked = false;
  }
}

function world() {
  const clock = createClock();
  const sides = [new Side("a", clock), new Side("b", clock)];
  const protocolErrors = [];
  let ends = null;

  function connect() {
    if (sides.some(({linked}) => linked)) return;
    ends = memLinks(clock, random.pick([0, 0, 5, 50]));
    ends.forEach((end, i) => {
      const side = sides[i];
      end.frameSize = random.pick([4, 16, 64, 256]) * KiB;
      end.high = random.pick([0, 64 * KiB, 2 * MiB]);
      end.low = end.high / 4;
      const {sendControl} = end;
      end.sendControl = (text) => {
        const {type, reason, items} = decodeControl(text);
        if (type === "pull") side.resumed += items.filter(({offset}) => offset > 0).length;
        if (type === "fail" && reason === "protocol") protocolErrors.push(`${side.name}: ${text}`);
        sendControl.call(end, text);
      };
      side.linked = true;
      const {engine} = side;
      side.engine.serve(end, {
        onOpen: () => {},
        onEnd: () => {
          if (engine === side.engine) side.linked = false;
        },
      });
    });
  }

  function lose() {
    ends?.[0].lose();
  }

  function endSession(side) {
    side.engine.end(random.chance(0.5));
    side.linked = false;
  }

  const actions = [
    [14, (side) => side.add()],
    [2, (side) => side.engine.addText(`text ${random.below(1000)}`)],
    [22, (side) => side.pull(side.some(side.received))],
    [7, (side) => side.engine.stop(side.some(side.received))],
    [4, (side) => side.engine.dismiss(side.some(side.received))],
    [4, (side) => side.engine.remove(side.some(side.own))],
    [2, (side) => side.engine.setAutoDownload(random.chance(0.5))],
    [4, ({store, received}) => {
      const reason = random.pick(["space", "write"]);
      const failure = random.chance(0.3) ? {finish: reason} : {at: random.below(300 * KiB), reason};
      const listed = random.pick([...received.values()]);
      if (listed) store.failures.set(listed.name, failure);
    }],
    [2, ({store}) => store.failures.clear()],
    [2, ({store}) => {
      const slow = random.pick([0, 0, 3]);
      store.delay = () => slow;
    }],
    [3, () => {
      const pipe = random.pick([ends?.[0].control, ends?.[0].data, ends?.[1].control, ends?.[1].data]);
      pipe?.hold();
      clock.timers.setTimeout(() => pipe?.release(), random.below(300));
    }],
    [2, ({store}) => {
      const kind = random.pick(["find", "open", "write", "finish"]);
      store.hold(kind);
      clock.timers.setTimeout(() => store.release(kind), random.below(300));
    }],
    [5, lose],
    [16, connect],
    [1, endSession],
    [1, (side) => {
      // The page dies first, and its peer sees the end of the link.
      side.restart();
      lose();
    }],
  ];
  const total = actions.reduce((sum, [weight]) => sum + weight, 0);

  async function step() {
    let at = random.below(total);
    const [, act] = actions.find(([weight]) => (at -= weight) < 0);
    act(random.pick(sides));
    for (let i = random.below(6); i > 0; i--) await turn();
    if (random.chance(0.25)) {
      // Mostly in the middle of what is going on.
      await clock.pass(random.below(100), random.chance(0.9) ? turn : settle);
    }
    sides.forEach((side) => side.settled());
  }

  // No more disturbance: everything that was pulled comes to its end.
  async function quietEnd() {
    for (const {store} of sides) {
      store.failures.clear();
      store.delay = () => 0;
    }
    await clock.pass(10_000);
    connect();
    await clock.pass(60_000);
    await settle();
  }

  return {sides, step, quietEnd, protocolErrors};
}

const open = {
  own: ["queued", "sending", "sent"],
  received: ["pulled", "receiving", "interrupted"],
};
const waiting = ["offered", "failed"];

// Whether the states of an item are ones that both sides can agree on.
function agree(own, received) {
  if (open.own.includes(own?.state) || open.received.includes(received?.state)) return false;
  if (received?.reason === "sessionEnded") return false;
  switch (received?.state) {
    case "available":
    case "failed":
      return waiting.includes(own?.state) && own.reason !== "changed";
    case "done":
      return !own || own.state === "delivered";
    case "dismissed":
      return !own || ["delivered", "declined"].includes(own.state);
    default:
      // A receiver confirms a finished file that it has listed already.
      return own?.reason === "changed" || own?.state === "delivered";
  }
}

function check(sender, receiver) {
  for (const id of new Set([...sender.own.keys(), ...receiver.received.keys()])) {
    const [own, received] = [sender.own.get(id), receiver.received.get(id)];
    if (!agree(own, received)) throw new Error(`${JSON.stringify(own)} against ${JSON.stringify(received)}`);
    if (received?.state !== "done" || received.kind !== "file") continue;
    equalBytes(receiver.store.finished(id), contents.get(received.name));
  }
  equal(receiver.store.twice, []);
}

export const tests = {
  async twoEngines() {
    try {
      const {sides: [a, b], step, quietEnd, protocolErrors} = world();
      for (let i = 0; i < steps; i++) await step();
      await quietEnd();
      equal([a.linked, b.linked], [true, true]);
      check(a, b);
      check(b, a);
      equal(protocolErrors, []);
      // Without them the test would show little.
      equal(a.resumed + b.resumed > 0, true);
    } catch (error) {
      throw new Error(`seed ${seed}: ${error.message}`, {cause: error});
    }
  },
};
