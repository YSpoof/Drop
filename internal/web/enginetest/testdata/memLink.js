// An in-memory link pair, the clock of the tests, and settle, which waits until
// nothing moves any more.

let busy = 0;

/** Counts work that settle has to wait for. */
export async function track(promise) {
  busy++;
  try {
    return await promise;
  } finally {
    busy--;
  }
}

// The modules read files through Blob.arrayBuffer, which takes real time.
const readBlob = Blob.prototype.arrayBuffer;
Blob.prototype.arrayBuffer = function arrayBuffer() {
  return track(readBlob.call(this));
};

const channel = new MessageChannel();
const turns = [];
channel.port1.onmessage = () => turns.shift()();

/** Resolves in a later task, after all microtasks. */
export function turn() {
  const {promise, resolve} = Promise.withResolvers();
  turns.push(resolve);
  channel.port2.postMessage(null);
  return promise;
}

/** Waits until nothing moves without the clock or a release. */
export async function settle() {
  do {
    await turn();
  } while (busy > 0);
}

/** A clock with timers that only pass() moves. */
export function createClock() {
  let now = 0;
  let last = 0;
  const running = new Map();
  const timers = {
    setTimeout(run, milliseconds) {
      running.set(++last, {run, at: now + milliseconds});
      return last;
    },
    clearTimeout: (timer) => running.delete(timer),
  };
  return {
    timers,
    now: () => now,
    wait(milliseconds) {
      const {promise, resolve} = Promise.withResolvers();
      timers.setTimeout(resolve, milliseconds);
      return promise;
    },
    /** Between two timers, it waits for `between`. */
    async pass(milliseconds, between = settle) {
      const end = now + milliseconds;
      await between();
      for (;;) {
        const due = [...running].filter(([, {at}]) => at <= end).sort(([, a], [, b]) => a.at - b.at)[0];
        if (!due) break;
        const [timer, {run, at}] = due;
        running.delete(timer);
        now = at;
        run();
        await between();
      }
      now = end;
    },
  };
}

// One channel in one direction.
class Pipe {
  delay = 0;
  buffered = 0;
  #clock;
  #deliver;
  #queue = [];
  #held = false;
  #running = false;

  constructor(clock, deliver) {
    this.#clock = clock;
    this.#deliver = deliver;
  }

  send(data, size) {
    this.buffered += size;
    this.#queue.push({data, size, due: this.#clock.now() + this.delay});
    this.#run();
  }

  /** Keeps back what is not delivered yet. */
  hold() {
    this.#held = true;
  }

  release() {
    this.#held = false;
    this.#run();
  }

  clear() {
    this.#queue = [];
    this.buffered = 0;
  }

  async #run() {
    if (this.#running) return;
    this.#running = true;
    while (this.#queue.length > 0 && !this.#held) {
      const wait = this.#queue[0].due - this.#clock.now();
      if (wait > 0) {
        await this.#clock.wait(wait);
        continue;
      }
      await track(turn());
      if (this.#held || this.#queue.length === 0) continue;
      const {data, size} = this.#queue.shift();
      this.buffered -= size;
      this.#deliver(data);
    }
    this.#running = false;
  }
}

/** One end of a link: a Link of engine.js with the pipes of what it sends. */
class End {
  frameSize = 64 << 10;
  high = 2 << 20;
  low = 512 << 10;
  /** Bytes that seem to wait on the control channel besides its messages. */
  backlog = 0;
  /** @type {End} */
  peer;
  ended = false;
  #handlers = null;
  #early = [];
  #waiting = [];

  constructor(clock) {
    // An undefined message is the end of the link, behind all others.
    this.control = new Pipe(clock, (text) => {
      if (text === undefined) this.peer.finish();
      else this.peer.take("control", text);
    });
    this.data = new Pipe(clock, (frame) => {
      if (this.data.buffered <= this.low) this.wake();
      this.peer.take("frame", frame);
    });
  }

  sendControl(text) {
    if (!this.ended) this.control.send(text, text.length);
  }

  controlBuffered() {
    return this.control.buffered + this.backlog;
  }

  ready() {
    const {promise, resolve} = Promise.withResolvers();
    if (this.ended || this.data.buffered <= this.high) resolve();
    else this.#waiting.push(resolve);
    return promise;
  }

  sendFrame(frame) {
    if (!this.ended) this.data.send(new Uint8Array(frame).buffer, frame.byteLength);
  }

  listen(handlers) {
    this.#handlers = handlers;
    const early = this.#early;
    this.#early = [];
    if (early.length > 0) track(turn()).then(() => early.forEach(([name, data]) => this.take(name, data)));
  }

  /** The control messages on the way still arrive, the frames do not. */
  close() {
    if (this.ended) return;
    this.control.send(undefined, 0);
    this.data.clear();
    this.ended = true;
    this.#handlers = {};
    this.wake();
  }

  /** The link is lost for this end at once, and later for the other one. */
  lose(otherEnd = true) {
    if (this.ended) return;
    this.control.clear();
    this.data.clear();
    this.finish();
    if (otherEnd) this.peer.lose(false);
  }

  take(name, data) {
    if (this.#handlers) this.#handlers[name]?.(data);
    else this.#early.push([name, data]);
  }

  finish() {
    if (this.ended) return;
    this.ended = true;
    this.wake();
    this.take("end");
  }

  wake() {
    const waiting = this.#waiting;
    this.#waiting = [];
    waiting.forEach((resolve) => resolve());
  }
}

/** Returns the two ends of a link with a delay in each direction. */
export function memLinks(clock, delay = 0) {
  const ends = [new End(clock), new End(clock)];
  [ends[0].peer, ends[1].peer] = [ends[1], ends[0]];
  for (const {control, data} of ends) control.delay = data.delay = delay;
  return ends;
}
