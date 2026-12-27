// What the feed knows about files beyond the events of the engine: when all
// transfers have ended, and how many own files are not delivered.

const quietMillis = 1000;

/**
 * Follows the files of one engine.
 *
 * @param {object} config
 * @param {import("./batch.js").Timers} config.timers
 * @param {(event: {type: string, [field: string]: any}) => void} config.emit gets
 *   transfersEnded
 * @param {(isRunning: boolean) => void} config.onRunning whether a transfer runs
 *   or waits. It can be repeated
 * @param {(count: number) => void} config.onUndelivered the number of own files
 *   that are not delivered. It can be repeated
 */
export function createFeedFiles({timers, emit, onRunning, onUndelivered}) {
  const running = new Set(); // whose transfer runs or waits
  const ended = new Map(); // how transfers ended since the last transfersEnded
  const undelivered = new Set(); // own ones
  let stopped = new Set(); // the ids of the running stop command
  let complete = 0; // the files of a complete download that are not reported yet
  let hasLink = false;
  let lastDevice;
  let quiet;

  function start(id) {
    ended.delete(id);
    running.add(id);
    timers.clearTimeout(quiet);
    onRunning(true);
  }

  // The transfer of a file has ended. Without an outcome it does not count.
  function finish(id, outcome) {
    if (!running.delete(id)) return;
    if (outcome) ended.set(id, outcome);
    if (running.size === 0) becomeQuiet();
  }

  function becomeQuiet() {
    onRunning(false);
    timers.clearTimeout(quiet);
    quiet = timers.setTimeout(() => {
      const counts = {received: 0, delivered: 0, failed: 0};
      for (const outcome of ended.values()) counts[outcome]++;
      ended.clear();
      emit({type: "transfersEnded", ...counts});
    }, quietMillis);
  }

  // What is still open does not go on, or only with a later session.
  function giveUp() {
    if (running.size === 0) return;
    for (const id of running) ended.set(id, "failed");
    running.clear();
    becomeQuiet();
  }

  function changeOwn(id, state) {
    switch (state) {
      case "queued":
        start(id);
        break;
      case "delivered":
      case "failed":
        // A file that the peer has does not count again, however a later pull of
        // it ends.
        finish(id, undelivered.has(id) ? state : undefined);
        break;
      case "declined":
        finish(id);
        break;
      case "offered":
        // The peer stopped it. Without the link it is only interrupted.
        if (hasLink) finish(id);
        break;
    }
    if (state === "delivered") undelivered.delete(id);
    else if (state === "offered" || state === "failed") undelivered.add(id);
    onUndelivered(undelivered.size);
  }

  // The reason of an early end, also of a second download that its user stopped.
  const outcomeOf = (id, reason) => (reason && !stopped.has(id) ? "failed" : undefined);

  function changeReceived(id, state, reason) {
    switch (state) {
      case "pulled":
      case "receiving":
        start(id);
        break;
      case "done":
        // A second download that was too large to begin leaves the file as it was.
        if (complete > 0) {
          complete--;
          finish(id, "received");
        } else {
          finish(id, outcomeOf(id, reason));
        }
        break;
      case "available":
        finish(id, outcomeOf(id, reason));
        break;
      case "failed":
        finish(id, "failed");
        break;
      case "dismissed":
        finish(id);
        break;
    }
  }

  function replace(id, next) {
    if (running.delete(id)) running.add(next);
    if (!ended.has(id)) return;
    ended.set(next, ended.get(id));
    ended.delete(id);
  }

  return {
    /**
     * Takes an event of the engine about a file, after the interface got it.
     *
     * @param {{type: string, [field: string]: any}} event
     */
    apply({type, id, state, reason, replaces}) {
      switch (type) {
        case "ownItem":
          changeOwn(id, "offered");
          break;
        case "ownState":
          changeOwn(id, state);
          break;
        case "ownItemRemoved":
          finish(id);
          undelivered.delete(id);
          onUndelivered(undelivered.size);
          break;
        case "offerReceived":
          if (replaces) replace(replaces, id);
          break;
        case "receivedState":
          changeReceived(id, state, reason);
          break;
        case "offerRemoved":
          finish(id, "failed");
          break;
      }
    },

    /**
     * Runs a stop command. What it ends does not count.
     *
     * @param {string[]} ids
     * @param {(ids: string[]) => void} stop lets the engine stop them
     */
    stop(ids, stop) {
      stopped = new Set(ids);
      stop(ids);
      stopped.clear();
    },

    /**
     * A download is complete, right before its files are reported as done.
     *
     * @param {number} count of its files
     */
    completed(count) {
      complete = count;
    },

    /**
     * A link has opened, before anything else of it.
     *
     * @param {string} deviceId of the peer
     */
    linkOpened(deviceId) {
      if (deviceId !== lastDevice) giveUp();
      lastDevice = deviceId;
      hasLink = true;
    },

    /** The link ends, before the items change with it. */
    linkClosed() {
      hasLink = false;
    },

    /** The session has ended, after the items changed with it. */
    sessionEnded: giveUp,

    /** The lists are cleared, and the engine is not used any more. */
    close() {
      timers.clearTimeout(quiet);
      onRunning(false);
    },
  };
}
