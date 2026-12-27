// What the feed knows about files beyond the events of the engine: which
// received ones are saved together, the state of their copies, when all
// transfers have ended, and how many own files are not delivered.

import {createBatches} from "./batch.js";
import {release, save as saveCopies, saveByTap} from "./save.js";

const quietMillis = 1000;
// Chrome drops the downloads of a tab after the tenth within a second, and
// reports nothing. Half of that leaves room for those that the user starts.
const saveMillis = 200;

/**
 * Follows the files of one engine.
 *
 * @param {object} config
 * @param {import("./store.js").Store} config.store
 * @param {import("./batch.js").Timers} config.timers
 * @param {() => boolean} config.inSession whether a session runs
 * @param {(event: {type: string, [field: string]: any}) => void} config.emit gets
 *   transfersEnded, and commandFailed for a refused share sheet
 * @param {(ids: string[], state: "ready" | "saved" | "gone", name?: string) => void} config.onCopies
 * @param {(isRunning: boolean) => void} config.onRunning whether a transfer runs
 *   or waits. It can be repeated
 * @param {(count: number) => void} config.onUndelivered the number of own files
 *   that are not delivered. It can be repeated
 */
export function createFeedFiles({store, timers, inSession, emit, onCopies, onRunning, onUndelivered}) {
  const running = new Set(); // whose transfer runs, waits or is interrupted
  const ended = new Map(); // how transfers ended since the last transfersEnded
  const waiting = new Set(); // received ones that go on when the peer offers them again
  const undelivered = new Set(); // own ones
  let pulled = null; // the ids of the running pull command
  let hasLink = false;
  let lastDevice;
  let quiet;
  let queue = []; // the ended batches that wait to be saved, each a Set of ids
  let pause; // runs after each save, and no batch is saved before its end

  const batches = createBatches({
    timers,
    onEnd: (ids) => {
      if (saveByTap()) return;
      queue.push(new Set(ids));
      if (pause === undefined) saveNext();
    },
  });

  function saveNext() {
    pause = undefined;
    const ids = queue.shift();
    if (ids) void save([...ids]);
  }

  // The batches that wait are saved as one, so the browser gets one download and
  // none of them needs a pause.
  function saveQueued() {
    const ids = queue.flatMap((batch) => [...batch]);
    queue = [];
    if (ids.length > 0) void save(ids);
  }

  function startPause() {
    timers.clearTimeout(pause);
    pause = timers.setTimeout(saveNext, saveMillis);
  }

  // The file is not to be saved with its batch, which may have ended already.
  function leaveBatch(id) {
    batches.leave(id);
    for (const ids of queue) ids.delete(id);
    queue = queue.filter(({size}) => size > 0);
  }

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
    batches.sessionEnd();
    if (running.size === 0) return;
    for (const id of running) ended.set(id, "failed");
    running.clear();
    becomeQuiet();
  }

  function forget(id) {
    waiting.delete(id);
    finish(id);
    leaveBatch(id);
  }

  function changeOwn(id, state) {
    switch (state) {
      case "queued":
        start(id);
        break;
      case "delivered":
        // The peer can pull a file again that it has. That is no new delivery.
        finish(id, undelivered.has(id) ? state : undefined);
        break;
      case "failed":
        finish(id, state);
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

  function changeReceived(id, state, reason) {
    switch (state) {
      case "pulled":
        start(id);
        if (pulled) pulled.push(id);
        else if (waiting.has(id)) batches.resume(id);
        else if (inSession()) batches.collect(id);
        if (hasLink) waiting.delete(id);
        else waiting.add(id);
        break;
      case "interrupted":
        waiting.add(id);
        break;
      case "done":
        waiting.delete(id);
        finish(id, "received");
        // A copy that was saved before a reload has no known name.
        onCopies([id], store.file(id)?.saved > 0 ? "saved" : "ready");
        batches.finish(id);
        break;
      case "failed":
        finish(id, "failed");
        forget(id);
        if (reason === "sessionEnded") waiting.add(id);
        break;
      case "available":
      case "dismissed":
        forget(id);
        break;
    }
  }

  function replace(id, next) {
    release([id]); // Later, only the new item is named.
    if (waiting.delete(id)) waiting.add(next);
    if (running.delete(id)) running.add(next);
    batches.replace(id, next);
  }

  // Everything up to the download or the share sheet runs within this call. The
  // batches must not save the files again, and can end before the answer.
  async function save(ids) {
    const saving = saveCopies(store, ids);
    if (!saveByTap()) {
      startPause(); // First, because leaving can end a batch.
      ids.filter((id) => store.file(id)).forEach(leaveBatch);
    }
    const {saved, name, gone, refused} = await saving;
    if (gone.length > 0) onCopies(gone, "gone");
    if (saved.length > 0) onCopies(saved, "saved", name);
    if (refused) emit({type: "commandFailed", command: "save", reason: "share"});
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
          forget(id);
          break;
      }
    },

    /**
     * Runs a pull command. In a session its files are saved together.
     *
     * @param {() => void} pull lets the engine pull
     */
    pull(pull) {
      pulled = [];
      pull();
      if (inSession()) batches.pull(pulled);
      pulled = null;
    },

    /** @param {string[]} ids of listed items */
    save,

    offersEnd: batches.offersEnd,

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
      batches.linkLost();
    },

    /** The session has ended, after the items changed with it. */
    sessionEnded() {
      giveUp();
      // The interface can clear the lists right after, so nothing can wait.
      saveQueued();
    },

    /** The lists are cleared, and the engine is not used any more. */
    close() {
      timers.clearTimeout(quiet);
      timers.clearTimeout(pause);
      onRunning(false);
    },
  };
}
