// The short messages: which ones are visible, and for how long.

/** @typedef {"info" | "success" | "error"} Kind */
/** @typedef {"pointer" | "focus"} Hold */

/**
 * A message to show. The words come with the page.
 *
 * @typedef {object} Message
 * @property {Kind} [kind] "info" without one
 * @property {string | ((count: number) => string)} text a function for a group, which gets the sum
 *   of the counts
 * @property {string} [label] of the action
 * @property {() => void} [action]
 * @property {string} [group] messages of the same group become one, which has the text and the
 *   action of the newest one. So that action has to fit them all
 * @property {number} [count] how many things this message is about, 1 without one
 */

/**
 * A visible message, as the page shows it.
 *
 * @typedef {object} Toast
 * @property {number} id
 * @property {Kind} kind
 * @property {string} text
 * @property {string} label empty without an action
 */

const maxShown = 3;
const shortMillis = 3000;
const longMillis = 6000;
// How long a group waits for more of its kind, so that a burst is one message
// and a screen reader announces it once.
const gatherMillis = 1000;

/** @returns {Toast} */
function toastOf({id, count, message}) {
  const {kind = "info", text, label = ""} = message;
  return {id, kind, text: typeof text === "function" ? text(count) : text, label};
}

/**
 * At most 3 messages are visible. A new one is shown at once, so that an undo
 * or the answer to a tap never waits, and the oldest one that nobody holds
 * gives way. A message leaves after 3 seconds, after 6 with an action or as an
 * error, and not while the pointer or the focus is on it.
 *
 * @param {object} config
 * @param {import("../js/batch.js").Timers} config.timers
 * @param {(toasts: Toast[]) => void} config.onChange receives the visible messages, the oldest first
 */
export function createToasts({timers, onChange}) {
  const {setTimeout, clearTimeout} = timers;
  const shown = [];
  // The groups that are not visible yet, by name.
  const gathering = new Map();
  let lastId = 0;

  const publish = () => onChange(shown.map(toastOf));
  const find = (id) => shown.find((entry) => entry.id === id);

  function discard(entry) {
    clearTimeout(entry.timer);
    shown.splice(shown.indexOf(entry), 1);
  }

  function remove(entry) {
    discard(entry);
    publish();
  }

  // The time of a message starts, or starts again, unless it is held.
  function startTime(entry) {
    clearTimeout(entry.timer);
    if (entry.holds.size > 0) return;
    const {action, kind} = entry.message;
    entry.timer = setTimeout(() => remove(entry), action || kind === "error" ? longMillis : shortMillis);
  }

  function show(entry) {
    shown.push(entry);
    startTime(entry);
    if (shown.length > maxShown) discard(shown.find(({holds}) => holds.size === 0));
    publish();
  }

  return {
    /**
     * @param {Message} message
     * @returns {number} its id, or that of the message of its group that it joined
     */
    add(message) {
      const {group, count = 1} = message;
      const waiting = gathering.get(group);
      const visible = group && shown.find((entry) => entry.message.group === group);
      const same = waiting || visible;
      if (same) {
        same.message = message;
        same.count += count;
        if (visible) {
          startTime(visible);
          publish();
        }
        return same.id;
      }
      const entry = {id: ++lastId, message, count, holds: new Set(), timer: undefined};
      if (!group) {
        show(entry);
        return entry.id;
      }
      gathering.set(group, entry);
      entry.timer = setTimeout(() => {
        gathering.delete(group);
        show(entry);
      }, gatherMillis);
      return entry.id;
    },

    /**
     * Runs the action of a visible message, which leaves.
     *
     * @param {number} id
     */
    act(id) {
      const entry = find(id);
      if (!entry?.message.action) return;
      remove(entry);
      entry.message.action();
    },

    /** @param {number} id also of a message that is not visible yet */
    dismiss(id) {
      const entry = find(id);
      if (entry) remove(entry);
      for (const [group, waiting] of gathering) {
        if (waiting.id !== id) continue;
        clearTimeout(waiting.timer);
        gathering.delete(group);
      }
    },

    /**
     * Keeps a message while the pointer or the focus is on it.
     *
     * @param {number} id
     * @param {Hold} by
     */
    hold(id, by) {
      const entry = find(id);
      if (!entry) return;
      entry.holds.add(by);
      clearTimeout(entry.timer);
    },

    /**
     * The pointer or the focus has left. When neither holds it, the time of the
     * message starts again.
     *
     * @param {number} id
     * @param {Hold} by
     */
    release(id, by) {
      const entry = find(id);
      if (entry?.holds.delete(by)) startTime(entry);
    },
  };
}
