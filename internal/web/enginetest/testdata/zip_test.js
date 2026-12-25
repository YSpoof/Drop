// The tests of zip.js. zip_test.go calls save and reads the downloaded zips
// with Go's archive/zip.
import {equal} from "../harness/assert.js";
import {crc32Update} from "../js/crc32.js";
import {zipParts} from "../js/zip.js";

const max32 = 0xffffffff;
const encoder = new TextEncoder();

// The local time of the browser, and the same as the zip states it.
const at = (...fields) => new Date(...fields).getTime();
const usual = {time: at(2019, 0, 2, 3, 4, 6), stamp: "2019-01-02 03:04:06"};

// One entry: its content, and the length of the 64-bit values that its central
// header is expected to have.
function file(name, content, {zip64 = 0, time = usual.time, stamp = usual.stamp} = {}) {
  const data = typeof content === "string" ? encoder.encode(content) : content;
  return {name, data, time, stamp, zip64};
}

const bytes = (length) => Uint8Array.from({length}, (_, i) => i);

const cases = {
  plain: () => ({
    files: [
      file("empty.txt", ""),
      file("ação/Über naïve – 日本 😀.txt", "acentos", {
        time: at(2026, 11, 25, 15, 30, 0),
        stamp: "2026-12-25 15:30:00",
      }),
      file("photos/trip/b.jpg", bytes(256), {
        time: at(2000, 1, 29, 23, 59, 59),
        stamp: "2000-02-29 23:59:58",
      }),
      file("old.txt", "old", {time: at(1969, 6, 20), stamp: "1980-01-01 00:00:00"}),
      file("future.txt", "future", {time: at(2200, 0, 1), stamp: "2107-12-31 23:59:58"}),
    ],
  }),
  // Times that Date cannot hold, as the wire allows them.
  extremeTimes: () => ({
    files: [-Number.MAX_SAFE_INTEGER, -8.64e15 - 1, -8.64e15, 8.64e15, 8.64e15 + 1, Number.MAX_SAFE_INTEGER].map(
      (time, i) =>
        file(`${i}`, "x", {time, stamp: time < 0 ? "1980-01-01 00:00:00" : "2107-12-31 23:59:58"}),
    ),
  }),
  sizeAtLimit: () => ({
    limits: {limit32: 100},
    end64: true,
    files: [file("a", bytes(100), {zip64: 16})],
  }),
  // The first entry takes 30 bytes, its name and its content.
  positionAtLimit: () => ({
    limits: {limit32: 100},
    end64: true,
    files: [file("a", bytes(69)), file("b", "b", {zip64: 8})],
  }),
  belowLimit: () => ({
    limits: {limit32: 100},
    end64: true,
    files: [file("a", bytes(68)), file("b", "b")],
  }),
  size: () => ({
    limits: {limit32: 100},
    end64: true,
    files: [file("big.bin", bytes(200), {zip64: 16})],
  }),
  // Each entry takes 71 bytes, so the third one begins behind the limit.
  position: () => ({
    limits: {limit32: 100},
    end64: true,
    files: ["a", "b", "c", "d"].map((name, i) => file(name, bytes(40), {zip64: i < 2 ? 0 : 8})),
  }),
  sizeAndPosition: () => ({
    limits: {limit32: 100},
    end64: true,
    files: [file("a", bytes(200), {zip64: 16}), file("b", bytes(200), {zip64: 24})],
  }),
  count: () => ({
    limits: {limit16: 3},
    end64: true,
    files: ["a", "b", "c"].map((name) => file(name, name)),
  }),
  belowCount: () => ({
    limits: {limit16: 3},
    files: ["a", "b"].map((name) => file(name, name)),
  }),
  entries5000: () => ({
    files: Array.from({length: 5000}, (_, i) => file(`many/file ${i}.txt`, `content ${i}`)),
  }),
  entries65535: () => ({
    end64: true,
    files: Array.from({length: 65535}, (_, i) => file(`f/${i}`, "")),
  }),
};

/**
 * Makes the zip of a case, saves it as a download and returns what Go has to
 * find in it.
 *
 * @param {string} name a key of cases
 */
export function save(name) {
  const {limits, end64 = false, files} = cases[name]();
  const parts = zipParts(files.map(({name, data, time}) => ({
    name,
    time,
    size: data.length,
    crc: crc32Update(0, data),
    blob: new Blob([data]),
  })), limits);
  const link = document.createElement("a");
  link.href = URL.createObjectURL(new Blob(parts, {type: "application/octet-stream"}));
  link.download = `${name}.zip`;
  link.click();
  return {
    end64,
    files: files.map(({name, data, stamp, zip64}) => ({name, data: btoa(String.fromCharCode(...data)), stamp, zip64})),
  };
}

// The headers of the given sizes, with stand-ins for the content, which zipParts
// does not read.
function headers(sizes) {
  const blob = new Blob();
  const parts = zipParts(sizes.map((size) => ({name: "x", size, crc: 0, time: usual.time, blob})));
  const made = new Uint8Array(parts.filter((part) => part !== blob).flatMap((part) => [...part]));
  const view = new DataView(made.buffer);
  const found = (signature) =>
    Array.from({length: made.length - 3}, (_, i) => i).filter((i) => view.getUint32(i, true) === signature);
  return {view, central: found(0x02014b50), end64: found(0x06064b50), end: made.length - 22};
}

export const tests = {
  keepsTheBlobsThemselves() {
    const blob = new Blob(["content"]);
    const parts = zipParts([{name: "a", size: 7, crc: 0, time: 0, blob}]);
    equal(parts.filter((part) => part === blob).length, 1);
  },
  sizeJustBelowTheRealLimit() {
    const {view, central} = headers([max32 - 1]);
    equal(view.getUint32(central[0] + 24, true), max32 - 1);
    equal(view.getUint16(central[0] + 30, true), 0);
  },
  // A file of 5 GiB and one after it.
  realLimits() {
    const size = 5 * 2 ** 30;
    const {view, central, end64, end} = headers([size, 1]);
    const value = (from) => Number(view.getBigUint64(from, true));
    const big = (header) => header + 46 + 1 + 4;

    equal(view.getUint32(central[0] + 20, true), max32);
    equal(view.getUint32(central[0] + 24, true), max32);
    equal([value(big(central[0])), value(big(central[0]) + 8)], [size, size]);

    equal(view.getUint32(central[1] + 24, true), 1);
    equal(view.getUint32(central[1] + 42, true), max32);
    equal(value(big(central[1])), 30 + 1 + 20 + size);

    equal(end64.length, 1);
    equal(value(end64[0] + 32), 2);
    equal(value(end64[0] + 48), 30 + 1 + 20 + size + 30 + 1 + 1);
    equal(view.getUint32(end + 16, true), max32);
  },
};
