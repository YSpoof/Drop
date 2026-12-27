// A zip without compression, put together from header bytes and the Blobs of the
// files themselves, so no content is read. Size and CRC-32 must be known.

import {centralHeader, endRecords, localHeader} from "./zipStream.js";

/**
 * @typedef {object} ZipEntry
 * @property {string} name path in the zip, with "/" separators
 * @property {number} size bytes of the file
 * @property {number} crc CRC-32 of the file
 * @property {number} time modification time in milliseconds since 1970
 * @property {Blob} blob the content, of `size` bytes
 */

/**
 * The parts of a zip that stores the entries in their order: `new Blob(parts)`
 * is the zip. It takes the 64-bit records only for what does not fit otherwise.
 *
 * @param {ZipEntry[]} entries
 * @param {{limit32?: number, limit16?: number}} [limits] from which size or
 *   position, and from which number of entries, the 64-bit form is taken; lower
 *   only in tests
 * @returns {(Uint8Array | Blob)[]}
 */
export function zipParts(entries, {limit32, limit16} = {}) {
  const encoder = new TextEncoder();
  const parts = [];
  const central = [];
  let offset = 0;
  let centralSize = 0;

  for (const {name, size, crc, time, blob} of entries) {
    const entry = {name: encoder.encode(name), size, crc, time, offset};
    const local = localHeader(entry, limit32);
    parts.push(local, blob);
    const header = centralHeader(entry, limit32);
    central.push(header);
    centralSize += header.length;
    offset += local.length + size;
  }

  const end = endRecords(entries.length, offset, centralSize, {limit32, limit16});
  return [...parts, ...central, end];
}
