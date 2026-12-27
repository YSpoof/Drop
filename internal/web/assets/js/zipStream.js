// A zip without compression: the records of the format, and a writer whose files
// arrive one after the other, so that the CRC-32 of each follows its content.
// It only returns byte arrays, so it runs in a page and in a service worker.

import {crc32Update} from "./crc32.js";

const max32 = 0xffffffff;
const max16 = 0xffff;
// The CRC-32 and the sizes follow the content, in a data descriptor.
const descriptorFlag = 0x0008;
const utf8Flag = 0x0800;
const versionStore = 20;
const versionZip64 = 45;
// The range of Date, which a time on the wire can leave.
const maxDate = 8.64e15;
const encoder = new TextEncoder();

// A record of little-endian fields, each given as [width in bytes, value].
function record(fields) {
  const bytes = new Uint8Array(fields.reduce((total, [width]) => total + width, 0));
  const view = new DataView(bytes.buffer);
  let at = 0;
  for (const [width, value] of fields) {
    switch (width) {
      case 2:
        view.setUint16(at, value, true);
        break;
      case 4:
        view.setUint32(at, value, true);
        break;
      case 8:
        view.setBigUint64(at, BigInt(value), true);
        break;
    }
    at += width;
  }
  return bytes;
}

function join(arrays) {
  const bytes = new Uint8Array(arrays.reduce((total, array) => total + array.length, 0));
  let at = 0;
  for (const array of arrays) {
    bytes.set(array, at);
    at += array.length;
  }
  return bytes;
}

// The extra field of the 64-bit values that did not fit into their header.
function zip64Extra(values) {
  if (values.length === 0) return new Uint8Array(0);
  return record([[2, 1], [2, values.length * 8], ...values.map((value) => [8, value])]);
}

// The time of the format: the local time of the browser, in steps of 2 seconds,
// from 1980 to 2107.
function dosTime(milliseconds) {
  const date = new Date(Math.min(maxDate, Math.max(-maxDate, milliseconds)));
  const year = date.getFullYear();
  if (year < 1980) return {time: 0, day: (1 << 5) | 1};
  if (year > 2107) return {time: (23 << 11) | (59 << 5) | 29, day: (127 << 9) | (12 << 5) | 31};
  return {
    time: (date.getHours() << 11) | (date.getMinutes() << 5) | (date.getSeconds() >> 1),
    day: ((year - 1980) << 9) | ((date.getMonth() + 1) << 5) | date.getDate(),
  };
}

/**
 * What the headers of an entry hold.
 *
 * @typedef {object} ZipHeader
 * @property {Uint8Array} name path in the zip in UTF-8, with "/" separators
 * @property {number} size bytes of the file
 * @property {number} crc CRC-32 of the file
 * @property {number} time modification time in milliseconds since 1970
 * @property {number} offset where the local header begins
 * @property {number} [flags] general purpose bits besides the UTF-8 one
 */

// The flags, method, time, CRC-32, both sizes and the name length are the same
// in the local and the central header.
function sharedFields({name, size, crc, time: modified, flags = 0}, limit32) {
  const {time, day} = dosTime(modified);
  const size32 = size >= limit32 ? max32 : size;
  return [
    [2, utf8Flag | flags], [2, 0], [2, time], [2, day],
    [4, crc], [4, size32], [4, size32], [2, name.length],
  ];
}

const versionOf = ({size, offset}, limit32) =>
  size >= limit32 || offset >= limit32 ? versionZip64 : versionStore;

/**
 * The header in front of the content of an entry.
 *
 * @param {ZipHeader} entry
 * @param {number} [limit32] from which size or position the 64-bit form is
 *   taken; lower only in tests
 * @returns {Uint8Array}
 */
export function localHeader(entry, limit32 = max32) {
  const {name, size} = entry;
  const extra = zip64Extra(size >= limit32 ? [size, size] : []);
  const header = record([
    [4, 0x04034b50], [2, versionOf(entry, limit32)], ...sharedFields(entry, limit32), [2, extra.length],
  ]);
  return join([header, name, extra]);
}

/**
 * The header of an entry in the central directory.
 *
 * @param {ZipHeader} entry
 * @param {number} [limit32] as for localHeader
 * @returns {Uint8Array}
 */
export function centralHeader(entry, limit32 = max32) {
  const {name, size, offset} = entry;
  const values = size >= limit32 ? [size, size] : [];
  if (offset >= limit32) values.push(offset);
  const extra = zip64Extra(values);
  const version = versionOf(entry, limit32);
  const header = record([
    [4, 0x02014b50], [2, version], [2, version], ...sharedFields(entry, limit32), [2, extra.length],
    [2, 0], [2, 0], [2, 0], [4, 0], [4, offset >= limit32 ? max32 : offset],
  ]);
  return join([header, name, extra]);
}

/**
 * The records after the central directory.
 *
 * @param {number} count entries
 * @param {number} centralOffset where the central directory begins
 * @param {number} centralSize
 * @param {{limit32?: number, limit16?: number}} [limits] from which size or
 *   position, and from which number of entries, the 64-bit form is taken; lower
 *   only in tests
 * @returns {Uint8Array}
 */
export function endRecords(count, centralOffset, centralSize, {limit32 = max32, limit16 = max16} = {}) {
  const bigCount = count >= limit16;
  const bigCentralSize = centralSize >= limit32;
  const bigCentralOffset = centralOffset >= limit32;
  const end = [];
  if (bigCount || bigCentralSize || bigCentralOffset) {
    end.push(
      record([
        [4, 0x06064b50], [8, 44], [2, versionZip64], [2, versionZip64], [4, 0], [4, 0],
        [8, count], [8, count], [8, centralSize], [8, centralOffset],
      ]),
      record([[4, 0x07064b50], [4, 0], [8, centralOffset + centralSize], [4, 1]]),
    );
  }
  const count16 = bigCount ? max16 : count;
  end.push(record([
    [4, 0x06054b50], [2, 0], [2, 0], [2, count16], [2, count16],
    [4, bigCentralSize ? max32 : centralSize], [4, bigCentralOffset ? max32 : centralOffset], [2, 0],
  ]));
  return join(end);
}

// The CRC-32 and the sizes of an entry, behind its content.
function descriptor({size, crc}) {
  const width = size >= max32 ? 8 : 4;
  return record([[4, 0x08074b50], [4, crc], [width, size], [width, size]]);
}

/**
 * @typedef {object} ZipStreamEntry
 * @property {string} name path in the zip, with "/" separators
 * @property {number} size bytes of the file
 * @property {number} [time] modification time in milliseconds since 1970
 */

// Where everything lies, which names and sizes alone decide.
function plan(entries) {
  let offset = 0;
  let centralSize = 0;
  const placed = entries.map(({name, size, time = 0}) => {
    const bytes = encoder.encode(name);
    if (bytes.length > max16 || !Number.isSafeInteger(size) || size < 0) {
      throw new RangeError(`zip: no entry with a name of ${bytes.length} bytes and ${size} bytes of content`);
    }
    const entry = {name: bytes, size, time, offset, crc: 0, flags: descriptorFlag};
    offset += localHeader(entry).length + size + descriptor(entry).length;
    centralSize += centralHeader(entry).length;
    return entry;
  });
  const end = endRecords(placed.length, offset, centralSize);
  const length = offset + centralSize + end.length;
  if (!Number.isSafeInteger(length)) throw new RangeError("zip: too long to count its bytes");
  return {placed, end, length};
}

/**
 * The bytes of the whole zip that createZip writes for these entries. Throws a
 * RangeError when that is not a safe integer, or when an entry does not fit
 * into a zip.
 *
 * @param {ZipStreamEntry[]} entries
 * @returns {number}
 */
export function zipLength(entries) {
  return plan(entries).length;
}

/**
 * Writes the zip of the entries: for each one, in their order, next(), its
 * content() and endEntry(), and at the end finish(). What these return and the
 * chunks of the content, one after the other, are the zip. To stop, drop it.
 *
 * @typedef {object} ZipWriter
 * @property {() => Uint8Array} next begins the next entry and returns the bytes
 *   in front of its content
 * @property {(chunk: Uint8Array) => void} content counts a chunk of the content,
 *   which the caller emits itself
 * @property {() => Uint8Array} endEntry returns the bytes behind the content;
 *   throws when the content does not have the announced size
 * @property {() => Uint8Array} finish returns the central directory and the end
 *   records; throws when entries are missing
 */

/**
 * Throws as zipLength does.
 *
 * @param {ZipStreamEntry[]} entries
 * @param {{checksum?: typeof crc32Update}} [options] replaced only in tests,
 *   which count gigabytes of content without having them
 * @returns {ZipWriter}
 */
export function createZip(entries, {checksum = crc32Update} = {}) {
  const {placed, end} = plan(entries);
  let ended = 0;
  // The entry between next() and endEntry(), and the bytes of its content.
  let current = null;
  let count = 0;

  function begun() {
    if (!current) throw new Error("zip: no entry has begun");
    return current;
  }

  return {
    next() {
      if (current || ended === placed.length) throw new Error("zip: no entry can begin");
      current = placed[ended];
      count = 0;
      return localHeader(current);
    },
    content(chunk) {
      const entry = begun();
      entry.crc = checksum(entry.crc, chunk);
      count += chunk.length;
    },
    endEntry() {
      const entry = begun();
      if (count !== entry.size) throw new Error(`zip: ${count} bytes of content, announced ${entry.size}`);
      current = null;
      ended++;
      return descriptor(entry);
    },
    finish() {
      if (ended !== placed.length) throw new Error(`zip: ${ended} of ${placed.length} entries written`);
      return join([...placed.map((entry) => centralHeader(entry)), end]);
    },
  };
}
