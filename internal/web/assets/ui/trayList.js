// The rows of one tray in the document: only those in view, in the open folder.

import {fill, splitLinks} from "./format.js";
import {fileIcon} from "./rowTexts.js";
import {rowWindow} from "./rowWindow.js";

/** @typedef {import("./trayModel.js").Folder} Folder */
/** @typedef {import("./trayModel.js").Item} Item */

/**
 * A row in the document. The template is looked up at each clone, because
 * templstack replaces it when it renders the page again.
 *
 * @typedef {object} Entry
 * @property {Folder | Item} row
 * @property {string} template
 * @property {number} index
 * @property {HTMLElement} element
 * @property {Record<string, HTMLElement>} parts
 * @property {string} [icon] the shown one of a file
 * @property {Map<string, HTMLElement>} buttons those that the element had so far, by their action
 * @property {boolean} long whether a text has more lines than its short form
 * @property {number} limit where the links of a shortened text end, in characters
 * @property {string} [text] the shown text
 * @property {number} [linked] where its links end
 */

const quiet = {preventScroll: true};
// Until the first row has been measured.
const usualHeight = 72;
// More characters than the lines of a shortened text can hold.
const maxShown = 2000;

/** @returns {Record<string, HTMLElement>} the elements that `data-part` names */
export function partsOf(element) {
  return Object.fromEntries(Array.from(element.querySelectorAll("[data-part]"), (part) => [part.dataset.part, part]));
}

/** Changes a text only when it is another one, so that nothing is laid out again. */
export function setText(element, text) {
  if (element.textContent !== text) element.textContent = text;
}

const clone = (id, selector = "*") => document.getElementById(id).content.querySelector(selector).cloneNode(true);

// Makes `elements` the children of `parent`. It leaves alone what is in its
// place, because a moved element loses the focus.
function arrange(parent, elements) {
  const wanted = new Set(elements);
  for (const child of Array.from(parent.children)) if (!wanted.has(child)) child.remove();
  let next = parent.firstElementChild;
  for (const element of elements) {
    if (element === next) next = next.nextElementSibling;
    else parent.insertBefore(element, next);
  }
}

// Shows a text, with the addresses that begin before `end` as links. Strings
// become text nodes.
function setLinkedText(element, text, end) {
  let start = 0;
  element.replaceChildren(...splitLinks(text).map((part) => {
    const isLink = part.kind === "link" && start < end;
    start += part.text.length;
    if (!isLink) return part.text;
    const link = clone("textLink");
    link.href = part.text;
    link.textContent = part.text;
    return link;
  }));
  element.normalize();
}

// Where the first link begins that a shortened text cuts off, if there is one.
// The keyboard would reach it and scroll the text.
function cutLink(element) {
  const {bottom} = element.getBoundingClientRect();
  const link = Array.from(element.children).find((each) => each.getBoundingClientRect().bottom > bottom + 1);
  if (!link) return undefined;
  const range = document.createRange();
  range.setStart(element, 0);
  range.setEndBefore(link);
  return range.toString().length;
}

function templateOf({children, kind}) {
  if (children) return "folderRow";
  return kind === "text" ? "textRow" : "fileRow";
}

// The name of a row for a screen reader: a text goes by its first line.
const subjectOf = ({kind, name, text}) => (kind === "text" ? text.trim().match(/^.{0,60}/u)[0] : name);

/**
 * @param {object} config
 * @param {HTMLElement} config.tray
 * @param {import("./trayModel.js").Side} config.side
 * @param {object} config.model
 * @param {(row: Folder | Item) => import("./rowTexts.js").RowText} config.describe
 * @param {object} config.texts `TrayTexts` of the catalog
 */
export function createTrayList({tray, side, model, describe, texts}) {
  const {scroller, before, after, rows: list, crumbs, back, folder: folderName, path} = partsOf(tray);
  /** @type {Map<string, Entry>} */
  const entries = new Map();
  const entryOf = new WeakMap();
  // The scroll positions of the folders above the open one.
  const tops = new Map();
  const expanded = new Set();
  /** @type {(Folder | Item)[]} */
  let rows = [];
  let openKey = "";
  // Set when the user goes to another folder, with the row that gets the focus.
  let request;
  let top = 0;
  let height = 0;
  let rowHeight = usualHeight;
  // Whether something other than an event asks for another choice of rows.
  let stale = true;
  let choosing = false;

  function create(template) {
    const element = clone(template);
    const entry = {template, index: -1, element, parts: partsOf(element), buttons: new Map(), long: false, limit: maxShown};
    entryOf.set(element, entry);
    return entry;
  }

  function showIcon(entry, icon) {
    if (entry.icon === icon) return;
    entry.icon = icon;
    entry.parts.icon.replaceChildren(clone("fileIcons", `:has([href$="#${icon}"])`));
  }

  function showActions({row, parts, buttons}) {
    arrange(parts.actions, model.actionsOf(row).map((action) => {
      if (!buttons.has(action)) buttons.set(action, clone("rowActions", `[data-action=${action}]`));
      const button = buttons.get(action);
      setText(button.querySelector("[data-subject]"), subjectOf(row));
      return button;
    }));
  }

  function fillEntry(entry) {
    const {row, element, parts} = entry;
    const {status, detail, word, note, moving, progress} = describe(row);
    if (status) element.dataset.status = status;
    else delete element.dataset.status;
    element.toggleAttribute("data-speed", moving);
    setText(parts.word, word);
    showActions(entry);
    if (parts.text) return;
    if (parts.icon) showIcon(entry, fileIcon(row.name));
    setText(parts.name, row.name);
    parts.name.title = row.name;
    setText(parts.detail, detail);
    setText(parts.note, note);
    parts.note.hidden = !note;
    parts.progress.hidden = progress === undefined;
    parts.progress.value = progress ?? 0;
    parts.progress.ariaLabel = fill(texts.progress, {name: row.name});
  }

  // Returns whether the text has to be measured again.
  function showText(entry) {
    const {row, element, parts, long, limit} = entry;
    if (!parts.text) return false;
    const open = expanded.has(row.key);
    const linked = open ? Infinity : limit;
    element.toggleAttribute("data-expanded", open);
    parts.expand.hidden = !long && !open;
    parts.expand.ariaExpanded = String(open);
    if (entry.text === row.text && entry.linked === linked) return false;
    Object.assign(entry, {text: row.text, linked});
    setText(parts.expand.querySelector("[data-subject]"), subjectOf(row));
    setLinkedText(parts.text, row.text, linked);
    return true;
  }

  function place(entry, index) {
    entry.index = index;
    entry.element.ariaPosInSet = String(index + 1);
    entry.element.ariaSetSize = String(rows.length);
  }

  function showFolder(folder) {
    const names = [];
    for (let above = folder.parent; above?.parent; above = above.parent) names.unshift(above.name);
    crumbs.hidden = !folder.parent;
    setText(folderName, folder.name);
    setText(path, names.length > 0 ? fill(texts.inside, {path: names.join(texts.pathSeparator)}) : "");
    for (const name of [folderName, path]) name.title = name.textContent;
  }

  // The entries whose rows have left, for the rows that come into view. They
  // keep their place in the document only when every row is another one.
  function release(wanted) {
    const free = [];
    for (const [key, entry] of entries) {
      if (wanted.has(key)) continue;
      entries.delete(key);
      if (entry.element.contains(document.activeElement)) entry.element.remove();
      else free.push(entry);
    }
    if (entries.size > 0) for (const {element} of free) element.remove();
    return free;
  }

  function showRows(indexes, isChanged) {
    const free = release(new Set(indexes.map((index) => rows[index].key)));
    let isNew = false;
    const elements = indexes.map((index) => {
      const row = rows[index];
      let entry = entries.get(row.key);
      const changed = !entry || isChanged(row);
      if (!entry) {
        isNew = true;
        const template = templateOf(row);
        const at = free.findIndex((each) => each.template === template);
        entry = at < 0 ? create(template) : free.splice(at, 1)[0];
        Object.assign(entry, {long: false, limit: maxShown});
        entries.set(row.key, entry);
      }
      entry.row = row;
      if (changed) fillEntry(entry);
      isNew = showText(entry) || isNew;
      place(entry, index);
      return entry.element;
    });
    arrange(list, elements);
    return isNew;
  }

  const heightOf = (index) => rows[index].height ?? rowHeight;

  // New rows are slow. A frame draws those in view, and the next frame the
  // margin around them, which is as wide on both sides except at an end of the
  // list. A row with the focus stays.
  function viewFirst({first, end, before: above, after: below, focus: outside}, focus) {
    let excess = -Math.ceil(height / rowHeight) - 2;
    for (let index = first; index < end; index++) if (!entries.has(rows[index].key)) excess++;
    for (; excess > 0; excess--) {
      const atStart = first > 0 && (end === rows.length || excess % 2 === 0);
      if (focus === (atStart ? first : end - 1)) break;
      if (atStart) above += heightOf(first++);
      else below += heightOf(--end);
    }
    const indexes = Array.from({length: end - first}, (_, offset) => first + offset);
    if (outside < first) indexes.unshift(outside);
    else if (outside >= end) indexes.push(outside);
    return {indexes, above, below};
  }

  // Puts the focus back, or on the closest thing when its button has left.
  function focusRow(entry, element) {
    if (element?.isConnected && !element.hidden) {
      if (document.activeElement !== element) element.focus(quiet);
      return;
    }
    const buttons = Array.from(entry?.element.querySelectorAll("button:not([hidden])") ?? []);
    const same = buttons.find((button) => button.dataset.action === element?.dataset.action);
    (same ?? buttons[0] ?? tray).focus(quiet);
  }

  function go(key, returnTo) {
    tops.set(openKey, scroller.scrollTop);
    openKey = key;
    request = {returnTo};
    stale = true;
  }

  return {
    /** @returns {Folder | Item | undefined} the row that an element belongs to */
    rowOf: (element) => entryOf.get(element.closest("li"))?.row,

    open(key) {
      tops.delete(key);
      go(key);
    },

    back() {
      go(model.row(side, openKey)?.parent.key ?? "", openKey);
    },

    toggleText(key) {
      if (!expanded.delete(key)) expanded.add(key);
      stale = true;
    },

    /** The list was scrolled or has another height, so other rows can be in view. */
    invalidate() {
      stale = true;
    },

    /** Forgets what another width changes. */
    resize() {
      for (const row of rows) row.height = undefined;
      for (const entry of entries.values()) entry.limit = maxShown;
    },

    /**
     * Reads what `draw` needs. The document has not changed since the last
     * frame, so this is cheap. Without another choice of rows there is nothing
     * to read, and a frame costs the same for a list of any length.
     *
     * @param {boolean} all
     * @param {import("./trayModel.js").SideChanges} changes
     */
    measure(all, {levels}) {
      choosing = all || stale || levels.has(openKey);
      if (!choosing) return;
      stale = false;
      top = scroller.scrollTop;
      height = scroller.clientHeight;
      for (const entry of entries.values()) {
        const {row, element, parts} = entry;
        row.height = element.offsetHeight || undefined;
        if (!parts.text) continue;
        const open = element.hasAttribute("data-expanded");
        entry.long = open || parts.text.scrollHeight > parts.text.clientHeight;
        if (!entry.long) entry.limit = maxShown;
        else if (!open) entry.limit = cutLink(parts.text) ?? entry.limit;
      }
      const [first] = entries.values();
      if (first) rowHeight = parseFloat(getComputedStyle(first.element).minHeight) || rowHeight;
    },

    /**
     * @param {boolean} all whether everything is new
     * @param {import("./trayModel.js").SideChanges} changes
     * @param {(row: Folder | Item) => boolean} isChanged whether a row has other content
     * @returns {boolean} whether new rows have to be measured in the next frame
     */
    draw(all, {levels}, isChanged) {
      const active = document.activeElement;
      const focused = entryOf.get(active?.closest("li"));
      if (!choosing) {
        for (const entry of entries.values()) if (isChanged(entry.row)) fillEntry(entry);
        if (focused) focusRow(focused, active);
        return false;
      }
      let moved = Boolean(request);
      if (all || moved || levels.has(openKey)) {
        const level = model.level(side, openKey);
        ({rows} = level);
        moved ||= level.folder.key !== openKey;
        openKey = level.folder.key;
        if (all || moved) showFolder(level.folder);
      }
      const shownTop = top;
      if (moved) top = tops.get(openKey) ?? 0;

      const hasFocus = Boolean(focused) || (moved && active === back);
      const focusKey = request ? request.returnTo : focused?.row.key;
      let focus = focusKey === undefined ? -1 : rows.findIndex(({key}) => key === focusKey);
      if (focus < 0 && hasFocus) focus = Math.min(focused?.index ?? 0, rows.length - 1);

      const view = rowWindow({count: rows.length, heightOf, top, height, focus});
      const {indexes, above, below} = viewFirst(view, focus);
      stale = showRows(indexes, isChanged);
      before.style.height = `${above}px`;
      after.style.height = `${below}px`;

      // Without need, this would lay out the page once more.
      if (top !== shownTop) scroller.scrollTop = top;
      if (request && !crumbs.hidden && request.returnTo === undefined) back.focus(quiet);
      else if (request || hasFocus) focusRow(entries.get(rows[focus]?.key), focused && active);
      request = undefined;
      return stale;
    },
  };
}
