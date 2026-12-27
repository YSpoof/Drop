// Streams a file into a download of the browser while its bytes arrive. The
// service worker, worker/downloads.js, answers the download with what this page
// sends it. That file describes the messages. Where no worker does it, the file is
// held in memory and handed over whole at its end.
//
// Firefox shows a file as finished whose worker died, so only the end that a sink
// reports counts.

/**
 * The largest file that is held in memory, and the most that one file and those
 * before it which the browser still holds can have together.
 */
export const memoryLimit = 512 * 1024 ** 2;

const streamsLock = "dropDownloads"; // also in worker/downloads.js
const maxUnread = 4 * 1024 ** 2;
// A peer can send single bytes, and each part costs more than its content.
const maxUnreadParts = 1024;
// Safari is said to lose larger messages.
const maxChunk = 256 * 1024;
// In memory, chunks below the first size share buffers of the second.
const largeChunk = 64 * 1024;
const bufferSize = 256 * 1024;
const controllerTime = 10_000;
const announceTime = 10_000;
// Firefox stops a worker that has got no message for 30 seconds.
const keepaliveTime = 10_000;
// So many keepalives in turn without an answer mean that the worker is gone, at
// most 30 seconds after its last sign. They are counted, not timed: the timers of
// a hidden page run once a minute, and none runs while the computer sleeps.
const maxUnanswered = 2;
// How long a frame stays after the end of its download. The browser reads a small
// file before it has made a download of it, perhaps after a question to the user,
// and drops it without a word when the frame goes. A frame takes 0.4 MiB in Chrome.
const frameTime = 600_000;
// How long after its click the browser can still need an object URL.
const clickTime = 60_000;
// Chrome takes ten clicks of a page within a second and drops the others without a
// word (measured). The frames of the streams do not count.
const clickPause = 200;

/**
 * Why a download failed. `canceled`: the user or the browser ended it.
 * `refused`: the browser never asked the worker for the file. `worker`: the service
 * worker is gone or was replaced, and the browser may show a cut file as finished.
 * `size`: the content has not the announced size, or that is no number of bytes.
 * `aborted`: this page ended it. `memory`: the file is too large to be held in
 * memory.
 *
 * @typedef {"canceled" | "refused" | "worker" | "size" | "aborted" | "memory"} DownloadFailure
 */

/** The error of every call on a download that has failed. */
export class DownloadError extends Error {
  name = "DownloadError";

  /** @param {DownloadFailure} reason */
  constructor(reason) {
    super(`download failed: ${reason}`);
    /** @type {DownloadFailure} */
    this.reason = reason;
  }
}

/**
 * `stream`: the service worker streams the files. `memory`: there is none that
 * does, so a file may have at most `memoryLimit` bytes.
 *
 * @typedef {"stream" | "memory"} DownloadMode
 */

/**
 * One download. After a failure, every pending and later `write` and `end`
 * rejects with the same DownloadError.
 *
 * @typedef {object} Sink
 * @property {(chunk: Uint8Array) => Promise<void>} write resolves when there is
 *   room for more. The chunk is copied before it returns.
 * @property {() => Promise<void>} end resolves when the browser has taken the
 *   whole file. No write may follow.
 * @property {() => void} abort ends the download as failed; nothing after its end
 * @property {Promise<DownloadFailure | undefined>} closed settles once and never
 *   rejects, also while no call is pending: with undefined when the download is
 *   complete, and with the reason when it ends early. Firefox tells of a cancel by
 *   its user only when it gets the next bytes.
 */

/**
 * @typedef {object} DownloadFile
 * @property {string} name
 * @property {number} size the exact number of bytes that will be written
 */

// Reading it throws where the storage of the site is blocked.
function ownContainer() {
  try {
    return navigator.serviceWorker;
  } catch {
    return null;
  }
}

/**
 * Looks for a service worker from now on, for at most 10 seconds.
 *
 * @param {object} [env]
 * @param {ServiceWorkerContainer | null} [env.serviceWorker] null for none
 * @param {Document} [env.document]
 * @param {EventTarget} [env.window]
 * @param {LockManager} [env.locks]
 * @param {import("./batch.js").Timers} [env.timers]
 * @param {(mode: DownloadMode) => void} [env.onMode] called when the way of the next
 *   download is known, and when it changes
 */
export function createDownloads({
  serviceWorker = ownContainer(),
  document = globalThis.document,
  window = globalThis,
  locks = navigator.locks,
  timers = globalThis,
  onMode = () => {},
} = {}) {
  const {setTimeout, clearTimeout} = timers;
  /** The open downloads, and those that wait for room in memory. */
  const sinks = new Set();
  /** What hands over the files that are complete in memory, in the order of their ends. */
  const handOvers = new Set();
  let handOverTimer; // runs for a pause after each click
  let handedOver = 0; // the bytes behind the object URLs that are not revoked yet
  /** @type {DownloadMode | undefined} */
  let mode;
  let closed = false;
  // A worker that did not answer an announcement, and one that did not answer the
  // next one either, such as the worker that ends version 1. A single silence can
  // be a computer that slept meanwhile. A worker that the frames of this page do not
  // reach is useless too.
  let doubtful = null;
  let useless = null;

  function usableWorker() {
    const controller = locks ? serviceWorker?.controller : null;
    return controller === useless ? null : controller;
  }

  function updateMode() {
    const now = usableWorker() ? "stream" : "memory";
    if (now === mode) return;
    mode = now;
    onMode(mode);
  }

  // The worker of a first visit comes only after the page has loaded.
  async function waitForController() {
    if (!locks || !serviceWorker || serviceWorker.controller) return;
    const found = Promise.withResolvers();
    const timer = setTimeout(found.resolve, controllerTime);
    serviceWorker.addEventListener("controllerchange", found.resolve);
    // A page that was loaded past the worker, with Shift, has to ask for it. In
    // Firefox its frames go past the worker all the same, which its first download
    // finds out.
    serviceWorker.ready.then(({active}) => active.postMessage({type: "claim"}), () => {});
    await found.promise;
    clearTimeout(timer);
    serviceWorker.removeEventListener("controllerchange", found.resolve);
  }

  const decided = waitForController().then(updateMode);

  const abortAll = () => {
    for (const sink of sinks) sink.abort();
  };
  const replaced = () => {
    for (const sink of sinks) sink.checkWorker?.();
    if (mode) updateMode();
  };
  window.addEventListener("pagehide", abortAll);
  serviceWorker?.addEventListener("controllerchange", replaced);

  /** The sink of a stream, and a promise of the moment in which it can be used. */
  function createStream({name, size}) {
    const {port1: port, port2} = new MessageChannel();
    const opened = Promise.withResolvers();
    const done = Promise.withResolvers();
    const closed = Promise.withResolvers();
    const released = Promise.withResolvers();
    let timer = setTimeout(() => fail("worker"), announceTime);
    let worker = null;
    let address;
    let frame;
    let sent = 0;
    let unread = 0;
    let unreadParts = 0;
    let room = null;
    let ending = false;
    let error = null;
    let unanswered = 0;
    done.promise.catch(() => {}); // the caller may never call end

    function finish() {
      sinks.delete(sink);
      clearTimeout(timer);
      port.close();
      released.resolve();
    }

    function fail(reason) {
      if (!sinks.has(sink)) return;
      error = new DownloadError(reason);
      port.postMessage("abort");
      finish();
      frame?.remove();
      opened.reject(error);
      room?.reject(error);
      done.reject(error);
      closed.resolve(reason);
    }

    // Resolves when the page holds the lock, which it does until the end.
    function hold(lock, options) {
      const held = Promise.withResolvers();
      locks.request(lock, options, () => {
        held.resolve();
        return released.promise;
      }).catch(held.reject);
      return held.promise;
    }

    async function announce() {
      const lock = `dropDownload-${crypto.randomUUID()}`;
      try {
        await Promise.all([hold(lock, {}), hold(streamsLock, {mode: "shared"})]);
      } catch {
        fail("worker");
      }
      if (error) return;
      // A new worker holds the lock of all streams until it has taken over, so
      // only now is it certain which worker stays.
      worker = serviceWorker.controller;
      if (!worker) fail("worker");
      worker?.postMessage({type: "download", name, size, lock}, [port2]);
    }

    // The worker answers each keepalive, so a download that the browser pauses,
    // or that waits for an answer of the user, is not taken for a dead worker.
    function keepAlive() {
      if (unanswered === maxUnanswered) {
        fail("worker");
        return;
      }
      unanswered++;
      worker.postMessage({type: "keepalive"});
      timer = setTimeout(keepAlive, keepaliveTime);
    }

    const isFull = () => unread >= maxUnread || unreadParts > maxUnreadParts;

    // The worker does it once for each part.
    function acknowledge(bytes) {
      unread -= bytes;
      unreadParts--;
      if (isFull()) return;
      room?.resolve();
      room = null;
    }

    port.onmessage = ({data}) => {
      if (!sinks.has(sink)) return;
      unanswered = 0;
      if (data === "alive") return;
      if (data === "done") {
        finish();
        setTimeout(() => frame.remove(), frameTime);
        done.resolve();
        closed.resolve();
      } else if (data.address) {
        address = data.address;
        clearTimeout(timer);
        timer = setTimeout(keepAlive, keepaliveTime);
        opened.resolve();
      } else if (data.ack) {
        acknowledge(data.ack);
      } else {
        fail(data.failed);
      }
    };

    // A download loads nothing into its frame, and neither does a stream that fails.
    // The worker answers 404 without content for an address that it has dropped. So
    // a text comes from the server, and a document that this page cannot read is an
    // error page of the browser: the policy of the site forbids to show the answer.
    function checkFrame() {
      if (!sinks.has(sink) || frame.contentDocument?.body?.textContent === "") return;
      useless = worker;
      fail("refused");
      updateMode();
    }

    // Not before the worker can hand out a part, which for the last one is the end:
    // an error in front of the first byte can make Firefox show a dialog.
    function openFrame() {
      if (frame) return;
      frame = document.createElement("iframe");
      frame.hidden = true;
      frame.src = address;
      frame.onload = checkFrame;
      document.body.append(frame);
    }

    const sink = {
      async write(chunk) {
        if (error) throw error;
        if (ending) throw new TypeError("write after the end of a download");
        for (let at = 0; at < chunk.length; at += maxChunk) {
          const {buffer} = chunk.slice(at, at + maxChunk);
          unread += buffer.byteLength;
          unreadParts++;
          sent += buffer.byteLength;
          port.postMessage(buffer, [buffer]);
          if (sent < size) openFrame();
        }
        if (!isFull()) return;
        room ??= Promise.withResolvers();
        await room.promise;
      },
      async end() {
        if (!error && !ending) {
          ending = true;
          port.postMessage("end");
          // The worker fails any other file, perhaps before its first byte.
          if (sent === size) openFrame();
        }
        await done.promise;
      },
      abort: () => fail("aborted"),
      closed: closed.promise,
      checkWorker() {
        if (worker && serviceWorker.controller !== worker) fail("worker");
      },
    };
    sinks.add(sink);
    void announce();
    return {sink, opened: opened.promise};
  }

  async function openStream(file) {
    while (!closed && usableWorker()) {
      const {controller} = serviceWorker;
      const again = controller === doubtful;
      const {sink, opened} = createStream(file);
      try {
        await opened;
        doubtful = null;
        return sink;
      } catch (error) {
        if (error.reason !== "worker") throw error;
      }
      // Another one can have taken over meanwhile, as at the first visit after
      // version 1.
      if (serviceWorker.controller !== controller) continue;
      doubtful = controller;
      if (again) useless = controller;
      return null;
    }
    return null;
  }

  function handNextOver() {
    const [handOver] = handOvers;
    if (!handOver || handOverTimer !== undefined) return;
    handOvers.delete(handOver);
    handOverTimer = setTimeout(() => {
      handOverTimer = undefined;
      handNextOver();
    }, clickPause);
    handOver();
  }

  // An object URL keeps its file in memory. Fulfilled when so many bytes more are
  // within the limit.
  async function waitForRoom(size) {
    const room = Promise.withResolvers();
    const wait = {
      abort: () => room.reject(new DownloadError("aborted")),
      checkRoom() {
        if (handedOver + size <= memoryLimit) room.resolve();
      },
    };
    sinks.add(wait);
    wait.checkRoom();
    try {
      await room.promise;
    } finally {
      sinks.delete(wait);
    }
  }

  function revoke(url, size) {
    URL.revokeObjectURL(url);
    handedOver -= size;
    for (const sink of sinks) sink.checkRoom?.();
  }

  function createMemory({name, size}) {
    let parts = [];
    let buffer = null; // for small chunks, with `filled` bytes that are in no part
    let filled = 0;
    let held = 0;
    let error = null;
    let ended = false;
    const done = Promise.withResolvers();
    const closed = Promise.withResolvers();
    done.promise.catch(() => {}); // the caller may never call end

    function release() {
      parts = [];
      buffer = null;
      filled = 0;
    }

    // The browser can keep a Blob outside the memory of the page.
    function flush() {
      if (filled > 0) parts.push(new Blob([buffer.subarray(0, filled)]));
      filled = 0;
    }

    function keep(chunk) {
      const isLarge = chunk.length >= largeChunk;
      if (isLarge || filled + chunk.length > bufferSize) flush();
      if (isLarge) {
        parts.push(new Blob([chunk]));
        return;
      }
      buffer ??= new Uint8Array(Math.min(size, bufferSize));
      buffer.set(chunk, filled);
      filled += chunk.length;
    }

    function fail(reason) {
      if (!sinks.delete(sink)) return;
      handOvers.delete(handOver);
      release();
      error = new DownloadError(reason);
      done.reject(error);
      closed.resolve(reason);
    }

    function handOver() {
      sinks.delete(sink);
      flush();
      const link = document.createElement("a");
      link.href = URL.createObjectURL(new Blob(parts, {type: "application/octet-stream"}));
      link.download = name;
      link.click();
      release();
      handedOver += size;
      setTimeout(() => revoke(link.href, size), clickTime);
      done.resolve();
      closed.resolve();
    }

    const sink = {
      async write(chunk) {
        if (error) throw error;
        if (ended) throw new TypeError("write after the end of a download");
        held += chunk.length;
        if (held > size) {
          fail("size");
          throw error;
        }
        keep(chunk);
      },
      async end() {
        if (held < size) fail("size");
        if (!error && !ended) {
          ended = true;
          handOvers.add(handOver);
          handNextOver();
        }
        await done.promise;
      },
      abort: () => fail("aborted"),
      closed: closed.promise,
    };
    sinks.add(sink);
    return sink;
  }

  return {
    /** The way of the next download; undefined while the page looks for a worker. */
    get mode() {
      return mode;
    },

    /**
     * Opens a download, not before `mode` is known. It rejects with a
     * DownloadError: `size` for a size that is no number of bytes, `memory` for a
     * file above `memoryLimit` without a worker, or whose worker did not answer,
     * `aborted` when the page closes meanwhile. After one such silence `mode` is
     * still `stream`, and the next call asks the worker again. After a download whose
     * request went past the worker, `mode` is `memory` until another one takes over.
     * In memory it waits, for about a minute at most, while the files that were
     * handed over before leave no room.
     *
     * @param {DownloadFile} file
     * @returns {Promise<Sink>}
     */
    async open(file) {
      if (!Number.isSafeInteger(file.size) || file.size < 0) throw new DownloadError("size");
      await decided;
      const stream = await openStream(file);
      if (closed) throw new DownloadError("aborted");
      if (stream) return stream;
      updateMode();
      if (file.size > memoryLimit) throw new DownloadError("memory");
      await waitForRoom(file.size);
      return createMemory(file);
    },

    /** Aborts all open downloads. Later calls of `open` reject. */
    close() {
      closed = true;
      abortAll();
      window.removeEventListener("pagehide", abortAll);
      serviceWorker?.removeEventListener("controllerchange", replaced);
    },
  };
}
