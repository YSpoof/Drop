// What a row and a tray say, in the words of the catalog.

import {fill, plural, remaining, size, speed, wordsFor} from "./format.js";
import {noteOf, statusOf} from "./trayModel.js";

/** @typedef {import("./trayModel.js").Folder} Folder */
/** @typedef {import("./trayModel.js").Item} Item */
/** @typedef {import("./trayModel.js").Totals} Totals */
/** @typedef {import("../js/rate.js").Estimate} Estimate */

/**
 * @typedef {object} RowText
 * @property {import("./trayModel.js").Status} [status]
 * @property {string} detail
 * @property {string} word the state, which continues `detail`
 * @property {string} note the sentence below the state about a download that ended early, or empty
 * @property {boolean} moving whether `detail` holds a speed
 * @property {number} [progress] from 0 to 1, absent without a bar
 */

const fileTypes = {
  image: /\.(avif|gif|heic|jpe?g|png|svg|webp)$/i,
  video: /\.(avi|m4v|mkv|mov|mp4|webm)$/i,
  audio: /\.(aac|flac|m4a|mp3|ogg|opus|wav)$/i,
  archive: /\.(7z|gz|rar|tar|xz|zip|zst)$/i,
};

// The state of the feed that names the status of a folder.
const folderStates = {
  own: {
    running: "sending", waiting: "queued", failed: "failed", offered: "offered", declined: "declined",
    finished: "delivered",
  },
  received: {running: "receiving", waiting: "pulled", failed: "failed", offered: "available", finished: "done"},
};

// The state of an item that runs while the link is lost.
const pausedStates = {own: "offered", received: "interrupted"};

/** @returns {string} the name of the icon for a file */
export function fileIcon(name) {
  return Object.keys(fileTypes).find((type) => fileTypes[type].test(name)) ?? "file";
}

/** @param {Totals} totals */
export function progressOf({bytes = 0, wantedSize = 0}) {
  return wantedSize > 0 ? bytes / wantedSize : 0;
}

// How many bytes a row has so far: those of its transfer, or those of its offers
// that are stored, with its finished files. Undefined without such a part.
function partOf(status, {bytes = 0, held = 0}) {
  if (status === "running" || (status === "waiting" && bytes > 0)) return bytes;
  if (status === "offered" && held > 0) return bytes + held;
  return undefined;
}

/** @param {object} texts `TrayTexts` of the catalog */
export function createRowTexts(texts) {
  const words = {own: texts.sent, received: texts.download};
  const notes = {
    refused: texts.note.refused, interrupted: texts.note.interrupted, interruptedAgain: texts.noteDone.interrupted,
  };
  const join = (...parts) => parts.filter(Boolean).join(texts.separator);
  const partly = (done, total) => fill(texts.sizeProgress, {done, total});
  const speedOf = (estimate) => (estimate.speed > 0 ? speed(estimate.speed) : "");

  // The advice fits only who can follow it: a full disk is that of the receiver.
  function failureOf({side, reason, withdrawn}) {
    const failed = fill(texts.failed, {reason: wordsFor(texts.fail, reason)});
    const helps = side === "own" ? reason === "changed" : reason !== "changed" && !withdrawn;
    const advice = helps && texts.advice[reason];
    return advice ? fill(texts.advised, {failed, advice}) : failed;
  }

  function wordOf(row, status, paused) {
    const {side, totals} = row;
    const held = status === "running" || (row.children && side === "received" && status === "waiting");
    // The last step of a download needs no sender.
    const isLastStep = side === "received" && status === "running" &&
      totals.arrived - (totals.finished ?? 0) === totals.running;
    if (paused && held && !isLastStep) return words[side][pausedStates[side]];
    if (row.children && status === "failed") return plural(totals.failed, texts.filesFailed);
    if (row.children) return words[side][folderStates[side][status]];
    if (status === "failed") return failureOf(row);
    return wordsFor(words[side], row.state);
  }

  function amountOf({children, totals}, status, part) {
    // A folder in a transfer counts its files, not their bytes.
    if (children && part !== undefined && status !== "offered") return partly(totals.arrived, totals.files);
    const amount = part === undefined ? size(totals.size) : partly(size(part), size(totals.size));
    return children ? fill(texts.filesSize, {files: plural(totals.files, texts.files), size: amount}) : amount;
  }

  return {
    /**
     * @param {Folder | Item} row a visible one
     * @param {Estimate} estimate
     * @param {boolean} paused whether the link is lost
     * @returns {RowText}
     */
    row(row, estimate, paused) {
      if (row.kind === "text") {
        const failed = row.state === "failed";
        const word = failed ? failureOf(row) : words.own[row.state];
        return {status: failed ? "failed" : undefined, detail: "", note: "", moving: false,
          word: row.side === "own" ? texts.separator + word : ""};
      }
      const status = statusOf(row);
      const part = partOf(status, row.totals);
      // The bar of an offer covers all of its files, that of a transfer those that are wanted.
      const whole = status === "offered" ? row.totals.size : row.totals.wantedSize;
      const speedText = status === "running" && !paused ? speedOf(estimate) : "";
      const left = speedText && estimate.remaining !== undefined ? remaining(estimate.remaining) : "";
      return {
        status,
        detail: join(amountOf(row, status, part), speedText, left),
        word: texts.separator + wordOf(row, status, paused),
        note: notes[noteOf(row)] ?? "",
        moving: speedText !== "",
        progress: part === undefined ? undefined : progressOf({bytes: part, wantedSize: whole}),
      };
    },

    /**
     * The summary of a tray. `short` is for its tab, which shows a speed instead.
     *
     * @param {Totals} totals
     * @param {Estimate} estimate
     * @param {boolean} paused
     */
    tray({files, texts: textCount, finished, running, bytes}, estimate, paused) {
      const speedText = running > 0 && !paused ? speedOf(estimate) : "";
      if (files === 0) {
        const long = textCount > 0 ? plural(textCount, texts.items) : texts.nothing;
        return {long, short: long, speed: speedText};
      }
      const ready = fill(plural(files, texts.ready), {done: finished});
      return {long: fill(texts.readySize, {ready, size: size(bytes)}), short: speedText || ready, speed: speedText};
    },

    /** @param {Totals} totals */
    offers({offered, offeredSize}) {
      return fill(texts.offersSize, {files: plural(offered, texts.files), size: size(offeredSize)});
    },
  };
}
