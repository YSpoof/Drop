// The feed, the store and the host of the page inside the desktop app, over one
// WebSocket to the app. They have the shape of those in a browser: feed.js,
// store.js and the host of web.js.

/** @typedef {{type: string, [field: string]: any}} FeedMessage */
/** @typedef {import("./store.js").Values} Values */

const retryMillis = 1000;
// How long the app may take to answer an attempt.
const attemptMillis = 1000;
const lostMillis = 3000;
const endedMillis = 60_000;
// The most objects of one batch.
const batchSize = 500;

// The session events that are repeated, in this order.
const sessionTypes = ["sessionStarted", "server", "code", "linkState", "sessionEnded"];
// The states in which the last progress still says how much is transferred.
const movingStates = new Set(["sending", "sent", "pulled", "receiving", "interrupted"]);
// What only the store uses.
const storeTypes = new Set(["pageValues", "stats", "reminder"]);
const noTotals = {uploadFiles: 0, uploadBytes: 0, downloadFiles: 0, downloadBytes: 0};

const browserParts = {
  WebSocket: globalThis.WebSocket,
  Notification: globalThis.Notification,
  focus: () => window.focus(),
  timers: globalThis,
  now: () => performance.now(),
};

function call(listener, value) {
  try {
    listener(value);
  } catch (error) {
    reportError(error); // The others still get the value.
  }
}

// The last events of the app, to repeat them to a listener that comes later.
function createRecord() {
  const last = new Map(); // by type
  const folders = new Map(); // by addedId
  const items = new Map(); // {first, state, progress, order} by id
  let lastOrder = 0;
  let wasLinked = false;

  function add(event) {
    const {type, id, state} = event;
    const item = items.get(id);
    switch (type) {
      case "reset":
        for (const map of [last, folders, items]) map.clear();
        wasLinked = false;
        break;
      case "desktopFolder":
        if (event.removed) folders.delete(event.addedId);
        else folders.set(event.addedId, event);
        break;
      case "ownItem":
      case "offerReceived": {
        // Later there is no item that it replaces.
        const {replaces, ...first} = event;
        items.set(id, {first, order: items.get(replaces)?.order ?? ++lastOrder});
        items.delete(replaces);
        break;
      }
      case "ownState":
      case "receivedState":
        if (!item) break;
        if (state === "dismissed") items.delete(id);
        item.state = event;
        if (!movingStates.has(state)) item.progress = undefined;
        break;
      case "progress":
        if (item) item.progress = event;
        break;
      case "ownItemRemoved":
      case "offerRemoved":
        items.delete(id);
        break;
      case "sessionStarted":
        for (const each of sessionTypes) last.delete(each);
        wasLinked ||= event.linked === true;
        last.set(type, event);
        break;
      case "linkState":
        wasLinked ||= state === "connected" || state === "reconnecting";
        last.set(type, event);
        break;
      default:
        last.set(type, event);
    }
  }

  function* events() {
    yield {type: "reset"};
    for (const type of ["desktopInfo", "settings", ...sessionTypes]) {
      const event = last.get(type);
      if (event) yield type === "sessionStarted" && wasLinked ? {...event, linked: true} : event;
    }
    yield* folders.values();
    for (const {first, state, progress} of [...items.values()].sort((a, b) => a.order - b.order)) {
      yield* [first, state, progress].filter(Boolean);
    }
    yield {type: "resetEnd"};
  }

  return {add, events};
}

/**
 * Connects the page with the desktop app.
 *
 * Listeners get the events of the app, from `reset` to `resetEnd` in one piece,
 * and a later listener the same state again. `pageValues`, `stats` and
 * `reminder` go to the store only. `dropResult` also has `names`, those of the
 * refused objects. Two events come from here: `connectionLost` after 3 seconds
 * without the app, which the next `reset` ends, and `appEnded` after 60 seconds.
 *
 * `appEnded`, `detached` and `quitting` are final: nothing connects again.
 * Commands wait for the app during a short interruption. From one of these four
 * events on they fail with `commandFailed` and reason `system`, also those that
 * wait. So does a drop whose answer was lost with the connection.
 *
 * @param {object} [config]
 * @param {string} [config.url] the WebSocket of the app, /feed of the page without one
 * @param {Partial<typeof browserParts>} [config.parts] what a test replaces
 * @returns {{
 *   feed: import("../js/feed.js").Feed,
 *   store: ReturnType<typeof import("./store.js").createStore>,
 *   host: {
 *     pickFiles: () => void, pickFolder: () => void, openLink: (url: string) => void,
 *     shareLink: (code: string) => string, defaultName: () => string,
 *     notify: (title: string, options?: NotificationOptions) => Promise<boolean>, newerBuild: () => void,
 *   },
 * }} store and host know nothing before the first `resetEnd`
 */
export function createDesktopFeed({url = `${location.origin.replace(/^http/, "ws")}/feed`, parts} = {}) {
  const {WebSocket, Notification, focus, timers, now} = {...browserParts, ...parts};
  const listeners = new Set();
  const storeListeners = new Set();
  const record = createRecord();
  const jobs = []; // what waits until every listener has the event before it

  let socket;
  let snapshot; // the events since a reset, until its resetEnd
  let isLive = false; // the app has sent its state on this connection
  let hasState = false; // the app has sent its state once
  let isOver = false;
  let notice; // the event that says why the app is away
  let lostAt = now();
  let held = []; // commands that wait for the end of a short interruption

  let info = {window: "", computerName: "", siteOrigin: ""};
  let stored = {}; // the page values, as texts
  let totals = noTotals;
  let isReminderDue = false;

  // The app reads the paths of the dropped objects here.
  const batches = globalThis.dropBatches = new Map();
  const unanswered = new Set(); // the batches that the app was told about
  // The app can still have a batch of an earlier load of the page to read.
  let lastBatch = Date.now();

  // Events

  function perform(job) {
    if (jobs.push(job) > 1) return;
    while (jobs.length > 0) {
      call(jobs[0]);
      jobs.shift();
    }
  }

  function deliver(event) {
    for (const listener of listeners) call(listener, event);
  }

  function receive(event) {
    const {type} = event;
    if (type === "detached" || type === "quitting") {
      finish(event);
    } else if (type === "reset") {
      snapshot = [event];
    } else if (snapshot) {
      snapshot.push(event);
      if (type === "resetEnd") takeSnapshot();
    } else {
      take([event]);
    }
  }

  function takeSnapshot() {
    // After a clear they can be older than what this page has changed since.
    const isOld = ({type}) => isLive && (type === "pageValues" || type === "reminder");
    const events = snapshot.filter((event) => !isOld(event));
    if (!isLive) isReminderDue = false;
    snapshot = lostAt = notice = undefined;
    isLive = hasState = true;
    take(events);
    const waiting = held;
    held = [];
    for (const command of waiting) call(run, command);
  }

  function take(events) {
    for (const event of events) {
      learn(event);
      record.add(event);
    }
    held.forEach(foresee);
    if (events.some(({type}) => type === "desktopInfo" || storeTypes.has(type))) publishValues();
    for (const event of events) {
      if (!storeTypes.has(event.type)) deliver(event.type === "dropResult" ? answerBatch(event) : event);
    }
  }

  function learn(event) {
    switch (event.type) {
      case "desktopInfo":
        info = event;
        break;
      case "pageValues":
        stored = {...event.values};
        break;
      case "stats":
        totals = event;
        break;
      case "reminder":
        isReminderDue = true;
        break;
    }
  }

  // The connection

  function connect() {
    const own = new WebSocket(url);
    socket = own;
    // An app that hangs says nothing. A long state may take its time.
    const limit = timers.setTimeout(() => own.close(), attemptMillis);
    own.onmessage = ({data}) => {
      timers.clearTimeout(limit);
      const event = JSON.parse(data);
      perform(() => {
        if (!isOver) receive(event);
      });
    };
    own.onclose = () => {
      timers.clearTimeout(limit);
      perform(lose);
    };
  }

  function lose() {
    if (isOver) return;
    isLive = false;
    snapshot = undefined;
    lostAt ??= now();
    failBatches();
    // Only a failed attempt decides: timers of a hidden page can be late.
    const away = now() - lostAt;
    if (away >= endedMillis) {
      finish({type: "appEnded"});
      return;
    }
    if (away >= lostMillis && !notice) giveUpWaiting({type: "connectionLost"});
    timers.setTimeout(connect, retryMillis);
  }

  function finish(event) {
    isOver = true;
    isLive = false;
    socket.close();
    giveUpWaiting(event);
  }

  function giveUpWaiting(event) {
    notice = event;
    deliver(event);
    failBatches();
    held.forEach(fail);
    held = [];
  }

  // Commands

  function run(command) {
    if (typeof command?.type !== "string") {
      deliver({type: "commandFailed", command: "", reason: "invalid"});
    } else if (notice) {
      fail(command);
    } else if (isLive && socket.readyState === 1) {
      if (command.type === "dropped") unanswered.add(command.batch);
      socket.send(JSON.stringify(command));
    } else {
      held.push(command);
    }
  }

  function fail({type, batch}) {
    batches.delete(batch);
    deliver({type: "commandFailed", command: type, reason: "system"});
  }

  const send = (command) => perform(() => run(command));

  // Dropped objects

  function addObjects(files) {
    const objects = Array.from(files ?? []);
    for (let start = 0; start < objects.length; start += batchSize) {
      const batch = ++lastBatch;
      const some = objects.slice(start, start + batchSize);
      batches.set(batch, some);
      send({type: "dropped", batch, count: some.length});
    }
  }

  function answerBatch(event) {
    const {batch, refused} = event;
    const objects = batches.get(batch) ?? [];
    batches.delete(batch);
    unanswered.delete(batch);
    return {...event, names: refused.map((position) => objects[position]?.name ?? "")};
  }

  // The app may have added them, so nothing is sent a second time.
  function failBatches() {
    for (const batch of unanswered) fail({type: "dropped", batch});
    unanswered.clear();
  }

  // The store

  /** @returns {Values} */
  function values() {
    return {
      setupDone: stored.setupDone === "true",
      visits: 0,
      donationAnchor: 0,
      // The app's own window never has to ask, so there it is on by default.
      notify: stored.notify ? stored.notify === "true" : info.window === "app",
      notifyOffered: stored.notifyOffered === "true",
      developer: stored.developer === "true",
      sentFiles: totals.uploadFiles,
      sentBytes: totals.uploadBytes,
      receivedFiles: totals.downloadFiles,
      receivedBytes: totals.downloadBytes,
    };
  }

  function publishValues() {
    for (const listener of storeListeners) call(listener, values());
  }

  // What a command of the store changes, before the app has it.
  function foresee({type, key, value}) {
    if (type === "setPageValue") stored[key] = value;
    if (type === "resetStats") totals = noTotals;
    if (type === "closeReminder") isReminderDue = false;
  }

  function change(...commands) {
    commands.forEach(foresee);
    publishValues();
    commands.forEach(send);
  }

  connect();

  return {
    feed: {
      subscribe(listener) {
        let hasLeft = false;
        const receiver = (event) => {
          if (!hasLeft) listener(event);
        };
        perform(() => {
          if (hasLeft) return;
          listeners.add(receiver);
          const events = hasState ? [...record.events()] : [];
          if (notice) events.push(notice);
          for (const event of events) call(receiver, event);
        });
        return () => {
          hasLeft = true;
          listeners.delete(receiver);
        };
      },
      send,
      // Files without a path, such as a picture of the clipboard, are refused by the app.
      addFiles: addObjects,
      addDropped: ({files}) => addObjects(files),
    },

    store: {
      values,
      firstRunDue: () => hasState && !values().setupDone,
      donationDue: () => isReminderDue,
      subscribe(listener) {
        storeListeners.add(listener);
        return () => storeListeners.delete(listener);
      },
      save(changed) {
        const before = values();
        const names = Object.keys(changed).filter((name) => changed[name] !== before[name]);
        change(...names.map((key) => ({type: "setPageValue", key, value: String(changed[key])})));
      },
      countFiles() {}, // The app counts.
      resetStats: () => change({type: "resetStats"}),
      closeDonation: () => change({type: "closeReminder"}),
    },

    host: {
      pickFiles: () => send({type: "pickFiles"}),
      pickFolder: () => send({type: "pickFolder"}),
      openLink: (url) => send({type: "openLink", url}),
      shareLink: (code) => `${info.siteOrigin}/?c=${code}`,
      defaultName: () => info.computerName,
      async notify(title, options) {
        if (Notification?.permission !== "granted") return false;
        const notification = new Notification(title, {tag: "transfersEnded", ...options});
        notification.onclick = () => {
          notification.close();
          focus(); // The app cannot raise a tab of the default browser.
          send({type: "raise"});
        };
        return true;
      },
      newerBuild() {},
    },
  };
}
