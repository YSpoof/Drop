// The two trays of the page: tabs, summaries, rows and their buttons.

import {fill, plural, size} from "./format.js";
import {createRowTexts, progressOf} from "./rowTexts.js";
import {createTrayList, partsOf, setText} from "./trayList.js";
import {createTrayModel} from "./trayModel.js";
import {createTrayRates} from "./trayRates.js";

/** @typedef {import("./sessionState.js").FeedEvent} FeedEvent */
/** @typedef {import("./trayModel.js").Side} Side */

// Why the feed refuses a pull in a window that receives only small files.
const limitReasons = ["fileLimit", "zipLimit"];
const announceMillis = 1000;
const tickMillis = 1000;

/** @type {Side[]} */
const sides = ["own", "received"];
const quiet = {preventScroll: true};

/**
 * Shows the items of the feed in the kept element and sends what the user does
 * with them. Every change is drawn in the next frame.
 *
 * @param {object} config
 * @param {HTMLElement} config.trays the kept element
 * @param {object} config.texts `TrayTexts` of the catalog
 * @param {(command: import("./sessionState.js").FeedCommand) => void} config.send to the feed
 * @param {Pick<ReturnType<typeof import("./toasts.js").createToasts>, "add" | "dismiss">} config.toasts
 * @param {(kind: "files" | "folder" | "text" | "paste") => void} config.add runs within the click
 * @param {(side: Side, bytes: number) => void} config.onFinished a file for the statistics
 * @param {() => void} [config.onChange] the numbers of `model` may have changed. It is called while
 *   the model still works, so read them later
 * @param {() => number} [config.now] milliseconds of a clock that does not go back
 * @param {import("../js/batch.js").Timers} [config.timers]
 */
export function createTrayView({
  trays, texts, send, toasts, add, onFinished, onChange = () => {}, now = () => performance.now(),
  timers = {setTimeout: (run, millis) => setTimeout(run, millis), clearTimeout: (timer) => clearTimeout(timer)},
}) {
  const model = createTrayModel({
    timers, send, onFinished,
    onChange() {
      schedule();
      onChange();
    },
  });
  const rates = createTrayRates(now);
  const rowTexts = createRowTexts(texts);
  const announcement = trays.querySelector("[data-part=announcement]");
  const views = Object.fromEntries(sides.map((side) => {
    const tray = trays.querySelector(`[data-tray=${side}]`);
    const tab = trays.querySelector(`[role=tab][data-show=${side}]`);
    const describe = (row) => rowTexts.row(row, rates.read(row), paused);
    const list = createTrayList({tray, side, model, describe, texts});
    return [side, {tray, tab, list, parts: {...partsOf(tray), ...partsOf(tab)}}];
  }));

  let pending = newChanges();
  let frame;
  let tickTimer;
  let paused = false;
  // The most bytes of one download, or 0 without a limit.
  let fileLimit = 0;
  let replaying = false;
  /** @type {Side} */
  let openSide = "own";
  // Whether the user chose a tab, or the first offer did.
  let chosen = false;
  // What was offered since the last announcement.
  let offered = {files: 0, texts: 0};
  let announceTimer;
  // The files offered so far, and those of them that were there when the link
  // opened: it removes them from the list, and the peer offers them again.
  const seen = new Set();
  let known = new Set();
  // The row under the pointer when it was pressed, and the button of the last click.
  let pressedKey;
  let lastButton;
  // The element in a tray that has the focus, or lost it because its tray was hidden.
  let focused;

  function newChanges() {
    const none = () => ({levels: new Set(), rows: new Set()});
    return {all: false, speeds: false, own: none(), received: none()};
  }

  function schedule() {
    frame ??= requestAnimationFrame(draw);
  }

  function drawAll() {
    pending.all = true;
    schedule();
  }

  // Takes the changes of the model. The rates need them at each event.
  function collect() {
    const changes = model.takeChanges();
    pending.all ||= changes.all;
    for (const side of sides) {
      for (const key of changes[side].levels) pending[side].levels.add(key);
      for (const key of changes[side].rows) {
        pending[side].rows.add(key);
        const row = model.row(side, key);
        if (row) rates.track(row);
      }
    }
  }

  function draw() {
    frame = undefined;
    collect();
    const changes = pending;
    pending = newChanges();
    const {all, speeds} = changes;
    for (const side of sides) views[side].list.measure(all, changes[side]);
    if (!chosen && isFilled(model.row("received", "").totals)) {
      chosen = true;
      show("received");
    }
    let again = false;
    for (const side of sides) {
      const {rows} = changes[side];
      if (all || speeds || rows.has("")) drawTray(side);
      const isChanged = ({key, totals}) => all || rows.has(key) || (speeds && totals.running > 0);
      again = views[side].list.draw(all, changes[side], isChanged) || again;
    }
    if (again) schedule();
    if (sides.some((side) => model.row(side, "").totals.running > 0)) {
      tickTimer ??= timers.setTimeout(tick, tickMillis);
    }
  }

  // A transfer that has stopped sends no events, and its speed goes down.
  function tick() {
    tickTimer = undefined;
    pending.speeds = true;
    schedule();
  }

  const isFilled = ({files, texts: textCount}) => files + textCount > 0;

  // A hidden element would lose the focus to the page, so its tray takes it.
  function setHidden(element, hidden) {
    if (hidden && element.contains(document.activeElement)) element.closest("[data-tray]").focus(quiet);
    element.hidden = hidden;
  }

  function drawTray(side) {
    const {tray, tab, parts} = views[side];
    const row = model.row(side, "");
    const {totals} = row;
    const actions = model.actionsOf(row);
    const {long, short, speed} = rowTexts.tray(totals, rates.read(row), paused);
    const active = totals.running + totals.waiting > 0;
    const progress = progressOf(totals);

    setText(parts.summary, long);
    setText(parts.speed, speed);
    setText(parts.tabState, short);
    tray.toggleAttribute("data-active", active);
    parts.tabProgress.hidden = !active;
    parts.tabProgress.value = progress;
    parts.progress.value = progress;
    setHidden(parts.empty, isFilled(totals));
    parts.scroller.hidden = !isFilled(totals);
    if (side === "own") return;

    const canDownload = actions.includes("download");
    setHidden(parts.downloadAll, !canDownload);
    setText(parts.offers, rowTexts.offers(totals));
    tray.toggleAttribute("data-offers", canDownload);
    parts.memoryLimit.hidden = !fileLimit;
    // The limit is a round number, as people say it.
    setText(parts.memoryLimit, fill(texts.memoryLimit, {size: size(fileLimit).replace(",0", "")}));
  }

  /** @param {Side} side */
  function show(side) {
    openSide = side;
    const active = document.activeElement;
    // On a wide window the closed tray stays visible, and the tabs, which are not, take no focus.
    if (sides.some((each) => each !== side && views[each].tray.contains(active))) views[side].tab.focus(quiet);
    for (const each of sides) {
      const {tray, tab} = views[each];
      tray.toggleAttribute("data-open", each === side);
      tab.ariaSelected = String(each === side);
      tab.tabIndex = each === side ? 0 : -1;
    }
  }

  function choose(side) {
    chosen = true;
    show(side);
  }

  async function copy(text) {
    try {
      await navigator.clipboard.writeText(text);
      toasts.add({kind: "success", text: texts.copied});
    } catch {
      toasts.add({kind: "error", text: texts.copyFailed});
    }
  }

  function act(side, row, action) {
    const {list} = views[side];
    switch (action) {
      case "open":
        list.open(row.key);
        return schedule();
      case "back":
        list.back();
        return schedule();
      case "expand":
        list.toggleText(row.key);
        return schedule();
      case "copy":
        return copy(row.text);
    }
    let message;
    const undo = model.act(side, row?.key ?? "", action, () => toasts.dismiss(message));
    if (undo) message = toasts.add({text: texts.removed, label: texts.undo, action: undo});
  }

  function announce({kind, name, size: bytes, text}) {
    const identity = `${name ?? text}/${bytes}`;
    seen.add(identity);
    if (replaying || known.has(identity)) return;
    offered[kind === "text" ? "texts" : "files"]++;
    // The same words again are announced only after they were gone.
    setText(announcement, "");
    timers.clearTimeout(announceTimer);
    announceTimer = timers.setTimeout(() => {
      const {files} = offered;
      setText(announcement, files > 0 ? plural(files, texts.offered) : texts.textArrived);
      offered = {files: 0, texts: 0};
    }, announceMillis);
  }

  function endReset() {
    replaying = false;
    // Empty lists belong to nobody yet, so the next first offer opens its tray.
    if (sides.every((side) => !isFilled(model.row(side, "").totals))) chosen = false;
  }

  // The side and the row of a button, as far as it has them.
  function placeOf(button) {
    const side = button?.closest("[data-tray]")?.dataset.tray;
    return {side, row: side && views[side].list.rowOf(button)};
  }

  // Under a pointer that stands still, a button can get another row between
  // press and release, and a double click can hit what the first click brought.
  function isStale(button, row, detail) {
    const isKeyboard = detail === 0;
    if (isKeyboard) return false;
    if (row && pressedKey !== undefined && row.key !== pressedKey) return true;
    return detail > 1 && button.dataset.action !== "expand" && Boolean(row || button !== lastButton);
  }

  trays.addEventListener("pointerdown", ({target}) => {
    pressedKey = placeOf(target.closest("button")).row?.key;
  });

  trays.addEventListener("click", ({target, detail}) => {
    const button = target.closest("button");
    if (button) {
      const {action, show: name, add: kind} = button.dataset;
      const {side, row} = placeOf(button);
      if (name) choose(name);
      if (kind) add(kind);
      if (action && !isStale(button, row, detail)) act(side, row, action);
    }
    lastButton = button;
    pressedKey = undefined;
  });

  trays.querySelector("[role=tablist]").addEventListener("keydown", (event) => {
    const keys = {ArrowLeft: "own", Home: "own", ArrowRight: "received", End: "received"};
    const side = keys[event.key];
    if (!side) return;
    event.preventDefault();
    choose(side);
    views[side].tab.focus();
  });

  const isShown = (element) => element.checkVisibility({visibilityProperty: true});

  trays.addEventListener("focusin", ({target}) => {
    focused = target;
  });

  trays.addEventListener("focusout", ({target}) => {
    if (isShown(target)) focused = undefined;
  });

  // A window that became narrow shows the tray in which the user works. The browser
  // can take the focus from the hidden one before the page knows of the new size.
  function followFocus(side) {
    if (side === openSide || !focused || !views[side].tray.contains(focused) || isShown(focused)) return;
    const element = focused;
    show(side);
    element.focus(quiet);
  }

  for (const side of sides) {
    const {tray, list, parts} = views[side];
    const redraw = () => {
      list.invalidate();
      schedule();
    };
    parts.scroller.addEventListener("scroll", redraw, {passive: true});
    let width = 0;
    const observer = new ResizeObserver(() => {
      followFocus(side);
      if (tray.clientWidth !== width) list.resize();
      width = tray.clientWidth;
      redraw();
    });
    observer.observe(tray);
    observer.observe(parts.scroller);
  }

  show(openSide);
  drawAll();

  return {
    /** The items, for the numbers that the rest of the page shows, and `flush` before leaving. */
    model,

    /** Opens a tray, for example after the user added something. The first offer still opens its own. */
    show,

    /** @param {FeedEvent} event */
    apply(event) {
      model.apply(event);
      collect();
      switch (event.type) {
        case "reset":
          replaying = true;
          fileLimit = 0;
          seen.clear();
          break;
        case "resetEnd":
          endReset();
          break;
        case "browserInfo":
          ({fileLimit = 0} = event);
          drawAll();
          break;
        case "linkState":
          paused = event.state !== "connected";
          if (!paused) known = new Set(seen);
          drawAll();
          break;
        case "offerReceived":
          announce(event);
          break;
        case "commandFailed":
          if (limitReasons.includes(event.reason)) toasts.add({kind: "error", text: texts.command[event.reason]});
          break;
      }
    },
  };
}
