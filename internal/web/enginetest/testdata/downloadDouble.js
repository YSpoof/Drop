// A stand-in for createDownloads of download.js: it keeps what is written, and a
// test decides when there is room, and how a download ends.

import {equal} from "../harness/assert.js";

/**
 * @typedef {object} DownloadRecord
 * @property {string} name
 * @property {number} size
 * @property {string} mime
 * @property {"open" | "ended" | string} state ended when the browser took it all,
 *   otherwise the reason of its early end
 * @property {() => Uint8Array} bytes what was written so far
 * @property {number} writes the calls of write
 * @property {ArrayBufferLike | null} last the memory that the last of them was given
 * @property {(reason: string) => void} fail the browser or the worker ends it
 */

const failure = (reason) => Object.assign(new Error(`download: ${reason}`), {reason});

function gate() {
  let opened = Promise.withResolvers();
  opened.resolve();
  return {
    pass: () => opened.promise,
    hold() {
      opened = Promise.withResolvers();
    },
    release: () => opened.resolve(),
  };
}

/**
 * Creates the double. `hold` lets every later write, end or open wait until
 * `release` is called with the same name; `refuse` lets the next open reject.
 */
export function createDownloadDouble() {
  /** @type {DownloadRecord[]} */
  const opened = [];
  const gates = {open: gate(), write: gate(), end: gate()};
  let refusal = null;

  async function open({name, size, mime}) {
    const parts = [];
    const early = Promise.withResolvers();
    early.promise.catch(() => {}); // Nobody waits when no call is pending.
    const closed = Promise.withResolvers();
    const record = {
      name,
      size,
      mime,
      state: "open",
      writes: 0,
      last: null,
      bytes() {
        const all = new Uint8Array(parts.reduce((total, part) => total + part.length, 0));
        let at = 0;
        for (const part of parts) {
          all.set(part, at);
          at += part.length;
        }
        return all;
      },
      fail(reason) {
        if (record.state !== "open") return;
        record.state = reason;
        early.reject(failure(reason));
        closed.resolve(reason);
      },
    };
    const reason = refusal;
    refusal = null;
    opened.push(record);
    await gates.open.pass();
    if (reason) {
      record.fail(reason);
      throw failure(reason);
    }
    const passed = (name) => Promise.race([early.promise, gates[name].pass()]);
    return {
      async write(chunk) {
        record.writes++;
        record.last = chunk.buffer;
        if (record.state === "open") parts.push(chunk.slice());
        await passed("write");
      },
      async end() {
        await passed("end");
        // As the worker, which counts.
        if (record.bytes().length !== size) record.fail("size");
        if (record.state !== "open") throw failure(record.state);
        record.state = "ended";
        closed.resolve();
      },
      abort: () => record.fail("aborted"),
      closed: closed.promise,
    };
  }

  return {
    /** What createDownloads returns, as far as it is used. */
    downloads: {
      open,
      close() {
        for (const record of opened) record.fail("aborted");
      },
    },
    opened,
    /** @param {"open" | "write" | "end"} name */
    hold: (name) => gates[name].hold(),
    /** @param {"open" | "write" | "end"} name */
    release: (name) => gates[name].release(),
    /** @param {string} reason */
    refuse(reason) {
      refusal = reason;
    },
  };
}

/**
 * The names in the central directory of a zip without 64-bit records.
 *
 * @param {Uint8Array} zip
 * @returns {string[]}
 */
export function namesIn(zip) {
  const view = new DataView(zip.buffer);
  const end = zip.length - 22;
  equal(view.getUint32(end, true), 0x06054b50);
  const names = [];
  let at = view.getUint32(end + 16, true);
  for (let left = view.getUint16(end + 10, true); left > 0; left--) {
    equal(view.getUint32(at, true), 0x02014b50);
    const length = view.getUint16(at + 28, true);
    names.push(new TextDecoder().decode(zip.subarray(at + 46, at + 46 + length)));
    at += 46 + length + view.getUint16(at + 30, true);
  }
  return names;
}
