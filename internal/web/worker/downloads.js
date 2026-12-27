// The downloads whose bytes come from an open page, assets/js/download.js. The
// page announces a file with a MessagePort and gets an address. The browser asks
// for that address and gets a stream, which the messages of the port feed.
//
// Page to port: ArrayBuffers, then "end" or "abort".
// Port to page: {address} once, {ack: bytes} for each chunk that the browser took,
// "alive" for each keepalive, and one end: "done" or {failed: reason}. A size that
// is no number of bytes fails at once, without an address.
//
// Browsers take a stream that closes early, and one that is too long, for a
// finished file. So only a file of exactly the announced size is closed, and
// everything else ends in an error.

const prefix = "/__download__/";
// Pages hold this lock, shared, for as long as they have a stream open.
const streamsLock = "dropDownloads";
const fetchTime = 60_000;
const lockPause = 1000;

const isSize = (size) => Number.isSafeInteger(size) && size >= 0;

function disposition(name) {
  const fallback = name.replace(/[^\x20-\x7E]+/g, "_").replace(/["\\]/g, "_");
  const encoded = encodeURIComponent(name.toWellFormed())
    .replace(/['()*]/g, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`);
  return `attachment; filename="${fallback}"; filename*=UTF-8''${encoded}`;
}

function headersOf({name, size}) {
  return {
    // Never a type that the other device chose: the answer is in a frame of the site.
    "Content-Type": "application/octet-stream",
    "Content-Security-Policy": "default-src 'none'",
    "Content-Disposition": disposition(name),
    // Only for the progress that the browser shows: no browser checks it.
    "Content-Length": String(size),
    "X-Content-Type-Options": "nosniff",
    "Cache-Control": "no-store",
  };
}

/**
 * @typedef {object} Announcement
 * @property {string} name the name of the file
 * @property {number} size its exact size in bytes
 * @property {string} lock the name of a Web Lock that the page holds until the
 *   stream has ended. Whoever gets it knows that the page is gone.
 */

/**
 * Keeps the downloads of all pages. The keepalives of the pages keep the worker
 * running meanwhile, so no event has to wait for a stream.
 *
 * @param {object} [env]
 * @param {LockManager} [env.locks]
 * @param {import("../assets/js/batch.js").Timers} [env.timers]
 */
export function createDownloads({locks = navigator.locks, timers = globalThis} = {}) {
  const {setTimeout, clearTimeout} = timers;
  // The announced files that the browser has not asked for, by their address.
  const waiting = new Map();
  const ports = new Set();

  /**
   * @param {Announcement} file
   * @param {MessagePort} port
   */
  function announce(file, port) {
    if (!isSize(file.size)) {
      port.postMessage({failed: "size"});
      return;
    }
    const address = prefix + crypto.randomUUID();
    const queue = [];
    let received = 0;
    let handedOut = 0;
    let complete = false;
    let over = false;
    let timer;
    let controller;
    // The browser's request for the next chunk, while it is unanswered.
    let wanted = null;

    function finish(message) {
      over = true;
      queue.length = 0;
      clearTimeout(timer);
      waiting.delete(address);
      ports.delete(port);
      port.postMessage(message);
    }

    function fail(reason) {
      if (over) return;
      finish({failed: reason});
      controller.error(new Error(reason));
    }

    // The last chunk waits for "end": Firefox tells of a cancel only when it gets
    // another chunk, and a cancel that no chunk follows would pass for a whole file.
    function serve() {
      if (!wanted) return;
      if (queue.length > 0) {
        const {byteLength} = queue[0];
        if (!complete && handedOut + byteLength === file.size) return;
        handedOut += byteLength;
        controller.enqueue(queue.shift());
        port.postMessage({ack: byteLength});
      } else if (complete && handedOut === file.size) {
        controller.close();
        finish("done");
      } else {
        return;
      }
      wanted.resolve();
      wanted = null;
    }

    function take(data) {
      switch (data) {
        case "abort":
          fail("aborted");
          return;
        case "end":
          complete = true;
          break;
        default:
          if (!(data instanceof ArrayBuffer)) {
            fail("size"); // nobody can say how many bytes it stands for
            return;
          }
          received += data.byteLength;
          queue.push(new Uint8Array(data));
      }
      if (received > file.size || (complete && received < file.size)) {
        fail("size");
        return;
      }
      // The page asks the browser for the address together with its first message.
      if (waiting.has(address)) timer ??= setTimeout(() => fail("refused"), fetchTime);
      serve();
    }

    const body = new ReadableStream({
      start(created) {
        controller = created;
      },
      pull() {
        wanted = Promise.withResolvers();
        const {promise} = wanted;
        serve();
        return promise;
      },
      cancel() {
        if (!over) finish({failed: "canceled"});
      },
    }, {highWaterMark: 0});

    waiting.set(address, () => {
      waiting.delete(address);
      clearTimeout(timer);
      return new Response(body, {headers: headersOf(file)});
    });
    ports.add(port);
    port.onmessage = ({data}) => {
      if (!over) take(data);
    };
    locks.request(file.lock, () => fail("aborted"));
    port.postMessage({address});
  }

  return {
    announce,
    /** Tells every page with an open stream that the worker still has it. */
    answerKeepalive() {
      for (const port of ports) port.postMessage("alive");
    },
    /** @param {string} pathname */
    isDownload: (pathname) => pathname.startsWith(prefix),
    /**
     * @param {string} pathname
     * @returns {Response} the file, once for each address
     */
    answer: (pathname) => waiting.get(pathname)?.() ?? new Response(null, {status: 404}),
  };
}

/**
 * Waits for a moment in which no page has a stream open, and lets no page open one
 * from then on until end is fulfilled. It asks again and again, because a lock
 * request that waits would hold up the pages that want to open another stream.
 * Firefox ends an installation that waits here for a minute, and Chrome one of
 * five. The next load of a page begins it again.
 *
 * @param {Promise<void>} end
 */
export async function holdStreams(end) {
  for (;;) {
    const held = Promise.withResolvers();
    void navigator.locks.request(streamsLock, {ifAvailable: true}, (lock) => {
      held.resolve(lock !== null);
      return lock && end;
    }).catch(held.reject);
    if (await held.promise) return;
    const pause = Promise.withResolvers();
    setTimeout(pause.resolve, lockPause);
    await pause.promise;
  }
}
