// Speed and remaining time of a transfer, from its progress events.

const windowMillis = 3000;
const startMillis = 1000;

/**
 * @typedef {object} Estimate both are undefined during the first second
 * @property {number | undefined} speed bytes per second, over the last 3 seconds
 * @property {number | undefined} remaining seconds; undefined while the speed
 *   is 0
 */

/**
 * The rate of one item, or of the sum of several items such as a folder. Times
 * are in milliseconds, from any clock that does not go back.
 */
export function createRate() {
  // The bytes done of each item.
  const done = new Map();
  // The bytes that moved since the first progress, after each progress. Only
  // the last one before the window is kept of the older ones.
  const samples = [];
  let total = 0;
  let moved = 0;
  let first;

  // The moved bytes at that time, which is not before the first progress.
  const movedAt = (time) => samples.findLast((sample) => sample.time <= time).moved;

  return {
    /**
     * Takes the bytes done of an item. The first call for an item is its
     * starting point and no speed, so a resumed item does not begin with a
     * jump. Fewer bytes than before are a new starting point too.
     *
     * So the caller calls this for each item:
     * - before its bytes move, with those it holds then (0 for a new one). The
     *   offset of a sent item that continues is not known before its first
     *   progress, which then is the starting point.
     * - with each progress.
     * - with its size when it is done, because a file that is done quickly
     *   reports one progress or none.
     *
     * @param {number} time
     * @param {number} bytes done of the item, with those of earlier attempts
     * @param {string} [id] of the item, when several are summed up
     */
    add(time, bytes, id = "") {
      const before = done.get(id);
      total += bytes - (before ?? 0);
      moved += Math.max(0, bytes - (before ?? bytes));
      done.set(id, bytes);
      first ??= time;
      samples.push({time, moved});
      while (samples.length > 1 && samples[1].time <= time - windowMillis) samples.shift();
    },

    /**
     * @param {number} time now, not before the last added time
     * @param {number} size bytes of the item, or of all summed items
     * @returns {Estimate}
     */
    read(time, size) {
      if (first === undefined || time - first < startMillis) return {speed: undefined, remaining: undefined};
      const from = Math.max(first, time - windowMillis);
      const speed = (moved - movedAt(from)) / ((time - from) / 1000);
      const remaining = speed > 0 ? Math.max(0, size - total) / speed : undefined;
      return {speed, remaining};
    },
  };
}
