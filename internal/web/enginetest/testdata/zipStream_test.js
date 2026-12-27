// The tests of zipStream.js. zip_stream_test.go also calls build and sparse, and
// reads what they return with Go's archive/zip.
import {equal, throws} from "../harness/assert.js";
import {crc32Update} from "../js/crc32.js";
import {createZip, zipLength} from "../js/zipStream.js";

const max32 = 0xffffffff;
const gib = 2 ** 30;
const encoder = new TextEncoder();
// The most that a stored block of deflate holds.
const block = 65535;

// The bytes of a file as stored blocks, each behind 5 bytes of header.
const packed = (size) => size + 5 * Math.max(1, Math.ceil(size / block));

// The local time of the browser, and the same as the zip states it.
const usual = {time: new Date(2019, 0, 2, 3, 4, 6).getTime(), stamp: "2019-01-02 03:04:06"};

function file(name, content) {
  const data = typeof content === "string" ? encoder.encode(content) : content;
  return {name, data, ...usual};
}

const bytes = (length) => Uint8Array.from({length}, (_, i) => i * 7);

// The content in chunks of uneven sizes, within a block and across several.
function uneven(data) {
  const sizes = [1, 0, 7, 9, 3, 1021, 13, 70_001, 200_003, 65_535];
  const chunks = [];
  for (let at = 0, i = 0; at < data.length; i++) {
    const size = sizes[i % sizes.length];
    chunks.push(data.subarray(at, at + size));
    at += size;
  }
  return chunks;
}

const cases = {
  oneSmallFile: {files: () => [file("a.txt", "hello")]},
  emptyArchive: {files: () => []},
  fileOfSizeZero: {files: () => [file("empty.txt", "")]},
  unusualNames: {
    files: () => [
      file("my holiday notes.txt", "with spaces"),
      file("ação/Über naïve – 日本.txt", "acentos"),
      file("photos/summer trip/😀 beach.jpg", bytes(256)),
    ],
  },
  accentedNames: {
    files: () => [
      file("relatório final.pdf", "relatório"),
      file("ação/é isso.txt", "isso"),
      file("fotos/praia 😀.jpg", bytes(256)),
    ],
  },
  blockLimits: {
    files: () => [0, 1, block, block + 1, 2 * block, 2 * block + 1].map((size) => file(`${size}`, bytes(size))),
  },
  unevenChunks: {files: () => [file("chunked.bin", bytes(3_000_000)), file("after.txt", "after")], split: uneven},
  entries65536: {files: () => Array.from({length: 65536}, (_, i) => file(`f/${i}`, "")), end64: true},
};

const sizesOf = (files) => files.map(({name, data}) => ({name, size: data.length}));

function join(parts) {
  const made = new Uint8Array(parts.reduce((total, part) => total + part.length, 0));
  let at = 0;
  for (const part of parts) {
    made.set(part, at);
    at += part.length;
  }
  return made;
}

// The whole zip of the files, as the owner of a writer emits it.
function write(files, split = (data) => [data]) {
  const zip = createZip(files.map(({name, data, time}) => ({name, time, size: data.length})));
  const parts = [];
  for (const {data} of files) {
    parts.push(zip.next());
    for (const chunk of split(data)) parts.push(...zip.content(chunk));
    parts.push(zip.endEntry());
  }
  parts.push(zip.finish());
  const made = join(parts);
  equal(made.length, zipLength(sizesOf(files)));
  return made;
}

function base64(data) {
  let text = "";
  for (let at = 0; at < data.length; at += 0x8000) {
    text += String.fromCharCode(...data.subarray(at, at + 0x8000));
  }
  return btoa(text);
}

/**
 * The zip of a case, and what Go has to find in it.
 *
 * @param {string} name a key of cases
 */
export function build(name) {
  const {files: make, split, end64 = false} = cases[name];
  const files = make();
  return {
    zip: base64(write(files, split)),
    end64,
    files: files.map(({name, data, stamp}) => ({name, data: base64(data), stamp, zip64: 0, deflated: true})),
  };
}

// Content of gigabytes is a stand-in that only has a length, and views of it: it
// is counted and cut into blocks, and left out of the CRC-32.
const standIn = (length) => ({length, subarray: (from, to) => standIn(to - from)});
const counted = {
  checksum: (crc, chunk) => (chunk instanceof Uint8Array ? crc32Update(crc, chunk) : crc),
};

// Everything the writer emits for entries of the given sizes: each entry's local
// header, block headers and descriptor, and the end of the zip, all of them also
// with their positions. Small contents are zeros, big ones are only counted.
function emitted(sizes) {
  const entries = sizes.map((size, i) => ({name: `${i}`, size, time: usual.time}));
  const zip = createZip(entries, counted);
  const pieces = [];
  let length = 0;
  const emit = (piece) => {
    if (piece instanceof Uint8Array) pieces.push({at: length, bytes: piece});
    length += piece.length;
    return piece;
  };
  const made = sizes.map((size) => {
    const local = emit(zip.next());
    const content = zip.content(size < 1024 ? new Uint8Array(size) : standIn(size)).map(emit);
    // A block is its header, then what is viewed of the content.
    const blocks = content.filter((_, i) => i % 2 === 0);
    return {local, blocks, descriptor: emit(zip.endEntry())};
  });
  const end = emit(zip.finish());
  equal(length, zipLength(entries));
  return {length, pieces, entries: made, end};
}

/**
 * The records of a zip of the given sizes, too long to be held whole.
 *
 * @param {number[]} sizes
 */
export function sparse(sizes) {
  const {length, pieces} = emitted(sizes);
  return {length, pieces: pieces.map(({at, bytes}) => ({at, bytes: base64(bytes)}))};
}

// The fields of a record from a position on, each of the given width.
function fields(record, from, ...widths) {
  const view = new DataView(record.buffer, record.byteOffset, record.byteLength);
  let at = from;
  return widths.map((width) => {
    let value;
    switch (width) {
      case 1:
        value = view.getUint8(at);
        break;
      case 2:
        value = view.getUint16(at, true);
        break;
      case 4:
        value = view.getUint32(at, true);
        break;
      case 8:
        value = Number(view.getBigUint64(at, true));
        break;
    }
    at += width;
    return value;
  });
}

// The records of a zip of entries with names of one byte: those of each entry,
// and the central headers one by one.
function records(sizes) {
  const {length, entries, end} = emitted(sizes);
  const central = [];
  let at = 0;
  for (let i = 0; i < sizes.length; i++) {
    const [name, extra] = fields(end, at + 28, 2, 2);
    central.push(end.subarray(at, at + 46 + name + extra));
    at += 46 + name + extra;
  }
  return {length, entries, central, end: end.subarray(at)};
}

// An entry of a zip with names of one byte that needs no 64-bit values.
const plainLength = (size) => 30 + 1 + packed(size) + 16 + 46 + 1;

export const tests = {
  oneSmallFile() {
    const made = write(cases.oneSmallFile.files());
    equal(made.length, 30 + 5 + 10 + 16 + 46 + 5 + 22);
    // Version, flags, method; then CRC-32 and both sizes of the local header.
    equal(fields(made, 4, 2, 2, 2), [20, 0x808, 8]);
    equal(fields(made, 14, 4, 4, 4), [0, 10, 5]);
    // The only block is the last one: its length and the complement of that.
    equal(fields(made, 35, 1, 2, 2), [1, 5, 0xfffa]);
    equal(made.subarray(40, 45), encoder.encode("hello"));
    equal(fields(made, 45, 4, 4, 4, 4), [0x08074b50, 0x3610a686, 10, 5]);
    // The central header: made on Unix, and the mode of a regular file.
    equal(fields(made, 65, 2, 2), [0x0314, 20]);
    equal(fields(made, 99, 4), [0x81a40000]);
  },
  anEmptyArchive() {
    const made = write([]);
    equal(made.length, 22);
    equal(fields(made, 0, 4, 2, 2, 2, 2, 4, 4), [0x06054b50, 0, 0, 0, 0, 0, 0]);
  },
  aFileOfSizeZero() {
    const made = write(cases.fileOfSizeZero.files());
    equal(made.length, 30 + 9 + 5 + 16 + 46 + 9 + 22);
    // One empty block, which is the last.
    equal(fields(made, 39, 1, 2, 2), [1, 0, 0xffff]);
    equal(fields(made, 44, 4, 4, 4, 4), [0x08074b50, 0, 5, 0]);
  },
  namesWithAccentsEmojiAndFolders() {
    write(cases.unusualNames.files());
  },
  lengthsAtTheBlockLimits() {
    const empty = zipLength([{name: "a", size: 0}]);
    for (const [size, blocks] of [[0, 1], [1, 1], [block, 1], [block + 1, 2], [2 * block, 2], [2 * block + 1, 3]]) {
      write([file("a", bytes(size))]);
      equal(zipLength([{name: "a", size}]) - empty, size + 5 * (blocks - 1));
    }
  },
  aChunkIsCutIntoViewsAtTheBlockLimits() {
    const data = bytes(2 * block + 1);
    const zip = createZip([{name: "a", size: data.length}]);
    zip.next();
    const pieces = zip.content(data);
    equal(pieces.map((piece) => piece.length), [5, block, 5, block, 5, 1]);
    equal([0, 2, 4].map((i) => [...pieces[i]]), [[0, 255, 255, 0, 0], [0, 255, 255, 0, 0], [1, 1, 0, 254, 255]]);
    equal([1, 3, 5].map((i) => [pieces[i].buffer === data.buffer, pieces[i].byteOffset]),
      [[true, 0], [true, block], [true, 2 * block]]);
  },
  contentInUnevenChunks() {
    const files = cases.unevenChunks.files();
    equal(write(files, uneven), write(files));
  },
  async contentShorterThanAnnounced() {
    const zip = createZip([{name: "a", size: 3}]);
    zip.next();
    zip.content(bytes(2));
    await throws(() => zip.endEntry(), /2 bytes of content, announced 3/);
  },
  async contentLongerThanAnnounced() {
    const zip = createZip([{name: "a", size: 3}]);
    zip.next();
    zip.content(bytes(2));
    await throws(() => zip.content(bytes(2)), /more content than the 3 bytes announced/);
  },
  async finishBeforeAllEntries() {
    const zip = createZip([{name: "a", size: 0}, {name: "b", size: 0}]);
    await throws(() => zip.finish(), /0 of 2/);
    zip.next();
    zip.endEntry();
    await throws(() => zip.finish(), /1 of 2/);
    zip.next();
    await throws(() => zip.finish(), /1 of 2/);
  },
  async callsOutOfOrder() {
    const zip = createZip([{name: "a", size: 0}]);
    await throws(() => zip.content(bytes(1)), /no entry has begun/);
    await throws(() => zip.endEntry(), /no entry has begun/);
    zip.next();
    await throws(() => zip.next(), /no entry can begin/);
    zip.endEntry();
    await throws(() => zip.next(), /no entry can begin/);
  },
  async whatAZipCannotHold() {
    for (const size of [-1, 1.5, NaN, undefined, 2 ** 53]) {
      await throws(() => zipLength([{name: "a", size}]), /RangeError/);
    }
    await throws(() => zipLength([{name: "a", size: Number.MAX_SAFE_INTEGER}]), /RangeError/);
    await throws(() => createZip([{name: "é".repeat(32768), size: 0}]), /RangeError.*65536 bytes/);
    zipLength([{name: "x".repeat(65535), size: 0}]);
  },
  entryJustBelowFourGiB() {
    // With the headers of its 65533 blocks one byte short of the limit.
    const size = max32 - 1 - 5 * 65533;
    equal(packed(size), max32 - 1);
    const {length, entries: [{local, descriptor}], central, end} = records([size]);
    // The central directory begins behind the limit, the entry does not: only
    // the end takes the 64-bit records.
    equal(length, plainLength(size) + 56 + 20 + 22);
    equal(fields(local, 4, 2), [20]);
    equal(fields(local, 18, 4, 4), [max32 - 1, size]);
    equal(descriptor.length, 16);
    equal(fields(central[0], 30, 2), [0]);
    equal(end.length, 56 + 20 + 22);
    // One byte of content more takes them for both headers and the descriptor.
    equal(zipLength([{name: "0", size: size + 1}]) - length, 1 + 20 + 8 + 20);
  },
  entryWhoseBlocksReachFourGiB() {
    const size = max32 - 5 * 65533;
    const {entries: [{local, descriptor}], central} = records([size]);
    equal(fields(local, 18, 4, 4), [max32, max32]);
    equal(fields(local, 31, 2, 2, 8, 8), [1, 16, size, max32]);
    equal(fields(descriptor, 8, 8, 8), [max32, size]);
    equal(fields(central[0], 47, 2, 2, 8, 8), [1, 16, size, max32]);
  },
  entryOfFiveGiB() {
    const size = 5 * gib;
    const {entries: [{local, blocks, descriptor}], central} = records([size]);

    equal(fields(local, 4, 2), [45]);
    equal(fields(local, 14, 4, 4, 4, 2, 2), [0, max32, max32, 1, 20]);
    equal(fields(local, 31, 2, 2, 8, 8), [1, 16, size, packed(size)]);

    equal(blocks.length, Math.ceil(size / block));
    equal(fields(blocks[0], 0, 1, 2), [0, block]);
    equal(fields(blocks.at(-1), 0, 1, 2), [1, size % block]);

    equal(fields(descriptor, 0, 4, 4, 8, 8), [0x08074b50, 0, packed(size), size]);
    equal(descriptor.length, 24);

    equal(fields(central[0], 4, 2, 2), [0x032d, 45]);
    equal(fields(central[0], 20, 4, 4), [max32, max32]);
    equal(fields(central[0], 47, 2, 2, 8, 8), [1, 16, size, packed(size)]);
    equal(central[0].length, 46 + 1 + 20);
  },
  offsetAboveFourGiB() {
    const size = 3 * gib;
    const {length, entries, central, end} = records([size, size, 1]);
    const second = 30 + 1 + packed(size) + 16;
    const offset = 2 * second;

    // Only the central header of the third one needs 64 bits.
    equal(fields(entries[2].local, 4, 2), [45]);
    equal(fields(entries[2].local, 18, 4, 4, 2, 2), [6, 1, 1, 0]);
    equal(entries[2].descriptor.length, 16);
    equal(fields(central[1], 42, 4), [second]);
    equal(fields(central[2], 42, 4), [max32]);
    equal(fields(central[2], 30, 2), [12]);
    equal(fields(central[2], 47, 2, 2, 8), [1, 8, offset]);

    const centralSize = central.reduce((total, header) => total + header.length, 0);
    const centralOffset = offset + 30 + 1 + packed(1) + 16;
    equal(fields(end, 0, 4), [0x06064b50]);
    equal(fields(end, 24, 8, 8, 8, 8), [3, 3, centralSize, centralOffset]);
    equal(fields(end, 56, 4, 4, 8), [0x07064b50, 0, centralOffset + centralSize]);
    equal(fields(end, 76 + 16, 4), [max32]);
    equal(length, centralOffset + centralSize + 56 + 20 + 22);
  },
};
