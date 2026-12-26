// The first session of a page: from its address, or from before a reload.

import {plural} from "./format.js";
import {addShared} from "./shared.js";

// How long the start waits for the feed to list the shared files.
const listMillis = 5000;

/**
 * Reads what the address asks for, and removes it.
 *
 * @returns {{code: string, shared: string | null}} code is empty without a valid one
 */
export function takeAddress() {
  const query = new URLSearchParams(location.search);
  if (location.search) history.replaceState(history.state, "", location.pathname);
  const code = query.get("c") ?? "";
  return {code: /^[0-9]{4}$/.test(code) ? code : "", shared: query.get("shared")};
}

/**
 * @param {object} config
 * @param {ReturnType<typeof takeAddress>} config.address
 * @param {Pick<import("../js/feed.js").Feed, "addFiles">} config.feed
 * @param {Pick<ReturnType<typeof import("./toasts.js").createToasts>, "add">} config.toasts
 * @param {object} config.texts `ShellTexts` of the catalog
 * @param {import("../js/batch.js").Timers} config.timers
 */
export function createFirstSession({address, feed, toasts, texts, timers}) {
  // How many added files the feed has listed or named as a problem.
  let listed = 0;
  let onListed = () => {};
  let saved;

  // The engine reads each file before it lists it. Until then the home screen
  // would look empty, and open a sheet that is due.
  async function untilListed(count) {
    if (listed >= count) return;
    const {promise, resolve} = Promise.withResolvers();
    onListed = () => {
      if (listed >= count) resolve();
    };
    timers.setTimeout(resolve, listMillis);
    await promise;
  }

  return {
    /** The feed told of a session from before a reload. */
    save(event) {
      saved = event;
    },

    /** The feed listed an added file, or named a problem with it. */
    noteAdded() {
      listed++;
      onListed();
    },

    /**
     * Adds the shared files first.
     *
     * @returns {Promise<{type: "host", code: string} | {type: "join", code: string} | undefined>}
     *   the session to begin, where a host gets the code back that it had
     */
    async find() {
      const count = await addShared(feed.addFiles).catch(() => 0);
      await untilListed(count);
      if (address.shared === "failed" || (address.shared === "1" && count === 0)) toasts.add(texts.notices.shareFailed);
      // As an error, it stays longer.
      if (saved?.ownItems > 0) toasts.add({kind: "error", text: plural(saved.ownItems, texts.chooseAgain)});
      const code = address.code || saved?.code;
      if (saved?.role === "host" && saved.code === code) return {type: "host", code};
      return code ? {type: "join", code} : undefined;
    },
  };
}
