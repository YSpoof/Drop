// The tests of zipStream.js. zip_stream_test.go also calls build and sparse, and
// reads what they return with Go's archive/zip.
import {equal, throws} from "../harness/assert.js";
import {crc32Update} from "../js/crc32.js";
import {createZip, zipLength} from "../js/zipStream.js";

const max32 = 0xffffffff;
const gib = 2 ** 30;
const encoder = new TextEncoder();

// The local time of the browser, and the same as the zip states it.
const usual = {time: new Date(2019, 0, 2, 3, 4, 6).getTime(), stamp: "2019-01-02 03:04:06"};

function file(name, content) {
  const data = typeof content === "string" ? encoder.encode(content) : content;
  return {name, data, ...usual};
}

const bytes = (length) => Uint8Array.from({length}, (_, i) => i * 7);

// The content in chunks of uneven sizes, none a multiple of the step of the CRC.
function uneven(data) {
  const sizes = [1, 0, 7, 9, 3, 1021, 13];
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
  unevenChunks: {files: () => [file("chunked.bin", bytes(20_000)), file("after.txt", "after")], split: uneven},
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
    for (const chunk of split(data)) {
      zip.content(chunk);
      parts.push(chunk);
    }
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
    files: files.map(({name, data, stamp}) => ({name, data: base64(data), stamp, zip64: 0})),
  };
}

// Content of gigabytes is a stand-in that only has a length: it is counted, and
// left out of the CRC-32.
const counted = {
  checksum: (crc, chunk) => (chunk instanceof Uint8Array ? crc32Update(crc, chunk) : crc),
};

// Everything the writer emits for entries of the given sizes, with the position
// of each piece in the zip. Small contents are zeros, big ones are only counted.
function headers(sizes) {
  const entries = sizes.map((size, i) => ({name: `${i}`, size, time: usual.time}));
  const zip = createZip(entries, counted);
  const pieces = [];
  let length = 0;
  const emit = (piece) => {
    pieces.push({at: length, bytes: piece});
    length += piece.length;
  };
  for (const size of sizes) {
    emit(zip.next());
    zip.content(size < 1024 ? new Uint8Array(size) : {length: size});
    length += size;
    emit(zip.endEntry());
  }
  emit(zip.finish());
  equal(length, zipLength(entries));
  return {length, pieces};
}

/**
 * The records of a zip of the given sizes, too long to be held whole.
 *
 * @param {number[]} sizes
 */
export function sparse(sizes) {
  const {length, pieces} = headers(sizes);
  return {length, pieces: pieces.map(({at, bytes}) => ({at, bytes: base64(bytes)}))};
}

// The fields of a record from a position on, each of the given width.
function fields(record, from, ...widths) {
  const view = new DataView(record.buffer, record.byteOffset, record.byteLength);
  let at = from;
  return widths.map((width) => {
    let value;
    switch (width) {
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

// The records of each entry and of the end of a zip of entries with names of one
// byte.
function records(sizes) {
  const {length, pieces} = headers(sizes);
  const end = pieces.at(-1).bytes;
  const central = [];
  let at = 0;
  for (let i = 0; i < sizes.length; i++) {
    const [name, extra] = fields(end, at + 28, 2, 2);
    central.push(end.subarray(at, at + 46 + name + extra));
    at += 46 + name + extra;
  }
  return {
    length,
    local: sizes.map((_, i) => pieces[2 * i].bytes),
    descriptor: sizes.map((_, i) => pieces[2 * i + 1].bytes),
    central,
    end: end.subarray(at),
  };
}

// An entry of a zip with names of one byte that needs no 64-bit values.
const plainLength = (size) => 30 + 1 + size + 16 + 46 + 1;

export const tests = {
  oneSmallFile() {
    const made = write(cases.oneSmallFile.files());
    equal(made.length, 30 + 5 + 5 + 16 + 46 + 5 + 22);
    // Version, flags, method; then CRC-32 and both sizes of the local header.
    equal(fields(made, 4, 2, 2, 2), [20, 0x808, 0]);
    equal(fields(made, 14, 4, 4, 4), [0, 5, 5]);
    equal(fields(made, 40, 4, 4, 4, 4), [0x08074b50, 0x3610a686, 5, 5]);
  },
  anEmptyArchive() {
    const made = write([]);
    equal(made.length, 22);
    equal(fields(made, 0, 4, 2, 2, 2, 2, 4, 4), [0x06054b50, 0, 0, 0, 0, 0, 0]);
  },
  aFileOfSizeZero() {
    const made = write(cases.fileOfSizeZero.files());
    equal(made.length, 30 + 9 + 16 + 46 + 9 + 22);
  },
  namesWithAccentsEmojiAndFolders() {
    write(cases.unusualNames.files());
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
    zip.content(bytes(2));
    await throws(() => zip.endEntry(), /4 bytes of content, announced 3/);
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
    const size = max32 - 1;
    const {length, local, descriptor, central, end} = records([size]);
    // The central directory begins behind the limit, the entry does not: only
    // the end takes the 64-bit records.
    equal(length, plainLength(size) + 56 + 20 + 22);
    equal(fields(local[0], 4, 2), [20]);
    equal(fields(local[0], 18, 4, 4), [size, size]);
    equal(descriptor[0].length, 16);
    equal(fields(central[0], 30, 2), [0]);
    equal(end.length, 56 + 20 + 22);
    // One byte more takes them for both headers and the descriptor, too.
    equal(zipLength([{name: "0", size: max32}]) - length, 1 + 20 + 8 + 20);
  },
  entryOfFiveGiB() {
    const size = 5 * gib;
    const {local, descriptor, central} = records([size]);

    equal(fields(local[0], 4, 2), [45]);
    equal(fields(local[0], 14, 4, 4, 4, 2, 2), [0, max32, max32, 1, 20]);
    equal(fields(local[0], 31, 2, 2, 8, 8), [1, 16, size, size]);

    equal(fields(descriptor[0], 0, 4, 4, 8, 8), [0x08074b50, 0, size, size]);
    equal(descriptor[0].length, 24);

    equal(fields(central[0], 4, 2, 2), [45, 45]);
    equal(fields(central[0], 20, 4, 4), [max32, max32]);
    equal(fields(central[0], 47, 2, 2, 8, 8), [1, 16, size, size]);
    equal(central[0].length, 46 + 1 + 20);
  },
  offsetAboveFourGiB() {
    const size = 3 * gib;
    const {length, local, descriptor, central, end} = records([size, size, 1]);
    const offset = 2 * (30 + 1 + size + 16);

    // Only the central header of the third one needs 64 bits.
    equal(fields(local[2], 4, 2), [45]);
    equal(fields(local[2], 18, 4, 4, 2, 2), [1, 1, 1, 0]);
    equal(descriptor[2].length, 16);
    equal(fields(central[1], 42, 4), [30 + 1 + size + 16]);
    equal(fields(central[2], 42, 4), [max32]);
    equal(fields(central[2], 30, 2), [12]);
    equal(fields(central[2], 47, 2, 2, 8), [1, 8, offset]);

    const centralSize = central.reduce((total, header) => total + header.length, 0);
    const centralOffset = offset + 30 + 1 + 1 + 16;
    equal(fields(end, 0, 4), [0x06064b50]);
    equal(fields(end, 24, 8, 8, 8, 8), [3, 3, centralSize, centralOffset]);
    equal(fields(end, 56, 4, 4, 8), [0x07064b50, 0, centralOffset + centralSize]);
    equal(fields(end, 76 + 16, 4), [max32]);
    equal(length, centralOffset + centralSize + 56 + 20 + 22);
  },
};
