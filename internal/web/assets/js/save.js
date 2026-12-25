// Hands stored files to the user: one as itself, several as one zip.

import {saveNames} from "./batch.js";
import {cleanName} from "./names.js";
import {zipParts} from "./zip.js";

// What the other device sent must never be shown or run on the site.
const type = "application/octet-stream";

// How long after its click the browser can still need an object URL to start
// the download.
const clickTime = 60_000;
// The message of the AbortError with which WebKit reports a file that it could
// not read for the share sheet.
const unreadable = "Abort due to error while reading files.";

// The object URLs of the downloads, with the ids of the items in each. The
// browser may still read one, so it lives as long as its copies.
const urls = new Map();
// A second share would fail, or cancel the first one without an end.
let sharing = false;

/**
 * Whether files leave only through a tap of the user, as in an app on the home
 * screen of iOS, where a download ends in a preview without a way back.
 *
 * @returns {boolean}
 */
export const saveByTap = () => navigator.standalone === true;

/**
 * @typedef {object} SaveResult
 * @property {string[]} saved the items that were handed to the user
 * @property {string} name the name of the saved file, "" when there is none
 * @property {string[]} gone the items whose copy is gone
 * @property {boolean} refused the share sheet could not be used
 */

// One file as itself, several as a zip, of the type above.
function pack(copies, now) {
  const names = copies.map(({content}) => cleanName(content.name) ?? "_");
  const {name, entries} = saveNames(names, now);
  const parts = entries
    ? zipParts(copies.map(({content, crc, file}, i) => (
      {name: entries[i], size: content.size, crc, time: content.mtime, blob: file}
    )))
    : [copies[0].file];
  return {name, blob: new Blob(parts, {type})};
}

function download(name, blob, ids) {
  const link = document.createElement("a");
  link.href = URL.createObjectURL(blob);
  link.download = name;
  link.click();
  const old = Promise.withResolvers();
  setTimeout(old.resolve, clickTime);
  urls.set(link.href, {ids, old: old.promise});
}

/**
 * Saves the copies of the items and marks them as saved. Everything up to the
 * download or the share sheet happens before the call returns, so it works
 * within the tap that asked for it. Where `saveByTap`, a share sheet that the
 * user closes saves nothing and is no refusal, and neither does a call while an
 * earlier share has not ended.
 *
 * @param {Pick<import("./store.js").Store, "file" | "markSaved">} store
 * @param {string[]} ids
 * @param {{now?: () => number}} [options] the clock, for the name of a zip
 * @returns {Promise<SaveResult>}
 */
export async function save(store, ids, {now = Date.now} = {}) {
  const held = [];
  const copies = [];
  const gone = [];
  for (const id of ids) {
    const copy = store.file(id);
    if (copy) {
      held.push(id);
      copies.push(copy);
    } else {
      gone.push(id);
    }
  }
  const nothing = {saved: [], name: "", gone, refused: false};
  if (held.length === 0 || sharing) return nothing;
  const {name, blob} = pack(copies, now());
  if (saveByTap()) {
    try {
      const data = {files: [new File([blob], name, {type})]};
      if (!navigator.canShare?.(data)) return {...nothing, refused: true};
      sharing = true;
      await navigator.share(data);
    } catch (error) {
      // An AbortError is also how the user closes the sheet.
      return {...nothing, refused: error.name !== "AbortError" || error.message === unreadable};
    } finally {
      sharing = false;
    }
  } else {
    download(name, blob, held);
  }
  void store.markSaved(held).catch(() => {});
  return {saved: held, name, gone, refused: false};
}

function revoke(url) {
  const {old} = urls.get(url);
  urls.delete(url);
  void old.then(() => URL.revokeObjectURL(url));
}

/**
 * Ends the object URLs that hold a copy of one of these items, each not before
 * a minute after its click. To be called when copies are removed.
 *
 * @param {string[]} ids
 */
export function release(ids) {
  const removed = new Set(ids);
  for (const [url, held] of urls) {
    if (held.ids.some((id) => removed.has(id))) revoke(url);
  }
}

/** Ends all object URLs in the same way. To be called when the list is cleared. */
export function releaseAll() {
  for (const url of urls.keys()) revoke(url);
}
