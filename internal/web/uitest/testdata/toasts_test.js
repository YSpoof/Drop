import {createToasts} from "../ui/toasts.js";
import {createClock} from "./clock.js";
import {equal} from "../harness/assert.js";

function setup() {
  const clock = createClock();
  const changes = [];
  const toasts = createToasts({timers: clock.timers, onChange: (shown) => changes.push(shown)});
  const shown = () => changes.at(-1) ?? [];
  return {clock, changes, toasts, shown, texts: () => shown().map((toast) => toast.text)};
}

// A message stays exactly this long.
function lasts({clock, texts}, milliseconds) {
  const before = texts();
  clock.pass(milliseconds - 1);
  equal(texts(), before);
  clock.pass(1);
  equal(texts(), before.slice(1));
}

const failed = {kind: "error", group: "failed", text: (count) => `failed ${count}`};

export const tests = {
  whatIsShown() {
    const {toasts, shown} = setup();
    const first = toasts.add({text: "copied"});
    const second = toasts.add({kind: "success", text: "removed", label: "undo", action: () => {}});
    equal(shown(), [
      {id: first, kind: "info", text: "copied", label: ""},
      {id: second, kind: "success", text: "removed", label: "undo"},
    ]);
  },

  shortTime() {
    for (const kind of ["info", "success"]) {
      const page = setup();
      page.toasts.add({kind, text: "copied"});
      lasts(page, 3000);
      equal(page.clock.pending, 0);
    }
  },

  longTime() {
    for (const message of [{kind: "error", text: "no"}, {text: "removed", label: "undo", action: () => {}}]) {
      const page = setup();
      page.toasts.add(message);
      lasts(page, 6000);
    }
  },

  atMostThree() {
    const page = setup();
    for (const text of ["a", "b", "c", "d", "e"]) page.toasts.add({text});
    equal(page.texts(), ["c", "d", "e"]);
    equal(page.changes.every((shown) => shown.length <= 3), true);
    equal(page.clock.pending, 3);
  },

  heldOnesDoNotGiveWay() {
    const page = setup();
    const a = page.toasts.add({text: "a"});
    const b = page.toasts.add({text: "b"});
    page.toasts.add({text: "c"});
    page.toasts.hold(a, "pointer");
    page.toasts.hold(b, "focus");
    page.toasts.add({text: "d"});
    equal(page.texts(), ["a", "b", "d"]);
    page.toasts.add({text: "e"});
    equal(page.texts(), ["a", "b", "e"]);
  },

  staysWhileHeld() {
    const page = setup();
    const id = page.toasts.add({text: "a"});
    page.clock.pass(2999);
    page.toasts.hold(id, "pointer");
    page.toasts.hold(id, "focus");
    page.clock.pass(60_000);
    page.toasts.release(id, "pointer");
    page.clock.pass(60_000);
    equal(page.texts(), ["a"]);
    page.toasts.release(id, "focus");
    lasts(page, 3000);
    equal(page.clock.pending, 0);
  },

  releaseWithoutHold() {
    const page = setup();
    const id = page.toasts.add({text: "a"});
    page.clock.pass(2000);
    page.toasts.release(id, "focus");
    lasts(page, 1000);
  },

  action() {
    const page = setup();
    let runs = 0;
    const id = page.toasts.add({
      text: "removed",
      label: "undo",
      // The message has left when the action runs, which can add one.
      action: () => {
        runs++;
        equal(page.texts(), []);
        page.toasts.add({text: "back"});
      },
    });
    page.toasts.act(id);
    page.toasts.act(id);
    equal(runs, 1);
    equal(page.texts(), ["back"]);
    equal(page.clock.pending, 1);
  },

  dismissBeforeItIsVisible() {
    const page = setup();
    const id = page.toasts.add({text: "a", group: "g"});
    page.toasts.dismiss(id);
    equal([page.clock.pending, page.changes.length], [0, 0]);
    page.toasts.add({text: "b", group: "g"});
    page.clock.pass(1000);
    equal(page.texts(), ["b"]);
  },

  dismiss() {
    const page = setup();
    const plain = page.toasts.add({text: "a"});
    page.toasts.act(plain);
    equal(page.texts(), ["a"]);
    page.toasts.hold(plain, "focus");
    page.toasts.dismiss(plain);
    equal(page.texts(), []);
    const changes = page.changes.length;
    page.toasts.dismiss(plain);
    page.toasts.hold(plain, "pointer");
    page.toasts.release(plain, "pointer");
    equal([page.changes.length, page.clock.pending], [changes, 0]);
  },

  // "Several failures": 20 files that fail within a second are one message.
  severalFailures() {
    const page = setup();
    const ids = new Set();
    for (let file = 0; file < 20; file++) {
      ids.add(page.toasts.add(failed));
      page.clock.pass(45);
    }
    page.clock.pass(100);
    equal(ids.size, 1);
    equal(page.changes, [[{id: [...ids][0], kind: "error", text: "failed 20", label: ""}]]);
    lasts(page, 6000);
  },

  groupThatIsVisible() {
    const page = setup();
    const id = page.toasts.add(failed);
    page.clock.pass(1000);
    equal(page.texts(), ["failed 1"]);
    page.clock.pass(5000);
    equal(page.toasts.add({...failed, count: 4}), id);
    equal(page.texts(), ["failed 5"]);
    lasts(page, 6000);
    // A group that has left starts again.
    page.toasts.add(failed);
    page.clock.pass(1000);
    equal(page.texts(), ["failed 1"]);
  },

  groupThatIsHeld() {
    const page = setup();
    const id = page.toasts.add(failed);
    page.clock.pass(1000);
    page.toasts.hold(id, "pointer");
    page.toasts.add(failed);
    page.clock.pass(60_000);
    equal(page.texts(), ["failed 2"]);
  },

  newestOfAGroupGivesTheAction() {
    const page = setup();
    const run = [];
    const offered = (name, count) => ({
      group: "offered", count, text: (n) => `${n} offered`, label: "get", action: () => run.push(name),
    });
    const id = page.toasts.add(offered("first", 100));
    page.toasts.add(offered("second", 140));
    page.clock.pass(1000);
    equal(page.texts(), ["240 offered"]);
    page.toasts.act(id);
    equal(run, ["second"]);
  },

  groupsAndOthers() {
    const page = setup();
    page.toasts.add(failed);
    page.toasts.add({group: "offered", text: (count) => `offered ${count}`});
    page.toasts.add({text: "copied"});
    page.toasts.add({text: "copied"});
    equal(page.texts(), ["copied", "copied"]);
    page.clock.pass(1000);
    equal(page.texts(), ["copied", "failed 1", "offered 1"]);
  },
};
