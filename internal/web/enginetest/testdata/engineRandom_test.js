// Two engines that send to each other while their users, their browsers and
// the link do random things. The seed is in the address of the page. The browser
// decides when a file is read, so a seed gives the same steps, but not always
// the same order of all events.

import {equal} from "../harness/assert.js";
import {decodeControl, frameHeaderSize} from "../js/wire.js";
import {createDownloadDouble} from "./downloadDouble.js";
import {createClock, memLinks, settle, turn} from "./memLink.js";
import {brokenFile, bytes, equalBytes, file, KiB, MiB, Subject} from "./scriptPeer.js";

export const timeout = 240_000;

const seed = Number(new URLSearchParams(location.search).get("seed") ?? 1);
const steps = 1000;
const mostItems = 25;
// The slowest link needs 50 ms for each frame of 256 bytes, also for many files.
const longEnough = 24 * 3600 * 1000;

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
const contents = new Map(); // the bytes of every file by the last segment of its name
const files = new Map(); // every file by its name

// A device with its user: the lists show what the events of its engine say.
class Side {
  own = new Map();
  received = new Map();
  chosen = new Map(); // the files of the user by name, also those not in the list
  added = []; // the names that are being added
  // The names that were declined, or pulled without success.
  refused = new Set();
  commanded = new Set(); // the ids of the pull command that runs
  finished = new Set(); // what the tab remembers, also after a reload
  pages = []; // the downloads of each page of the tab
  secondPulls = 0;
  linked = false;
  // Content bytes of the present link that arrived, and those in the last credit.
  arrived = 0;
  credited = 0;

  constructor(name, clock) {
    this.name = name;
    this.clock = clock;
    this.start();
  }

  start() {
    this.own.clear();
    this.received.clear();
    this.refused.clear();
    this.downloads = createDownloadDouble();
    this.held = new Set();
    this.pages.push(this.downloads);
    const subject = new Subject({
      clock: this.clock,
      deviceId: `device-${this.name}`,
      autoDownload: random.chance(0.3),
      downloads: this.downloads,
      finished: this.finished,
      limit: random.pick([null, Infinity]),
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
        list.set(id, {...event, state: "available"});
        break;
      case "ownState":
      case "receivedState":
        equal(list.has(id), true);
        if (list === this.received) this.checkWish(list.get(id), state, reason);
        Object.assign(list.get(id), {state, reason, again: event.again});
        break;
      case "ownItemRemoved":
      case "offerRemoved":
        equal(list.delete(id), true);
        break;
      default:
    }
  }

  // Only the user may pull again what was refused, or was pulled without success.
  checkWish(item, state, reason) {
    if (state === "pulled") {
      if (this.refused.has(item.name) && !this.commanded.has(item.id)) {
        throw new Error(`${JSON.stringify(item)} is pulled against the wish of the user`);
      }
      this.refused.delete(item.name);
    } else if (["available", "dismissed", "failed"].includes(state) && item.state !== "done") {
      if (reason !== "changed") this.refused.add(item.name);
    }
  }

  pull(ids) {
    this.secondPulls += ids.filter((id) => this.received.get(id).again).length;
    this.commanded = new Set(ids);
    this.engine.pull(ids);
    this.commanded.clear();
  }

  /** The browser takes nothing for a while. */
  hold(kind, milliseconds) {
    const {held, downloads} = this;
    if (held.has(kind)) return;
    held.add(kind);
    downloads.hold(kind);
    this.clock.timers.setTimeout(() => {
      held.delete(kind);
      downloads.release(kind);
    }, milliseconds);
  }

  /** The browser, its user or the worker ends a download. */
  cut(reason) {
    const running = this.downloads.opened.filter(({state}) => state === "open");
    if (running.length > 0) random.pick(running).fail(reason);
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
    const number = `${contents.size}`;
    const name = `${this.name}/${number}`;
    const most = random.pick([1, KiB, 200 * KiB, 200 * KiB, 3 * MiB]);
    const data = bytes(random.below(most + 1), contents.size + 1);
    contents.set(number, data);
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
    this.downloads.downloads.close();
    this.start();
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
      end.frameSize = random.pick([KiB / 4, 4 * KiB, 16 * KiB, 64 * KiB, 256 * KiB]);
      end.framesPerRead = Math.ceil(4 * KiB / end.frameSize);
      end.high = random.pick([0, 64 * KiB, 2 * MiB]);
      end.low = end.high / 4;
      const {sendControl} = end;
      end.sendControl = (text) => {
        const {type, reason, bytes: credited} = decodeControl(text);
        if (type === "credit") side.credited = credited;
        if (type === "fail" && reason === "protocol") protocolErrors.push(`${side.name}: ${text}`);
        sendControl.call(end, text);
      };
      const {listen} = end;
      end.listen = (handlers) => listen.call(end, {
        ...handlers,
        frame(data) {
          side.arrived += data.byteLength - frameHeaderSize;
          handlers.frame(data);
        },
      });
      side.arrived = side.credited = 0;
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
    [18, (side) => side.pull(side.some(side.received))],
    [4, (side) => side.pull([...side.received.keys()])],
    [7, (side) => side.engine.stop(side.some(side.received))],
    [4, (side) => side.engine.dismiss(side.some(side.received))],
    [4, (side) => side.engine.remove(side.some(side.own))],
    [2, (side) => side.engine.setAutoDownload(random.chance(0.5))],
    [5, (side) => side.cut(random.pick(["canceled", "refused", "worker", "size"]))],
    [1, ({downloads}) => downloads.refuse(random.pick(["refused", "worker", "memory"]))],
    [1, ({engine}) => engine.setLimit(random.pick([MiB, Infinity]))],
    [3, () => {
      const pipe = random.pick([ends?.[0].control, ends?.[0].data, ends?.[1].control, ends?.[1].data]);
      pipe?.hold();
      clock.timers.setTimeout(() => pipe?.release(), random.below(300));
    }],
    [4, (side) => side.hold(random.pick(["open", "write", "end"]), random.below(300))],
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
    for (const {engine} of sides) engine.setLimit(Infinity);
    await clock.pass(10_000);
    connect();
    await clock.pass(longEnough);
    await settle();
  }

  // Both users pull all that is offered. A file that cannot be read ends its zip
  // and is not pulled again, so each round leaves fewer files. Then they pull what
  // is finished once more.
  async function pullTheRest() {
    const available = ({received}) => [...received.keys()].filter((id) => received.get(id).state === "available");
    for (let i = 0; i < mostItems && sides.some((side) => available(side).length > 0); i++) {
      for (const side of sides) side.pull(available(side));
      await clock.pass(longEnough);
    }
    equal(sides.map((side) => available(side)), [[], []]);
    for (const side of sides) side.pull([...side.received.keys()].filter((id) => side.received.get(id).again));
    await clock.pass(longEnough);
  }

  return {sides, step, quietEnd, pullTheRest, protocolErrors};
}

const open = ["queued", "sending", "sent", "pulled", "receiving"];
const waiting = ["offered", "failed"];

// Whether the states of an item are ones that both sides can agree on.
function agree(own, received) {
  if (open.includes(own?.state) || open.includes(received?.state)) return false;
  switch (received?.state) {
    case "available":
    case "failed":
      return waiting.includes(own?.state) && own.reason !== "changed";
    case "done":
      return !own || own.state === "delivered" || own.reason === "changed";
    case "dismissed":
      return !own || ["delivered", "declined"].includes(own.state) || own.reason === "changed";
    default:
      // A receiver confirms a finished file that its user has dismissed.
      return own?.reason === "changed" || own?.state === "delivered";
  }
}

// The files of a zip of zipStream.js without 64-bit records, by their names.
async function unpack(zip) {
  const view = new DataView(zip.buffer);
  const end = zip.length - 22;
  const unpacked = new Map();
  let at = view.getUint32(end + 16, true);
  for (let left = view.getUint16(end + 10, true); left > 0; left--) {
    const nameLength = view.getUint16(at + 28, true);
    const name = new TextDecoder().decode(zip.subarray(at + 46, at + 46 + nameLength));
    const header = view.getUint32(at + 42, true);
    const from = header + 30 + view.getUint16(header + 26, true) + view.getUint16(header + 28, true);
    const packed = new Blob([zip.subarray(from, from + view.getUint32(at + 20, true))]).stream();
    const content = await new Response(packed.pipeThrough(new DecompressionStream("deflate-raw"))).arrayBuffer();
    unpacked.set(name, new Uint8Array(content));
    at += 46 + nameLength + view.getUint16(at + 30, true);
  }
  return unpacked;
}

// The files in the whole downloads of a device, by the last segment of their
// names. Each one is checked.
async function downloaded({pages}) {
  const found = new Set();
  const whole = pages.flatMap(({opened}) => opened).filter(({state}) => state === "ended");
  for (const {name, bytes: content} of whole) {
    const inside = name.endsWith(".zip") ? await unpack(content()) : new Map([[name, content()]]);
    for (const [path, data] of inside) {
      const last = path.split("/").at(-1);
      equalBytes(data, contents.get(last));
      found.add(last);
    }
  }
  return {found, zips: whole.filter(({name}) => name.endsWith(".zip")).length};
}

function checkStates(sender, receiver) {
  for (const id of new Set([...sender.own.keys(), ...receiver.received.keys()])) {
    const [own, received] = [sender.own.get(id), receiver.received.get(id)];
    if (!agree(own, received)) throw new Error(`${JSON.stringify(own)} against ${JSON.stringify(received)}`);
  }
  // Every byte was counted once.
  equal(receiver.credited, receiver.arrived);
}

// Returns the number of zips.
async function checkDownloads(receiver) {
  const {found, zips} = await downloaded(receiver);
  for (const {kind, name, state} of receiver.received.values()) {
    if (kind === "file" && state === "done") equal([name, found.has(name.split("/").at(-1))], [name, true]);
  }
  return zips;
}

export const tests = {
  async twoEngines() {
    try {
      const {sides: [a, b], step, quietEnd, pullTheRest, protocolErrors} = world();
      for (let i = 0; i < steps; i++) await step();
      await quietEnd();
      equal([a.linked, b.linked], [true, true]);
      checkStates(a, b);
      checkStates(b, a);
      await pullTheRest();
      checkStates(a, b);
      checkStates(b, a);
      const zips = (await checkDownloads(a)) + (await checkDownloads(b));
      equal(protocolErrors, []);
      // Without them the test would show little.
      equal([zips > 0, a.secondPulls + b.secondPulls > 0], [true, true]);
    } catch (error) {
      throw new Error(`seed ${seed}: ${error.message}`, {cause: error});
    }
  },
};
