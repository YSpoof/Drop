// A timer for one action at a time.

/**
 * Creates a timer that can run early, because timers stand still in a suspended
 * page.
 *
 * @param {import("./batch.js").Timers} timers
 * @param {() => number} now the wall clock in milliseconds
 */
export function createTimer({setTimeout, clearTimeout}, now) {
  let timer;
  let due = 0;
  let action = null;

  function stop() {
    clearTimeout(timer);
    action = null;
  }

  function fire() {
    const act = action;
    stop();
    act?.();
  }

  return {
    stop,
    fire,
    isRunning: () => action !== null,
    isOverdue: () => action !== null && now() >= due,
    start(milliseconds, act) {
      stop();
      action = act;
      due = now() + milliseconds;
      timer = setTimeout(fire, milliseconds);
    },
  };
}
