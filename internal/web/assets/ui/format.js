// Sizes, times, filled texts and the addresses in a text. The numbers are
// written as format.go of the text catalog writes them, and both are tested
// against internal/text/testdata/format.json. The words come with the page.

/**
 * @typedef {object} Plural
 * @property {string} one with {n} for the number
 * @property {string} many
 */

/** @typedef {{kind: "text" | "link", text: string}} TextPart */

const units = ["KB", "MB", "GB", "TB", "PB", "EB"];

// Go rounds a tie to the even digit and toFixed rounds it up. With one decimal
// a binary number is a tie only when it ends in .25 or .75.
function oneDecimal(value) {
  let rounded = value;
  if (Number.isInteger(value * 4) && !Number.isInteger(value * 2)) {
    const tenths = Math.floor(value * 10);
    rounded = (tenths + (tenths % 2)) / 10;
  }
  return rounded.toFixed(1).replace(".", ",");
}

/**
 * A number of bytes in binary steps with one decimal, such as "1,3 GB".
 *
 * @param {number} bytes a whole number; below 0 counts as 0
 * @returns {string}
 */
export function size(bytes) {
  if (bytes < 1024) return `${Math.max(bytes, 0)} B`;
  let value = bytes / 1024;
  let unit = 0;
  // 1023.95 and more would be written as 1024,0 of this unit.
  while (value >= 1023.95 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return `${oneDecimal(value)} ${units[unit]}`;
}

/**
 * @param {number} bytesPerSecond
 * @returns {string}
 */
export function speed(bytesPerSecond) {
  return `${size(Math.trunc(bytesPerSecond))}/s`;
}

/**
 * The time a transfer still needs, rounded up to whole seconds, and from one
 * minute on to whole minutes.
 *
 * @param {number} seconds
 * @returns {string}
 */
export function remaining(seconds) {
  const whole = Math.ceil(Math.max(seconds, 0));
  if (whole < 60) return `${whole} s`;
  const minutes = Math.ceil(whole / 60);
  if (minutes < 60) return `${minutes} min`;
  return `${Math.floor(minutes / 60)} h ${String(minutes % 60).padStart(2, "0")} min`;
}

/**
 * Puts the values into the named places of a text. A value is taken as it is,
 * also when it looks like a place; a place without a value stays.
 *
 * @param {string} pattern such as "{done} de {total}"
 * @param {Record<string, string | number>} values
 * @returns {string}
 */
export function fill(pattern, values) {
  return pattern.replace(/\{(\w+)\}/g, (place, name) => (Object.hasOwn(values, name) ? String(values[name]) : place));
}

/**
 * A number with the word that agrees with it, such as "2 arquivos".
 *
 * @param {number} n
 * @param {Plural} words
 * @returns {string}
 */
export function plural(n, words) {
  return fill(n === 1 ? words.one : words.many, {n});
}

/**
 * The words for a code of the feed.
 *
 * @param {Record<string, string>} words with the key unknown
 * @param {string} code
 * @returns {string}
 */
export function wordsFor(words, code) {
  return Object.hasOwn(words, code) ? words[code] : words.unknown;
}

// An address starts with one of the two schemes, not inside a word, and ends
// before white space, a control character, one that changes the writing
// direction or a quote. The schemes are spelled out, because with the flags i and
// u the s of https would also match U+017F, which a browser does not take for one.
const address = /(?<![\p{L}\p{N}])[Hh][Tt][Tt][Pp][Ss]?:\/\/[^\s\p{Cc}\p{Bidi_Control}<>"«»“”]+/gu;
const withHost = /^[Hh][Tt][Tt][Pp][Ss]?:\/\/[\p{L}\p{N}[]/u;
const punctuation = new Set(".,;:!?'‘’…");
const closers = {"(": ")", "[": "]", "{": "}"};

// Drops what belongs to the sentence around an address: punctuation at its end,
// and closing brackets that were not opened in it. One pass, also for a text
// that is made of them.
function withoutEnd(candidate) {
  const unopened = {")": 0, "]": 0, "}": 0};
  for (const char of candidate) {
    if (Object.hasOwn(closers, char)) unopened[closers[char]]--;
    else if (Object.hasOwn(unopened, char)) unopened[char]++;
  }
  let end = candidate.length;
  for (;;) {
    const last = candidate[end - 1];
    if (unopened[last] > 0) unopened[last]--;
    else if (!punctuation.has(last)) return candidate.slice(0, end);
    end--;
  }
}

/**
 * Splits a received text into plain parts and the addresses that may become
 * links, which are those with http or https. The parts together are the text.
 *
 * @param {string} text
 * @returns {TextPart[]}
 */
export function splitLinks(text) {
  /** @type {TextPart[]} */
  const parts = [];
  let plainFrom = 0;
  const addPlain = (to) => {
    if (to > plainFrom) parts.push({kind: "text", text: text.slice(plainFrom, to)});
  };
  for (const {0: candidate, index} of text.matchAll(address)) {
    const link = withoutEnd(candidate);
    if (!withHost.test(link)) continue;
    addPlain(index);
    parts.push({kind: "link", text: link});
    plainFrom = index + link.length;
  }
  addPlain(text.length);
  return parts;
}
