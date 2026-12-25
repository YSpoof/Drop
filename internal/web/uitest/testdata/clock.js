// A clock with timers that only the test moves.

export function createClock() {
  let time = 1_000_000;
  let lastId = 0;
  const waiting = new Map();
  return {
    now: () => time,
    timers: {
      setTimeout(run, milliseconds) {
        waiting.set(++lastId, {run, at: time + milliseconds});
        return lastId;
      },
      clearTimeout: (id) => waiting.delete(id),
    },
    /** The number of timers that have not fired. */
    get pending() {
      return waiting.size;
    },
    /** Lets the time pass and fires each timer at its moment. */
    pass(milliseconds) {
      const end = time + milliseconds;
      for (;;) {
        const [next] = [...waiting].filter(([, {at}]) => at <= end).sort(([, a], [, b]) => a.at - b.at);
        if (!next) break;
        waiting.delete(next[0]);
        time = Math.max(time, next[1].at);
        next[1].run();
      }
      time = end;
    },
    /** Moves the clock without the timers, as a suspended page or a changed clock does. */
    jump(milliseconds) {
      time += milliseconds;
      for (const timer of waiting.values()) timer.at += milliseconds;
    },
  };
}
