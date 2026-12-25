import {equal} from "../harness/assert.js";
import {crc32Update} from "../js/crc32.js";

// A repeatable stream of numbers below n.
function generator(seed) {
  let state = seed;
  return (n) => {
    state = (Math.imul(state, 1664525) + 1013904223) >>> 0;
    return (state >>> 8) % n;
  };
}

// The definition, one bit at a time.
function bitwise(bytes) {
  let c = 0xffffffff;
  for (const byte of bytes) {
    c ^= byte;
    for (let bit = 0; bit < 8; bit++) {
      c = (c >>> 1) ^ (0xedb88320 & -(c & 1));
    }
  }
  return ~c >>> 0;
}

export const tests = {
  knownValue() {
    equal(crc32Update(0, new TextEncoder().encode("123456789")), 0xcbf43926);
    equal(crc32Update(0, new Uint8Array(0)), 0);
  },
  everySplit() {
    const random = generator(1);
    const bytes = Uint8Array.from({length: 67}, () => random(256));
    const whole = bitwise(bytes);
    equal(crc32Update(0, bytes), whole);
    for (let at = 0; at <= bytes.length; at++) {
      equal(crc32Update(crc32Update(0, bytes.subarray(0, at)), bytes.subarray(at)), whole);
    }
  },
  randomSplits() {
    const random = generator(2);
    const bytes = Uint8Array.from({length: 1 << 20}, () => random(256));
    const whole = bitwise(bytes);
    equal(crc32Update(0, bytes), whole);
    for (let round = 0; round < 20; round++) {
      let crc = 0;
      let at = 0;
      while (at < bytes.length) {
        const end = at + random(round % 2 ? 100_000 : 5_000);
        crc = crc32Update(crc, bytes.subarray(at, end));
        at = end;
      }
      equal(crc, whole);
    }
  },
};
