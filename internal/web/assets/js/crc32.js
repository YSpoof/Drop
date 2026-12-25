// CRC-32 of zip, eight bytes in each step (slicing-by-8), so that it does not
// limit the write speed on slow devices.

const tables = Array.from({length: 8}, () => new Int32Array(256));
const [t0, t1, t2, t3, t4, t5, t6, t7] = tables;

for (let n = 0; n < 256; n++) {
  let c = n;
  for (let bit = 0; bit < 8; bit++) {
    c = (c >>> 1) ^ (0xedb88320 & -(c & 1));
  }
  t0[n] = c;
}
for (let slice = 1; slice < 8; slice++) {
  const previous = tables[slice - 1];
  for (let n = 0; n < 256; n++) {
    tables[slice][n] = (previous[n] >>> 8) ^ t0[previous[n] & 0xff];
  }
}

/**
 * Continues a CRC-32 over the next bytes, as in zlib: start with 0 and pass the
 * previous result to go on.
 *
 * @param {number} crc the CRC-32 of the bytes before
 * @param {Uint8Array} bytes
 * @returns {number} the CRC-32 of all bytes, unsigned
 */
export function crc32Update(crc, bytes) {
  let c = ~crc;
  let i = 0;
  const blocks = bytes.length - (bytes.length % 8);
  for (; i < blocks; i += 8) {
    c ^= bytes[i] | (bytes[i + 1] << 8) | (bytes[i + 2] << 16) | (bytes[i + 3] << 24);
    c =
      t7[c & 0xff] ^
      t6[(c >>> 8) & 0xff] ^
      t5[(c >>> 16) & 0xff] ^
      t4[c >>> 24] ^
      t3[bytes[i + 4]] ^
      t2[bytes[i + 5]] ^
      t1[bytes[i + 6]] ^
      t0[bytes[i + 7]];
  }
  for (; i < bytes.length; i++) {
    c = (c >>> 8) ^ t0[(c ^ bytes[i]) & 0xff];
  }
  return ~c >>> 0;
}
