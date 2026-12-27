// What the tab keeps in its storage: the entry of its session, and in it the
// keys of the content that it has downloaded completely.

import {roles, validCode} from "./wire.js";

const entryKey = "session";
// As long as the server reserves a code. Later it may belong to a stranger.
const entryLimit = 10 * 60_000;
const finishedLimit = 10_000;

/**
 * What the tab keeps of a session under the key "session", as JSON.
 *
 * @typedef {object} Kept
 * @property {"host" | "guest"} role
 * @property {string} code
 * @property {string} [token] of the code or, for a guest, of its last pairing
 * @property {string} [peerDeviceId] the peer of the last open link
 * @property {string} [hostDeviceId] of a guest, its host from the first paired on, also without a link so far
 * @property {number} ownItems the number of own files that are not delivered
 * @property {string[]} [finished] the keys of the finished content, the oldest first
 * @property {number} time when it was written, or that of the entry it continues
 *   while the server has not answered
 */

/**
 * @param {Pick<Storage, "getItem" | "setItem" | "removeItem">} storage that of the tab
 * @param {() => number} now the wall clock in milliseconds
 */
export function createKept(storage, now) {
  /** @returns {Kept | null} the entry, if it is recent enough to continue */
  function read() {
    try {
      const kept = JSON.parse(storage.getItem(entryKey));
      const isRecent = Math.abs(now() - kept.time) <= entryLimit;
      return isRecent && Object.hasOwn(roles, kept.role) && validCode(kept.code) ? kept : null;
    } catch {
      return null; // no entry, a damaged one, or no access to the storage
    }
  }

  // The keys are held here, so the page has them also without an entry.
  const finished = new Set(read()?.finished);

  // With the keys, or without them when the storage refuses an entry of that size.
  function store(entry) {
    const set = (keys) => storage.setItem(entryKey, JSON.stringify({...entry, finished: keys}));
    try {
      set(finished.size > 0 ? [...finished] : undefined);
    } catch {
      set(undefined);
    }
  }

  /**
   * Stores the entry with the keys. Without a code there is nothing to continue,
   * so the entry is removed.
   *
   * @returns what is stored now, without the keys
   */
  function write(entry) {
    try {
      if (entry?.code) {
        store(entry);
        return entry;
      }
      storage.removeItem(entryKey);
    } catch {
      // The session works without it, but not across a reload.
    }
    return null;
  }

  return {
    read,
    write,

    // Whether the entry of a session is still there. Another page of the tab can
    // have ended that session, or begun one of its own.
    holds({role, code}) {
      try {
        const kept = JSON.parse(storage.getItem(entryKey));
        return kept?.role === role && kept.code === code;
      } catch {
        return true; // It is not known.
      }
    },

    /** @param {string} key */
    has: (key) => finished.has(key),

    /** Remembers keys, without writing the entry. @param {string[]} keys */
    add(keys) {
      for (const key of keys) {
        finished.delete(key); // A new download makes it the youngest.
        finished.add(key);
      }
      for (const key of finished) {
        if (finished.size <= finishedLimit) break;
        finished.delete(key);
      }
    },

    /** Forgets the keys, in the entry too. */
    clear() {
      finished.clear();
      write(read());
    },
  };
}
