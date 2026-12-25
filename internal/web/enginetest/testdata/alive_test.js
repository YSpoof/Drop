// Tests of alive.js with stand-ins for the page and the browser functions, and
// the page side of the tests that use the real ones.
import {createAlive} from "../js/alive.js";
import {equal} from "../harness/assert.js";

const settle = () => {
  const {promise, resolve} = Promise.withResolvers();
  setTimeout(resolve);
  return promise;
};

// A page with stand-ins, what it reports, and the locks that it asks for.
function page({request} = {}) {
  const document = new EventTarget();
  document.visibilityState = "visible";
  const window = new EventTarget();
  const seen = [];
  const locks = [];
  const sentinel = (type) => {
    const lock = {
      type,
      released: false,
      release: async () => void (lock.released = true),
    };
    locks.push(lock);
    return lock;
  };
  const alive = createAlive({
    onReturned: () => seen.push("returned"),
    onHidden: () => seen.push("hidden"),
    onClose: () => seen.push("close"),
    document,
    window,
    navigator: {wakeLock: {request: request ?? (async (type) => sentinel(type))}},
  });
  const fire = async (target, type) => {
    target.dispatchEvent(new Event(type));
    await settle();
  };
  return {
    alive,
    seen,
    locks,
    sentinel,
    fire,
    document,
    window,
    // As a browser does it, which also ends the locks.
    async hide() {
      document.visibilityState = "hidden";
      for (const lock of locks) lock.released = true;
      await fire(document, "visibilitychange");
    },
    async show() {
      document.visibilityState = "visible";
      await fire(document, "visibilitychange");
    },
    held: () => locks.filter((lock) => !lock.released).length,
  };
}

/** Keeps what alive.js reports, for Go: the close across the reload. */
export function watch() {
  globalThis.seen = [];
  globalThis.alive = createAlive({
    onReturned: () => globalThis.seen.push("returned"),
    onHidden: () => globalThis.seen.push("hidden"),
    onClose: () => sessionStorage.setItem("closed", "closed"),
  });
}

export const tests = {
  "a return is reported by each of its events": async () => {
    const p = page();
    await p.hide();
    equal(p.seen, ["hidden"]);
    await p.show();
    await p.fire(p.document, "resume");
    await p.fire(p.window, "pageshow");
    await p.fire(p.window, "online");
    equal(p.seen, ["hidden", "returned", "returned", "returned", "returned"]);
    equal(p.locks, []);
  },

  "pagehide closes, beforeunload does not": async () => {
    const p = page();
    await p.fire(p.window, "beforeunload");
    equal(p.seen, []);
    await p.fire(p.window, "pagehide");
    equal(p.seen, ["close"]);
  },

  "the screen stays on while transfers run": async () => {
    const p = page();
    p.alive.transfers(true);
    p.alive.transfers(true);
    await settle();
    p.alive.transfers(true);
    await p.fire(p.window, "online");
    equal(p.locks.map((lock) => lock.type), ["screen"]);
    equal(p.held(), 1);
    p.alive.transfers(false);
    equal(p.held(), 0);
    await p.hide();
    await p.show();
    equal(p.locks.length, 1);
  },

  "the lock is taken again when the page is visible again": async () => {
    const p = page();
    p.alive.transfers(true);
    await settle();
    await p.hide();
    // A hidden page gets none.
    p.alive.transfers(true);
    await p.fire(p.window, "online");
    equal(p.locks.length, 1);
    await p.show();
    equal(p.locks.length, 2);
    equal(p.held(), 1);
  },

  "a lock that arrives after the last transfer is given back": async () => {
    const answer = Promise.withResolvers();
    const p = page({request: () => answer.promise});
    p.alive.transfers(true);
    p.alive.transfers(false);
    answer.resolve(p.sentinel("screen"));
    await settle();
    equal(p.held(), 0);
  },

  "a refused lock changes nothing": async () => {
    let requests = 0;
    const p = page({
      request: async () => {
        requests++;
        throw new DOMException("no", "NotAllowedError");
      },
    });
    p.alive.transfers(true);
    await settle();
    await p.show();
    equal(p.seen, ["returned"]);
    equal(requests, 2);
    p.alive.transfers(false);
  },

  "a browser without wake lock": async () => {
    const document = new EventTarget();
    document.visibilityState = "visible";
    const alive = createAlive({
      onReturned() {},
      onHidden() {},
      onClose() {},
      document,
      window: new EventTarget(),
      navigator: {},
    });
    alive.transfers(true);
    await settle();
    alive.transfers(false);
  },

  "a tap takes the lock that was refused without one": async () => {
    let tapped = false;
    let requests = 0;
    const p = page({
      request: async (type) => {
        requests++;
        if (!tapped) throw new DOMException("no", "NotAllowedError");
        return p.sentinel(type);
      },
    });
    await p.fire(p.document, "click");
    equal(requests, 0);
    p.alive.transfers(true);
    await settle();
    equal(p.held(), 0);
    tapped = true;
    await p.fire(p.document, "click");
    await p.fire(p.document, "click");
    equal(requests, 2);
    equal(p.held(), 1);
    p.alive.transfers(false);
    await p.fire(p.document, "click");
    equal(requests, 2);
    equal(p.seen, []);
  },

  "a page hidden while the lock is asked for gets one later": async () => {
    const answers = [];
    const p = page({
      request: () => {
        answers.push(Promise.withResolvers());
        return answers.at(-1).promise;
      },
    });
    const refuse = () => answers.at(-1).reject(new DOMException("hidden", "InvalidStateError"));

    // Refused while the page is hidden: the return asks again.
    p.alive.transfers(true);
    await p.hide();
    refuse();
    await settle();
    await p.show();
    equal(answers.length, 2);

    // Refused after the return: a tap asks again.
    await p.hide();
    await p.show();
    refuse();
    await settle();
    await p.fire(p.document, "click");
    equal(answers.length, 3);
    answers.at(-1).resolve(p.sentinel("screen"));
    await settle();
    equal(p.held(), 1);
  },

  "a page from the cache reports its return after its close": async () => {
    const p = page();
    p.alive.transfers(true);
    await settle();
    await p.fire(p.window, "pagehide");
    await p.hide();
    p.document.visibilityState = "visible";
    await p.fire(p.window, "pageshow");
    equal(p.seen, ["close", "hidden", "returned"]);
    equal(p.held(), 1);
  },
};
