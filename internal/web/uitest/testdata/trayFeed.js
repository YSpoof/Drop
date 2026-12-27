// Events of the feed and a tray model that hears them, for the tests of the trays.

import {createTrayModel, statusOf} from "../ui/trayModel.js";
import {equal} from "../harness/assert.js";
import {createClock} from "./clock.js";

export const own = (id, name, size = 100, addedId = `added-${id}`) => ({type: "ownItem", id, addedId, kind: "file", name, size});
export const ownState = (id, state, reason) => ({type: "ownState", id, addedId: `added-${id}`, state, ...(reason && {reason})});
export const offer = (id, name, size = 100, fields) => ({type: "offerReceived", id, kind: "file", name, size, held: 0, ...fields});
export const received = (id, state, fields) => ({type: "receivedState", id, state, ...fields});
/** What follows at once when a browser cannot take what was pulled. */
export const refusedPull = (reason) => ({type: "commandFailed", command: "pull", reason});
export const withdrawn = (id) => ({type: "offerRemoved", id});
export const progress = (id, bytes, size = 100, isOwn = false) => ({type: "progress", id, own: isOwn, bytes, size});
export const text = (id) => [{type: "offerReceived", id, kind: "text", text: "olá"}, received(id, "done")];
export const reset = {type: "reset"};
export const resetEnd = {type: "resetEnd"};
export const session = {type: "sessionStarted", role: "guest", code: "4821"};
export const sessionEnded = {type: "sessionEnded", outcome: "lost"};
/** What a browser sends first of all, and no other engine. */
export const browserInfo = {type: "browserInfo", missing: []};
export const range = (count) => Array.from({length: count}, (_, index) => index);

/** A model in a session, after the given events, with what it sent and reported. */
export function start(...first) {
  const clock = createClock();
  const sent = [];
  const finished = [];
  let notices = 0;
  const model = createTrayModel({
    timers: clock.timers,
    send: (command) => sent.push(command),
    onChange: () => notices++,
    onFinished: (side, bytes, files) => finished.push(files === 1 ? [side, bytes] : [side, bytes, files]),
  });
  const test = {
    clock,
    finished,
    /** The files for the statistics, after the events so far: side, size, and their number above 1. */
    async counted() {
      await null;
      return finished;
    },
    model,
    get notices() {
      return notices;
    },
    apply(...list) {
      for (const event of list) model.apply(event);
      return test;
    },
    keys: (side = "received", key = "") => model.level(side, key).rows.map((row) => row.key),
    actions: (key, side = "received") => model.actionsOf(model.row(side, key)),
    status: (key, side = "received") => statusOf(model.row(side, key)),
    // Compares the named numbers only.
    totals(want, key = "", side = "received") {
      const {totals} = model.row(side, key);
      equal(Object.fromEntries(Object.keys(want).map((name) => [name, totals[name] ?? 0])), want);
      return test;
    },
    sent(...want) {
      equal(sent.splice(0), want);
      return test;
    },
  };
  return test.apply(reset, resetEnd, session, ...first);
}

/** Counts everything again from the rows and compares. */
export function checkConsistency(model) {
  for (const side of ["own", "received"]) {
    const places = new Set();
    const visit = (folder) => {
      const sums = {};
      let moved = 0;
      for (const row of folder.children) {
        if (row.parent !== folder || places.has(row.key)) throw new Error(`${row.key} is in two places`);
        places.add(row.key);
        if (row.children) visit(row);
        if (row.children && row.children.size === 0) throw new Error(`${row.key} is empty`);
        for (const name in row.totals) sums[name] = (sums[name] ?? 0) + row.totals[name];
        moved += row.moved;
      }
      for (const name in folder.totals) {
        if (folder.totals[name] !== (sums[name] ?? 0)) {
          throw new Error(`${side} ${folder.key}: ${name} is ${folder.totals[name]}, want ${sums[name]}`);
        }
      }
      if (folder.moved < moved) throw new Error(`${folder.key}: moved is ${folder.moved}, below ${moved}`);
      const {files, texts} = folder.totals;
      const byStatus = ["running", "waiting", "failed", "offered", "declined", "finished"]
        .reduce((sum, status) => sum + folder.totals[status], 0);
      if (byStatus !== files) throw new Error(`${folder.key}: ${byStatus} statuses of ${files} files`);
      const seen = model.level(side, folder.key);
      if (files + texts > 0 && seen.folder !== folder) throw new Error(`${folder.key} is not shown`);
    };
    visit(model.row(side, ""));
  }
}
