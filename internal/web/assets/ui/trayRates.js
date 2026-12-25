// The speed of each row that transfers something.

import {createRate} from "../js/rate.js";

/** @typedef {import("./trayModel.js").Folder} Folder */
/** @typedef {import("./trayModel.js").Item} Item */

/** @param {() => number} now milliseconds of a clock that does not go back */
export function createTrayRates(now) {
  /** @type {WeakMap<Folder | Item, ReturnType<typeof createRate>>} */
  const rates = new WeakMap();

  return {
    /**
     * Takes the moved bytes of a row that changed. This has to happen at each
     * event and not at each frame, because a hidden page has no frames.
     *
     * @param {Folder | Item} row
     */
    track(row) {
      const {running = 0, waiting = 0} = row.totals;
      // Between two of its files, a folder only waits.
      const active = running > 0 || (row.children && waiting > 0 && rates.has(row));
      if (!active) {
        rates.delete(row);
        return;
      }
      if (!rates.has(row)) rates.set(row, createRate());
      rates.get(row).add(now(), row.moved);
    },

    /**
     * @param {Folder | Item} row
     * @returns {import("../js/rate.js").Estimate}
     */
    read(row) {
      const {wantedSize = 0, bytes = 0} = row.totals;
      // The rate counts moved bytes, so the size is what will have moved at the end.
      return rates.get(row)?.read(now(), row.moved + wantedSize - bytes) ?? {speed: undefined, remaining: undefined};
    },
  };
}
