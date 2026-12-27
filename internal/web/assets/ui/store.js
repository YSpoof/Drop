// The values of the interface that stay in the browser, as one JSON value in
// localStorage: what the first run and the settings chose, the statistics, and
// the visits that decide about the donation reminder.

/**
 * @typedef {object} Values
 * @property {boolean} setupDone the first run is over
 * @property {number} visits loads of the page
 * @property {number} donationAnchor the visit at which the reminder was last closed
 * @property {boolean} notify
 * @property {boolean} notifyOffered the message that offers notifications was shown
 * @property {boolean} developer
 * @property {number} sentFiles
 * @property {number} sentBytes
 * @property {number} receivedFiles
 * @property {number} receivedBytes
 */

const key = "interface";
// Raised when a member changes its meaning. A new member does not need it.
const version = 1;
const reminderInterval = 25;
const noTotals = {sentFiles: 0, sentBytes: 0, receivedFiles: 0, receivedBytes: 0};
/** @type {Values} */
const defaults = {
  setupDone: false,
  visits: 0,
  donationAnchor: 0,
  notify: false,
  notifyOffered: false,
  developer: false,
  ...noTotals,
};

// The stored object, or an empty one when there is none.
function parse(text) {
  try {
    const value = JSON.parse(text);
    return typeof value !== "object" || Array.isArray(value) ? {} : {...value};
  } catch {
    return {};
  }
}

// A number is a count: whole, not negative and exact.
const isCount = (value) => Number.isSafeInteger(value) && value >= 0;

// Members of another type than their default, and numbers that are no count, get
// the default. Unknown members stay.
function valuesOf(stored) {
  const values = {...defaults, ...stored};
  for (const [name, fallback] of Object.entries(defaults)) {
    const sane = typeof fallback === "number" ? isCount(values[name]) : typeof values[name] === typeof fallback;
    if (!sane) values[name] = fallback;
  }
  return values;
}

/**
 * The store of a page, which counts its load as one visit. When the storage is
 * refused, or holds the value of a newer version, which stays as it is, the
 * values live until the page is closed, and neither first run nor reminder is
 * due.
 *
 * @param {object} [config]
 * @param {Pick<Storage, "getItem" | "setItem">} [config.storage] localStorage without one
 * @param {EventTarget} [config.events] gets the storage events of other tabs
 */
export function createStore({storage, events = window} = {}) {
  /** @type {Set<(values: Values) => void>} */
  const listeners = new Set();
  let values = {...defaults};
  let usable = true;
  // Blocked storage of a site throws when it is only looked at.
  const area = () => storage ?? localStorage;

  function read() {
    if (!usable) return;
    try {
      const {version: of, ...stored} = parse(area().getItem(key));
      if (of > version) usable = false;
      else values = valuesOf(stored);
    } catch {
      usable = false;
    }
  }

  function publish() {
    for (const listener of listeners) listener({...values});
  }

  // Another tab can have changed the value, so it is read first. The browser
  // brings such a change a moment later, and not during a task of this tab. A
  // write until then replaces the whole value, and drops everything that the
  // other tab changed since this one last saw it: counts, setupDone, notify.
  function change(changes) {
    read();
    Object.assign(values, changes(values));
    if (usable) {
      try {
        area().setItem(key, JSON.stringify({...values, version}));
      } catch {
        usable = false;
      }
    }
    publish();
  }

  events.addEventListener("storage", (event) => {
    // A null key means that the whole storage was cleared.
    if (event.key !== key && event.key !== null) return;
    // A newer version that this tab has already written over is not read below.
    if (parse(event.newValue).version > version) usable = false;
    read();
    publish();
  });
  change(({visits}) => ({visits: visits + 1}));

  return {
    /** @returns {Values} a copy */
    values: () => ({...values}),
    firstRunDue: () => usable && !values.setupDone,
    donationDue: () => usable && values.visits - values.donationAnchor >= reminderInterval,
    /**
     * @param {(values: Values) => void} listener runs after each change, also one of another tab
     * @returns {() => void} removes it
     */
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    /** @param {Partial<Pick<Values, "setupDone" | "notify" | "notifyOffered" | "developer">>} changed */
    save: (changed) => change(() => changed),
    /**
     * @param {boolean} own the files were sent from here
     * @param {number} bytes of all of them
     * @param {number} [count]
     */
    countFiles(own, bytes, count = 1) {
      const [files, size] = own ? ["sentFiles", "sentBytes"] : ["receivedFiles", "receivedBytes"];
      change((before) => ({[files]: before[files] + count, [size]: before[size] + bytes}));
    },
    resetStats: () => change(() => noTotals),
    closeDonation: () => change(({visits}) => ({donationAnchor: visits})),
  };
}
