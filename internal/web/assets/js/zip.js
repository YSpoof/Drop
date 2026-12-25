// A zip without compression, put together from header bytes and the Blobs of the
// files themselves, so no content is read. Size and CRC-32 must be known.

const max32 = 0xffffffff;
const max16 = 0xffff;
const utf8Flag = 0x0800;
const versionStore = 20;
const versionZip64 = 45;
// The range of Date, which a time on the wire can leave.
const maxDate = 8.64e15;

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
export function zipParts(entries, {limit32 = max32, limit16 = max16} = {}) {
  const encoder = new TextEncoder();
  const parts = [];
  const central = [];
  let offset = 0;
  let centralSize = 0;

  for (const {name, size, crc, time: modified, blob} of entries) {
    const nameBytes = encoder.encode(name);
    const {time, day} = dosTime(modified);
    const bigSize = size >= limit32;
    const bigOffset = offset >= limit32;
    const version = bigSize || bigOffset ? versionZip64 : versionStore;
    const size32 = bigSize ? max32 : size;
    // Flags, method, time, CRC-32, both sizes and the name length are the same
    // in the local and the central header.
    const shared = [
      [2, utf8Flag], [2, 0], [2, time], [2, day],
      [4, crc], [4, size32], [4, size32], [2, nameBytes.length],
    ];

    const localExtra = zip64Extra(bigSize ? [size, size] : []);
    const local = record([[4, 0x04034b50], [2, version], ...shared, [2, localExtra.length]]);
    parts.push(local, nameBytes, localExtra, blob);

    const values = bigSize ? [size, size] : [];
    if (bigOffset) values.push(offset);
    const centralExtra = zip64Extra(values);
    const header = record([
      [4, 0x02014b50], [2, version], [2, version], ...shared, [2, centralExtra.length],
      [2, 0], [2, 0], [2, 0], [4, 0], [4, bigOffset ? max32 : offset],
    ]);
    central.push(header, nameBytes, centralExtra);
    centralSize += header.length + nameBytes.length + centralExtra.length;
    offset += local.length + nameBytes.length + localExtra.length + size;
  }

  const count = entries.length;
  const bigCount = count >= limit16;
  const bigCentralSize = centralSize >= limit32;
  const bigCentralOffset = offset >= limit32;
  const end = [];
  if (bigCount || bigCentralSize || bigCentralOffset) {
    end.push(
      record([
        [4, 0x06064b50], [8, 44], [2, versionZip64], [2, versionZip64], [4, 0], [4, 0],
        [8, count], [8, count], [8, centralSize], [8, offset],
      ]),
      record([[4, 0x07064b50], [4, 0], [8, offset + centralSize], [4, 1]]),
    );
  }
  const count16 = bigCount ? max16 : count;
  end.push(record([
    [4, 0x06054b50], [2, 0], [2, 0], [2, count16], [2, count16],
    [4, bigCentralSize ? max32 : centralSize], [4, bigCentralOffset ? max32 : offset], [2, 0],
  ]));
  return [...parts, ...central, ...end];
}
