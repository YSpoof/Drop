// The items of both trays, as rows in folders.

/** @typedef {import("./sessionState.js").FeedEvent} FeedEvent */
/** @typedef {import("./sessionState.js").FeedCommand} FeedCommand */
/** @typedef {"own" | "received"} Side */
/** @typedef {"running" | "waiting" | "failed" | "offered" | "declined" | "finished"} Status */
/** @typedef {"download" | "downloadAgain" | "retry" | "cancel" | "copy" | "remove"} Action */
/** @typedef {"refused" | "interrupted" | "interruptedAgain"} Note how a download ended early;
 *   `interruptedAgain` is the second one of a finished file */

/**
 * Numbers of the files below a folder. The row of a file has the same, where an
 * absent field is 0. A text counts in `texts` only.
 *
 * @typedef {object} Totals
 * @property {number} files
 * @property {number} texts
 * @property {number} running files in this status, as the next five
 * @property {number} waiting
 * @property {number} failed
 * @property {number} offered
 * @property {number} declined
 * @property {number} finished
 * @property {number} retryable failed files that can be pulled again
 * @property {number} again finished files that can be downloaded again
 * @property {number} arrived files that are finished or running with all their bytes
 * @property {number} refused files with this note, as the next two
 * @property {number} interrupted
 * @property {number} interruptedAgain
 * @property {number} size bytes of all files
 * @property {number} offeredSize bytes of the offered files
 * @property {number} held bytes of the offered files that are stored already
 * @property {number} wantedSize bytes of the files that count in the progress: not offered, not declined
 * @property {number} bytes how many of `wantedSize` are transferred
 */

/**
 * @typedef {object} Item
 * @property {string} key stays when another offer takes the place of the item
 * @property {Side} side
 * @property {Folder} parent
 * @property {Totals} [totals] absent while the row is hidden
 * @property {number} moved bytes that were transferred while this page watched. It never shrinks
 *   and leaves out the bytes of earlier attempts, so a speed is computed from it
 * @property {number} [height] for the view, which measures the row; dropped when the state changes
 * @property {string} id
 * @property {string} [addedId]
 * @property {"file" | "text"} kind
 * @property {string} name without its folders, but with those below the 32nd level
 * @property {string} [text]
 * @property {number} size
 * @property {number} bytes
 * @property {string} state as in the feed
 * @property {string} [reason] of the feed, or `noLongerOffered`
 * @property {boolean} withdrawn failed and not offered any more
 * @property {Note} [note]
 * @property {boolean} again finished and still offered, so that it can be downloaded again
 * @property {unknown} [removal] set while the row is hidden, only for the model
 * @property {boolean} [transferred] pulled since its offer and not finished yet, only for the model
 * @property {boolean} [delivered] the peer has it, also while it pulls it again, only for the model
 * @property {boolean} [started] whether this attempt had a progress, only for the model
 */

/**
 * @typedef {object} Folder
 * @property {string} key the path with a slash at its end; empty for the tray itself
 * @property {Side} side
 * @property {Folder} [parent]
 * @property {string} name
 * @property {Totals} totals
 * @property {number} moved
 * @property {Set<Folder | Item>} children also hidden ones, in the order of the list
 */

/**
 * What to draw again. `levels` holds the keys of the folders whose list of rows
 * changed, `rows` the keys of the rows with other content; they may be hidden
 * or gone. The key "" stands for the tray: its rows, and its summary.
 *
 * @typedef {{levels: Set<string>, rows: Set<string>}} SideChanges
 * @typedef {{all: boolean, own: SideChanges, received: SideChanges}} Changes with `all`,
 *   everything is new and `moved` can be smaller
 */

const undoMillis = 6000;
// A hostile name of 1,024 bytes can hold 511 folders.
const maxDepth = 32;

/** @type {Record<string, Status>} */
const statuses = {
  offered: "offered", queued: "waiting", sending: "running", sent: "running", delivered: "finished",
  declined: "declined", failed: "failed",
  available: "offered", pulled: "waiting", interrupted: "waiting", receiving: "running", done: "finished",
};

/** @type {Status[]} */
const urgency = ["running", "waiting", "failed", "offered", "declined", "finished"];

const noTotals = {
  files: 0, texts: 0, running: 0, waiting: 0, failed: 0, offered: 0, declined: 0, finished: 0,
  retryable: 0, again: 0, arrived: 0, refused: 0, interrupted: 0, interruptedAgain: 0,
  size: 0, offeredSize: 0, held: 0, wantedSize: 0, bytes: 0,
};

/** @type {Note[]} */
const noteOrder = ["refused", "interrupted", "interruptedAgain"];

// The files that each of these actions pulls, by their number in `Totals`.
const pulls = {download: "offered", retry: "retryable", downloadAgain: "again"};

/**
 * The status of a visible row, for a folder the most urgent one of its files.
 *
 * @param {Folder | Item} row
 * @returns {Status | undefined} undefined for a text
 */
export function statusOf({totals}) {
  return urgency.find((status) => totals[status] > 0);
}

/**
 * What a visible row says about downloads that ended early, for a folder the
 * most important one of its files.
 *
 * @param {Folder | Item} row
 * @returns {Note | undefined}
 */
export function noteOf({totals}) {
  return noteOrder.find((note) => totals[note] > 0);
}

/** @returns {Note | undefined} the note for a state and a reason of the feed */
function noteFor(state, reason) {
  if (state !== "available" && state !== "done") return undefined;
  if (reason === "interrupted" && state === "done") return "interruptedAgain";
  return noteOrder.find((note) => note === reason);
}

/** @param {Item} item */
function totalsOf(item) {
  if (item.removal) return undefined;
  if (item.kind === "text") return {texts: 1};
  const {size, bytes, note} = item;
  const status = statuses[item.state];
  const totals = {files: 1, size, [status]: 1};
  if (note) totals[note] = 1;
  // Not `bytes`: what is stored of an offer is no progress of the tray.
  if (status === "offered") return {...totals, offeredSize: size, held: bytes};
  if (status === "declined") return totals;
  Object.assign(totals, {wantedSize: size, bytes});
  if (status === "failed" && item.side === "received" && !item.withdrawn) totals.retryable = 1;
  if (item.again) totals.again = 1;
  // The files of a zip finish together, long after their bytes have come.
  if (status === "finished" || (status === "running" && bytes >= size)) totals.arrived = 1;
  return totals;
}

function addTotals(totals, part, sign) {
  for (const key in part) totals[key] += sign * part[key];
}

const isVisible = (row) => row?.totals?.files > 0 || row?.totals?.texts > 0;
const isTransfer = (status) => status === "running" || status === "waiting";

/** @returns {Generator<Item>} the visible items of a row */
function* itemsOf(row) {
  if (!isVisible(row)) return;
  if (!row.children) yield row;
  else for (const child of row.children) yield* itemsOf(child);
}

function newFolder(side, parent, name) {
  const key = parent ? `${parent.key}${name}/` : "";
  return {key, side, parent, name, totals: {...noTotals}, moved: 0, children: new Set()};
}

function newTray(side) {
  const root = newFolder(side, undefined, "");
  return {root, items: new Map(), rows: new Map([["", root]])};
}

const newLists = () => ({own: newTray("own"), received: newTray("received"), inSession: false, inBrowser: false});
const newSideChanges = () => ({levels: new Set(), rows: new Set()});
const newChanges = () => ({all: false, own: newSideChanges(), received: newSideChanges()});

/**
 * Keeps the items of the feed. The view reads rows and never changes them,
 * except for `height`.
 *
 * @param {object} config
 * @param {import("../js/batch.js").Timers} config.timers
 * @param {(command: FeedCommand) => void} config.send
 * @param {() => void} config.onChange called at the first change after `takeChanges`, while the
 *   model still works: the view reads it later, in its next frame
 * @param {(side: Side, bytes: number, files: number) => void} config.onFinished files for the
 *   statistics, with their size in total. Received ones are told in a microtask after their events:
 *   a zip finishes all of its files at once
 */
export function createTrayModel({timers, send, onChange, onFinished}) {
  const {setTimeout, clearTimeout} = timers;
  let lists = newLists();
  // The lists between `reset` and `resetEnd`.
  let draft;
  let changes;
  // The removals that can be undone.
  const removals = new Set();
  // The received files that wait to be counted, with the bytes of their last step.
  const received = [];

  function changed() {
    // Until `resetEnd` the view keeps what it has, and then everything is new.
    if (draft) return newChanges();
    if (!changes) {
      changes = newChanges();
      onChange();
    }
    return changes;
  }

  // Brings the numbers of an item and of the folders above it up to date.
  function count(item, moved = 0) {
    const {levels, rows} = changed()[item.side];
    const before = item.totals;
    item.totals = totalsOf(item);
    item.moved += moved;
    rows.add(item.key);
    if (!before !== !item.totals) levels.add(item.parent.key);
    for (let folder = item.parent; folder; folder = folder.parent) {
      const wasVisible = isVisible(folder);
      addTotals(folder.totals, before, -1);
      addTotals(folder.totals, item.totals, 1);
      folder.moved += moved;
      rows.add(folder.key);
      if (folder.parent && isVisible(folder) !== wasVisible) levels.add(folder.parent.key);
    }
  }

  function folderOf(tray, names) {
    let folder = tray.root;
    for (const name of names) {
      let next = tray.rows.get(`${folder.key}${name}/`);
      if (!next) {
        next = newFolder(folder.side, folder, name);
        folder.children.add(next);
        tray.rows.set(next.key, next);
      }
      folder = next;
    }
    return folder;
  }

  function hide(item, removal) {
    item.removal = removal;
    removal.ids.add(item.id);
    count(item);
  }

  // The rows that a removal hides, during a replay those of both lists.
  function hiddenBy(removal) {
    const trays = [lists, draft].filter(Boolean).map((each) => each[removal.side]);
    return trays.flatMap(({items}) => [...removal.ids].map((id) => items.get(id)))
      .filter((item) => item?.removal === removal);
  }

  function newItem(tray, key, folders) {
    const parent = folderOf(tray, folders);
    const item = {key, side: parent.side, parent, moved: 0};
    // A replaced item left its id behind as the key of the row.
    while (tray.rows.has(item.key)) item.key += "+";
    parent.children.add(item);
    tray.rows.set(item.key, item);
    return item;
  }

  function add(side, {id, addedId, kind, name = "", size = 0, held = 0, text, replaces}) {
    const tray = (draft ?? lists)[side];
    const known = lists[side].items.has(id);
    const names = name.split("/");
    const folders = names.splice(0, Math.min(names.length - 1, maxDepth));
    const item = tray.items.get(id) ?? tray.items.get(replaces) ?? newItem(tray, id, folders);
    tray.items.delete(item.id);
    tray.items.set(id, item);
    Object.assign(item, {
      id, addedId, kind, name: names.join("/"), text, size, bytes: held, withdrawn: false,
      state: side === "own" ? "offered" : "available",
      reason: undefined, note: undefined, again: false, removal: undefined,
      // The state that follows says so again. A file that is only confirmed has none.
      transferred: false,
    });
    // An item can leave and return while its removal waits. Under a new id it is
    // the same content after a new link, or a changed file of a removed folder.
    const find = (test) => [...removals].find((removal) => removal.side === side && test(removal));
    const removal = find(({ids}) => ids.has(id)) ??
      (known ? undefined : find(({ids, addedIds}) => ids.has(replaces) || addedIds.has(addedId)));
    if (removal) hide(item, removal);
    else count(item);
  }

  function drop(tray, item) {
    item.removal = "dropped";
    count(item);
    tray.items.delete(item.id);
    let row = item;
    do {
      row.parent.children.delete(row);
      tray.rows.delete(row.key);
      row = row.parent;
    } while (row.parent && row.children.size === 0);
  }

  // A browser that cannot take a second download reports its files as done too. Only
  // the failed command says so, which follows before any other work. No earlier event
  // tells them apart: such a file can be `receiving`, an empty one with all it has.
  function countReceived(item, moved) {
    received.push({item, moved});
    queueMicrotask(() => {
      const finished = received.splice(0);
      if (finished.length === 0) return;
      let bytes = 0;
      for (const each of finished) {
        count(each.item, each.moved);
        bytes += each.item.size;
      }
      onFinished("received", bytes, finished.length);
    });
  }

  function changeState(item, {state, reason, again = false, note = noteFor(state, reason)}) {
    const status = statuses[state];
    if (!status) return;
    Object.assign(item, {state, reason, note, again});
    let moved = 0;
    if (item.kind === "file") item.height = undefined;
    if (isTransfer(status)) item.transferred = true;
    if (status === "waiting") item.started = false;
    // The next receiver can hold less of the file, or nothing.
    if (state === "offered" || state === "queued") item.bytes = 0;
    // A browser keeps no part of a download that ended.
    if ((draft ?? lists).inBrowser && (state === "available" || state === "pulled")) item.bytes = 0;
    if (state === "offered") item.delivered = false;
    if (status === "finished") {
      // Without a transfer, the content was there before. With a reason, the
      // transfer was a second one that ended early.
      if (item.transferred && !item.delivered && !reason) {
        const rest = item.size - item.bytes;
        if (item.kind === "file" && item.side === "received" && !draft) {
          countReceived(item, rest);
        } else {
          moved = rest;
          if (item.kind === "file" && !draft) onFinished("own", item.size, 1);
        }
      }
      item.transferred = false;
      item.delivered = state === "delivered";
      item.bytes = item.size;
    }
    count(item, moved);
  }

  function changeProgress(item, {bytes}) {
    if (!isTransfer(statuses[item.state])) return;
    // The first progress of an attempt holds the bytes of earlier ones.
    const moved = item.started ? Math.max(0, bytes - item.bytes) : 0;
    Object.assign(item, {bytes, started: true});
    count(item, moved);
  }

  function withdraw(tray, item) {
    switch (statuses[item.state]) {
      case "offered":
        if (!item.note) return drop(tray, item);
        // Falls through: a cut file can lie in the downloads folder.
      case "running":
      case "waiting":
        item.withdrawn = true;
        return changeState(item, {state: "failed", reason: "noLongerOffered", note: item.note});
      case "failed":
        item.withdrawn = true;
        return count(item);
    }
  }

  function endReset() {
    if (!draft) return;
    for (const side of ["own", "received"]) {
      for (const {id, height} of lists[side].items.values()) {
        const item = draft[side].items.get(id);
        if (item) item.height = height;
      }
    }
    lists = draft;
    draft = undefined;
    changed().all = true;
  }

  function request(type, items) {
    if (items.length > 0) send({type, ids: items.map(({id}) => id)});
  }

  function remove(row, onCommit) {
    const {side} = row;
    const items = [...itemsOf(row)];
    // All that the user added goes, so a native engine also stops watching the folder.
    const whole = side === "own" && !row.parent?.parent;
    const addedIds = new Set(whole ? items.map(({addedId}) => addedId) : []);
    const removal = {side, addedIds, ids: new Set(), onCommit};
    for (const item of items) hide(item, removal);
    removal.timer = setTimeout(() => commit(removal), undoMillis);
    removals.add(removal);
    return () => {
      if (!removals.delete(removal)) return;
      clearTimeout(removal.timer);
      for (const item of hiddenBy(removal)) {
        item.removal = undefined;
        count(item);
      }
    };
  }

  // The rows stay hidden until the feed reports that they are gone.
  function commit(removal) {
    removals.delete(removal);
    clearTimeout(removal.timer);
    const {side, addedIds, onCommit} = removal;
    // An item that an earlier undo brought back would go with its `addedId`.
    const kept = new Set([...itemsOf(lists[side].root)].map(({addedId}) => addedId));
    const ids = new Set([...addedIds].filter((id) => !kept.has(id)));
    for (const item of hiddenBy(removal)) {
      if (item.withdrawn) drop(lists[side], item);
      else if (!ids.has(item.addedId)) ids.add(item.id);
    }
    if (ids.size > 0) send({type: side === "own" ? "remove" : "dismiss", ids: [...ids]});
    onCommit?.();
  }

  /**
   * What a visible row offers, the main action first. On the tray itself,
   * `download` is the action for all of its offered files.
   *
   * @param {Folder | Item} row
   * @returns {Action[]}
   */
  function actionsOf(row) {
    if (row.kind === "text") return ["copy", "remove"];
    const {totals, side, key} = row;
    const actions = [];
    if (side === "received" && lists.inSession) {
      if (totals.offered > 0) actions.push("download");
      else if (totals.retryable > 0 && key) actions.push("retry");
      else if (totals.again > 0 && !totals.failed && key) actions.push("downloadAgain");
    }
    actions.push(isTransfer(statusOf(row)) ? "cancel" : "remove");
    return actions;
  }

  return {
    /**
     * Applies an event. Those of items that are gone are ignored, and so are
     * events that the lists do not depend on.
     *
     * @param {FeedEvent} event
     */
    apply(event) {
      const {type} = event;
      const target = draft ?? lists;
      const side = event.own || type.startsWith("own") ? "own" : "received";
      const item = target[side].items.get(event.id);
      switch (type) {
        case "reset":
          draft = newLists();
          break;
        case "resetEnd":
          endReset();
          break;
        case "sessionStarted":
        case "sessionEnded":
          target.inSession = type === "sessionStarted";
          changed().all = true;
          break;
        case "ownItem":
        case "offerReceived":
          add(side, event);
          break;
        case "ownState":
        case "receivedState":
          if (item && event.state === "dismissed") drop(target[side], item);
          else if (item) changeState(item, event);
          break;
        case "ownItemRemoved":
          if (item) drop(target[side], item);
          break;
        case "offerRemoved":
          if (item) withdraw(target[side], item);
          break;
        case "progress":
          if (item) changeProgress(item, event);
          break;
        case "browserInfo":
          target.inBrowser = true;
          break;
        case "commandFailed":
          if (event.command === "pull") received.length = 0;
          break;
      }
    },

    /**
     * The changes since the last call.
     *
     * @returns {Changes}
     */
    takeChanges() {
      const taken = changes ?? newChanges();
      changes = undefined;
      return taken;
    },

    /**
     * @param {Side} side
     * @param {string} key "" for the tray, whose `totals` are its summary
     * @returns {Folder | Item | undefined} undefined when the row is hidden or gone
     */
    row(side, key) {
      const row = lists[side].rows.get(key);
      return key === "" || isVisible(row) ? row : undefined;
    },

    /**
     * The rows in a folder, in the order of the list, inside a folder with its
     * folders first. When nothing is left in it, the nearest one above it that
     * has items takes its place, at last the tray.
     *
     * @param {Side} side
     * @param {string} key of the folder
     * @returns {{folder: Folder, rows: (Folder | Item)[]}}
     */
    level(side, key) {
      const tray = lists[side];
      let path = key;
      while (path && !isVisible(tray.rows.get(path))) {
        path = path.slice(0, path.lastIndexOf("/", path.length - 2) + 1);
      }
      const folder = tray.rows.get(path);
      const rows = [...folder.children].filter(isVisible);
      if (path) rows.sort((a, b) => Boolean(b.children) - Boolean(a.children));
      return {folder, rows};
    },

    actionsOf,

    /**
     * Carries out an action of a row with at most one command for all of its
     * items. `copy` is left to the view. A removal hides the row at once and
     * sends its command after 6 seconds.
     *
     * @param {Side} side
     * @param {string} key
     * @param {Action} action
     * @param {() => void} [onCommit] for `remove`, called when it can no longer be undone, also by
     *   `flush`. A message with the undo action has to go then
     * @returns {(() => void) | undefined} for `remove`, the function that undoes it in this time
     */
    act(side, key, action, onCommit) {
      const row = lists[side].rows.get(key);
      if (!isVisible(row) || !actionsOf(row).includes(action)) return undefined;
      const select = (test) => [...itemsOf(row)].filter(({totals}) => test(totals));
      switch (action) {
        case "download":
        case "retry":
        case "downloadAgain":
          request("pull", select((totals) => totals[pulls[action]]));
          break;
        case "cancel":
          request(side === "own" ? "remove" : "stop", select(({running, waiting}) => running || waiting));
          break;
        case "remove":
          return remove(row, onCommit);
      }
      return undefined;
    },

    /** Sends the removals that can still be undone, before the session is left. */
    flush() {
      for (const removal of [...removals]) commit(removal);
    },
  };
}
