// Pairs of files in the folder "received": <key>.data holds the bytes of a
// received file and <key>.json its record. Runs in the storage worker.
import {crc32Update} from "./crc32.js";

const recordSpare = 64;
const openTries = 20;
const inspectedAtOnce = 100;
const fileName = /^([0-9a-f]{64}(?:-[1-9][0-9]*)?)\.(?:data|json)$/;

/**
 * The content of a .json file: the content identity, how many bytes were
 * flushed and their CRC-32, whether the file is finished, the time of its last
 * save or 0, the time of the last write, and the page that wrote it. In the
 * file a last field `check` follows, the CRC-32 of the JSON without it: a write
 * that a power loss cut can leave valid JSON with a count of mixed digits.
 *
 * @typedef {import("./receiver.js").Content & {stored: number, crc: number,
 *   done: boolean, saved: number, time: number, page: string}} FileRecord
 */

/**
 * A pair that is open for this page alone. The record and the sizes are those
 * at its opening; the record is undefined when it was unreadable.
 *
 * @typedef {{data: FileSystemSyncAccessHandle, json: FileSystemSyncAccessHandle,
 *   record?: FileRecord, dataSize: number, recordSize: number}} LockedPair
 */

/** An error with the reason that the peer is told. */
export class ReasonError extends Error {
  /**
   * @param {import("./store.js").StoreReason} reason
   * @param {string} message
   */
  constructor(reason, message) {
    super(message);
    this.reason = reason;
  }
}

/**
 * Returns an error with a reason, whatever a browser has thrown.
 *
 * @param {unknown} error
 * @returns {ReasonError}
 */
export function withReason(error) {
  if (error instanceof ReasonError) return error;
  return new ReasonError(isFull(error) ? "space" : "write", String(error));
}

/**
 * Whether there is no space left. Firefox gives the error of `truncate` its
 * internal name.
 *
 * @param {{name: string}} error
 */
export const isFull = ({name}) => name === "QuotaExceededError" || name === "NS_ERROR_FILE_NO_DEVICE_SPACE";

/**
 * Whether a file is open elsewhere. Safari has a name of its own for it.
 *
 * @param {{name: string}} error
 */
export const isLocked = ({name}) => name === "NoModificationAllowedError" || name === "InvalidStateError";

/** @param {{name: string}} error */
export const isMissing = ({name}) => name === "NotFoundError";

const encode = (record) => new TextEncoder().encode(JSON.stringify(record));
const checkOf = (record) => crc32Update(0, encode(record));

const isCount = (value) => Number.isSafeInteger(value) && value >= 0;

/**
 * @param {string} text
 * @param {number} [dataSize] the size of the data file, when it is at hand
 * @returns {FileRecord | undefined} undefined unless it fits to the data
 */
function parseRecord(text, dataSize) {
  let check;
  let record;
  try {
    ({check, ...record} = JSON.parse(text));
  } catch {
    return undefined;
  }
  const available = dataSize ?? record.size;
  const valid =
    check === checkOf(record) &&
    [record.deviceId, record.name, record.head, record.page].every((v) => typeof v === "string") &&
    [record.size, record.stored, record.crc, record.saved].every(isCount) &&
    Number.isFinite(record.mtime) &&
    Number.isFinite(record.time) &&
    record.stored <= Math.min(record.size, available) &&
    (!record.done || (record.stored === record.size && available === record.size));
  return valid ? record : undefined;
}

/**
 * Reads the record of an open file.
 *
 * @param {FileSystemSyncAccessHandle} json
 * @param {number} [dataSize]
 * @returns {FileRecord | undefined}
 */
export function readRecord(json, dataSize) {
  const bytes = new Uint8Array(json.getSize());
  json.read(bytes, {at: 0});
  return parseRecord(new TextDecoder().decode(bytes), dataSize);
}

/**
 * Replaces the record in one write. Spaces cover the rest of a longer one, so
 * a crash of the tab leaves the old or the new record. A new file gets some
 * more of them, so that its record can still change when no space is left.
 *
 * @param {FileSystemSyncAccessHandle} json
 * @param {FileRecord} record
 */
export function writeRecord(json, record) {
  const text = encode({...record, check: checkOf(record)});
  const bytes = new Uint8Array(Math.max(text.length, json.getSize() || text.length + recordSpare)).fill(0x20);
  bytes.set(text);
  if (json.write(bytes, {at: 0}) !== bytes.length) throw new ReasonError("space", "record cut short");
}

/**
 * Closes a pair. Closing it twice does nothing.
 *
 * @param {LockedPair} pair
 */
export function unlock({data, json}) {
  data.close();
  json.close();
}

/** The folder with the pairs, on disk or in memory. */
export class PairFolder {
  #folder;

  /** @param {FileSystemDirectoryHandle | import("./storeMemory.js").MemoryFolder} folder */
  constructor(folder) {
    this.#folder = folder;
  }

  /** @returns {Promise<string[]>} the keys of all pairs, also of incomplete ones */
  async keys() {
    const keys = new Set();
    for await (const name of this.#folder.keys()) {
      const match = fileName.exec(name);
      if (match) keys.add(match[1]);
    }
    return [...keys];
  }

  /**
   * Reads a pair without locking it. What it finds in an unfinished one can be
   * outdated at once.
   *
   * @param {string} key
   */
  async inspect(key) {
    const [data, json] = await Promise.all([this.#file(`${key}.data`), this.#file(`${key}.json`)]);
    const text = await json?.text().catch(() => "");
    return {
      key,
      file: data,
      exists: Boolean(data ?? json),
      size: data?.size ?? 0,
      changed: (data ?? json)?.lastModified ?? 0,
      record: parseRecord(text ?? "", data?.size ?? 0),
    };
  }

  /**
   * Inspects many pairs without opening thousands of files at once.
   *
   * @param {string[]} keys
   */
  async inspectAll(keys) {
    const pairs = [];
    for (let i = 0; i < keys.length; i += inspectedAtOnce) {
      const some = keys.slice(i, i + inspectedAtOnce);
      pairs.push(...(await Promise.all(some.map((key) => this.inspect(key)))));
    }
    return pairs;
  }

  /**
   * Opens a pair for this page alone. Fails with `inUse` when another tab has
   * it, and returns undefined when there is none and create is not set.
   *
   * @param {string} key
   * @param {boolean} create
   * @returns {Promise<LockedPair | undefined>}
   */
  async lock(key, create) {
    let data;
    let json;
    try {
      data = await this.#open(`${key}.data`, create);
      json = await this.#open(`${key}.json`, true);
      const dataSize = data.getSize();
      return {data, json, dataSize, recordSize: json.getSize(), record: readRecord(json, dataSize)};
    } catch (error) {
      data?.close();
      json?.close();
      if (isLocked(error)) throw new ReasonError("inUse", `${key} is in use`);
      if (!create && !data && isMissing(error)) return undefined;
      throw error;
    }
  }

  /**
   * Opens only the record of an existing pair, for this page alone.
   *
   * @param {string} key
   * @returns {Promise<FileSystemSyncAccessHandle>}
   */
  openRecord(key) {
    return this.#open(`${key}.json`, false);
  }

  /**
   * Deletes a locked pair. What another tab opens in between stays, but empty.
   *
   * @param {string} key
   * @param {LockedPair} pair
   */
  async remove(key, pair) {
    try {
      // The count goes first: it must never describe other data.
      pair.json.truncate(0);
      pair.data.truncate(0);
    } finally {
      unlock(pair);
    }
    for (const name of [`${key}.json`, `${key}.data`]) {
      await this.#folder.removeEntry(name).catch(() => {});
    }
  }

  /**
   * Fails unless the storage takes files. One without space passes, also when
   * the write is only cut short: it can be full of files that are not saved.
   *
   * @param {string} name of the file for the test
   */
  async test(name) {
    try {
      const file = await this.#open(name, true);
      try {
        file.write(new Uint8Array(1), {at: 0});
        file.flush();
      } finally {
        file.close();
      }
    } catch (error) {
      if (!isFull(error)) throw error;
    } finally {
      await this.#folder.removeEntry(name).catch(() => {});
    }
  }

  async #file(name) {
    try {
      return await (await this.#folder.getFileHandle(name)).getFile();
    } catch {
      return undefined;
    }
  }

  async #open(name, create) {
    for (let tries = 1; ; tries++) {
      const handle = await this.#folder.getFileHandle(name, {create});
      try {
        return await handle.createSyncAccessHandle();
      } catch (error) {
        // Another tab can delete a file between the two steps.
        if (!create || !isMissing(error) || tries === openTries) throw error;
      }
    }
  }
}
