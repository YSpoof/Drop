// The feed: the one object that a user interface talks to. It creates and
// connects the modules of the browser engine, turns what happens into events,
// takes commands, and repeats the state when an interface attaches.

import {createAlive} from "./alive.js";
import {createEngine} from "./engine.js";
import {createFeedFiles} from "./feedFiles.js";
import {createLink, newLinkId} from "./link.js";
import {filesOf, filesOfDrop} from "./pick.js";
import {release, releaseAll, saveByTap} from "./save.js";
import {createSession} from "./session.js";
import {connectSignaling} from "./signaling.js";
import {memoryLimit, openStore, randomId} from "./store.js";
import {clientKinds, roles, validCode} from "./wire.js";

// More than the server keeps of a name, and no name makes the hello too long.
const maxNameLength = 100;

const isString = (value) => typeof value === "string";
const isList = (value) => Array.isArray(value) && value.every(isString);

// The session events that are repeated, in this order.
const sessionTypes = ["sessionStarted", "server", "code", "linkState", "sessionEnded"];

// The states in which the last progress still says how much is transferred.
const movingStates = new Set(["sending", "sent", "pulled", "receiving", "interrupted"]);

const browserParts = {openStore, connectSignaling, createLink, createAlive, timers: globalThis, now: Date.now};

/**
 * @typedef {{type: string, [field: string]: any}} FeedMessage an event or a
 *   command of `session-feed`
 */

/**
 * @typedef {object} FeedConfig
 * @property {string} version the build of the page, for the signaling server
 * @property {string} defaultName what the peer sees while the user has stored no
 *   name
 * @property {string} [signalingUrl] /ws of the page without one
 * @property {string} [addressUrl] the service that answers with the public IPv4
 *   address
 * @property {Partial<typeof browserParts>} [parts] what a test replaces
 */

/**
 * @typedef {object} Feed
 * @property {(listener: (event: FeedMessage) => void) => () => void} subscribe
 *   sends the state from `reset` to `resetEnd`, and then each event. It returns
 *   the function that ends this
 * @property {(command: FeedMessage) => void} send carries out a command, at once
 *   unless a listener sends it while it handles an event. `save` has to be sent
 *   within the tap
 * @property {(files: ArrayLike<File>) => void} addFiles adds chosen files
 * @property {(dataTransfer: DataTransfer) => void} addDropped adds the files of a
 *   drop or a paste. It must be called within the event
 */

// Blocked storage of the site throws when it is only looked at.
function storageOf(name) {
  try {
    return globalThis[name];
  } catch {
    return null;
  }
}

function readKept(key) {
  try {
    return storageOf("localStorage").getItem(key);
  } catch {
    return null;
  }
}

function keep(key, value) {
  try {
    storageOf("localStorage").setItem(key, value);
  } catch {
    // It holds until the page is closed.
  }
}

const readSettings = () => ({autoDownload: readKept("autoDownload") === "true", name: readKept("deviceName") ?? ""});

function keptDeviceId() {
  const kept = readKept("deviceId");
  if (/^[0-9a-f]{32}$/.test(kept)) return kept;
  const drawn = randomId();
  keep("deviceId", drawn);
  return drawn;
}

async function sha256(data) {
  const digest = await crypto.subtle.digest("SHA-256", data);
  return Array.from(new Uint8Array(digest), (byte) => byte.toString(16).padStart(2, "0")).join("");
}

// What the browser lacks to run a session.
function missingParts() {
  const missing = [];
  if (!isSecureContext) missing.push("secureContext");
  if (!globalThis.RTCPeerConnection) missing.push("webRtc");
  if (!(Promise.withResolvers && Map.groupBy && String.prototype.toWellFormed)) missing.push("language");
  return missing;
}

/**
 * Starts the browser engine of a page, once.
 *
 * @param {FeedConfig} config
 * @returns {Feed}
 */
export function createFeed({
  version,
  defaultName,
  signalingUrl = `${location.origin.replace(/^http/, "ws")}/ws`,
  addressUrl,
  parts,
}) {
  const {openStore, connectSignaling, createLink, createAlive, timers, now} = {...browserParts, ...parts};
  const missing = missingParts();
  const deviceId = keptDeviceId();
  const settings = readSettings();

  const listeners = new Set();
  const jobs = []; // what was asked for and has to wait
  let isOpen = false; // the state is complete and can be sent
  let isDelivering = false;

  let items; // {first, state, progress, copy, order} by id: the last events of each
  let lastOrder = 0;
  const sessionEvents = new Map(); // the last one of each type
  let wasLinked = false; // a link was open since the last clear
  let wasStarted = false; // a session was started on this page

  let store, engine, session, files;

  const alive = createAlive({
    onReturned: () => session?.returned(),
    onHidden: () => {
      store?.checkpoint();
      session?.hidden();
    },
    onClose: () => session?.closed(),
  });

  // Events

  function deliver(events, receivers) {
    isDelivering = true;
    for (const event of events) {
      for (const listener of receivers) {
        try {
          listener(event);
        } catch (error) {
          reportError(error); // The engine is in the middle of its work.
        }
      }
    }
    isDelivering = false;
  }

  function publish(event) {
    record(event);
    if (isOpen) deliver([event], listeners);
  }

  function record(event) {
    const {type, id, state} = event;
    const item = items.get(id);
    switch (type) {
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
        if (state === "dismissed") items.delete(id);
        item.state = event;
        if (!movingStates.has(state)) item.progress = undefined;
        break;
      case "progress":
        // One that arrives in another state is passed on but not replayed.
        if (movingStates.has(item.state?.state)) item.progress = event;
        break;
      case "copyState":
        for (const one of event.ids) items.get(one).copy = {...event, ids: [one]};
        break;
      case "ownItemRemoved":
      case "offerRemoved":
        items.delete(id);
        break;
      default:
        if (type === "sessionStarted") sessionEvents.clear();
        if (sessionTypes.includes(type)) sessionEvents.set(type, event);
    }
  }

  function* snapshot() {
    yield {type: "reset"};
    const inMemory = store?.inMemory ?? true;
    yield {
      type: "browserInfo",
      storage: inMemory ? "memory" : "disk",
      ...(inMemory && {fileLimit: memoryLimit}),
      saveByTap: saveByTap(),
      missing: [...missing],
    };
    yield {type: "settings", ...settings};
    const saved = wasStarted ? null : session?.saved();
    if (saved) yield {type: "sessionSaved", ...saved};
    for (const type of sessionTypes) {
      const event = sessionEvents.get(type);
      if (event) yield type === "sessionStarted" && wasLinked ? {...event, linked: true} : event;
    }
    for (const {first, state, progress, copy} of [...items.values()].sort((a, b) => a.order - b.order)) {
      yield* [first, state, progress, copy].filter(Boolean);
    }
    yield {type: "resetEnd"};
  }

  function onEngineEvent(event) {
    if (event.type === "offersEnd") {
      files.offersEnd();
      return;
    }
    const {kind} = items.get(event.id)?.first ?? event;
    publish(event);
    if (kind === "file") files.apply(event);
  }

  function onSessionEvent(event) {
    const {type, state} = event;
    if (state === "connected" && type === "linkState") files.linkOpened(event.deviceId);
    if (type === "linkState") wasLinked ||= state === "connected" || state === "reconnecting";
    publish(event);
    if (type === "sessionEnded") files.sessionEnded();
  }

  function onCopies(ids, state, name) {
    const listed = ids.filter((id) => items.has(id));
    if (listed.length > 0) publish({type: "copyState", ids: listed, state, ...(name && {name})});
  }

  // The modules

  // Starts with empty lists and sends the state to every listener. What is asked
  // for in the meantime waits.
  async function begin() {
    isOpen = false;
    const own = new Map();
    items = own;
    sessionEvents.clear();
    wasLinked = false;
    files?.close();
    // Without these parts of the language no other module works.
    if (!store && !missing.includes("language")) {
      const onRemoved = (ids) => {
        release(ids);
        onCopies(ids, "gone");
      };
      store = await openStore({onRemoved, now, timers}).catch(() => undefined);
      if (!store) missing.push("storage");
    }
    if (store) {
      const unsaved = await store.listUnsaved().catch(() => []);
      files = createFeedFiles({
        store,
        timers,
        inSession: () => session.active,
        emit: publish,
        onCopies,
        onRunning: alive.transfers,
        onUndelivered: (count) => session.setOwnItems(count),
      });
      engine = createEngine({
        deviceId,
        autoDownload: settings.autoDownload,
        store,
        // An engine before the last clear can still end some work.
        emit: (event) => {
          if (own === items) onEngineEvent(event);
        },
        hash: sha256,
        random: (bytes) => crypto.getRandomValues(bytes),
        timers,
      });
      session = newSession();
      engine.addFinished(unsaved);
    }
    isOpen = true;
    deliver(snapshot(), listeners);
    if (jobs.length > 0) queueMicrotask(runNext);
  }

  function newSession() {
    return createSession({
      engine,
      connect: (config) => connectSignaling({...config, url: signalingUrl, addressUrl}),
      createLink(config) {
        const link = createLink(config);
        // The engine closes a link before it reports what this does to the items.
        const close = () => {
          files.linkClosed();
          link.close();
        };
        return Object.create(link, {close: {value: close}});
      },
      newLinkId,
      hello: () => ({
        kind: clientKinds.web,
        version,
        deviceId,
        name: (settings.name || defaultName).slice(0, maxNameLength).toWellFormed(),
      }),
      now,
      timers,
      storage: storageOf("sessionStorage"),
      emit: onSessionEvent,
    });
  }

  // Commands

  // Runs what the interface asks for, in its order. During an event it waits
  // until every listener has the event and the engine has done its work.
  function perform(job) {
    if (isOpen && !isDelivering && jobs.length === 0) {
      job();
      return;
    }
    jobs.push(job);
    if (isOpen && jobs.length === 1) queueMicrotask(runNext);
  }

  function runNext() {
    if (!isOpen || jobs.length === 0) return; // begin goes on after a clear
    const job = jobs.shift();
    if (jobs.length > 0) queueMicrotask(runNext);
    job();
  }

  function startSession(role, code) {
    if (missing.length > 0) return "unsupported";
    if (session.active) return "state";
    wasStarted = true;
    publish({type: "sessionStarted", role, ...(code && {code})});
    if (code) session.join(code);
    else session.host();
    return undefined;
  }

  function changeSetting(key, value, keptKey) {
    settings[key] = value;
    keep(keptKey, value);
    publish({type: "settings", ...settings});
  }

  // Another tab has stored a setting, which counts for the whole device.
  function takeSettings() {
    const {autoDownload, name} = settings;
    Object.assign(settings, readSettings());
    const isSwitched = settings.autoDownload !== autoDownload;
    if (!isSwitched && settings.name === name) return;
    publish({type: "settings", ...settings});
    if (isSwitched) engine?.setAutoDownload(settings.autoDownload);
  }

  // The checks of the fields, and what the command does. It returns the reason
  // when it is refused.
  const commands = {
    host: {run: () => startSession(roles.host)},
    join: {fields: {code: validCode}, run: ({code}) => startSession(roles.guest, code)},
    end: {run: () => session.end()},
    addText: {fields: {text: isString}, run: ({text}) => (engine.addText(text) === null ? "text" : undefined)},
    remove: {fields: {ids: isList}, run: ({ids}) => engine.remove(ids)},
    pull: {fields: {ids: isList}, run: ({ids}) => files.pull(() => engine.pull(ids))},
    stop: {fields: {ids: isList}, run: ({ids}) => engine.stop(ids)},
    dismiss: {
      fields: {ids: isList},
      run({ids}) {
        engine.dismiss(ids);
        release(ids);
      },
    },
    save: {
      fields: {ids: isList},
      run: ({ids}) => void files.save([...new Set(ids)].filter((id) => items.has(id))),
    },
    clear: {
      run() {
        if (session.active) return "state";
        releaseAll();
        void begin();
        return undefined;
      },
    },
    setAutoDownload: {
      fields: {on: (value) => typeof value === "boolean"},
      run({on}) {
        changeSetting("autoDownload", on, "autoDownload");
        engine?.setAutoDownload(on);
      },
    },
    setName: {
      fields: {name: isString},
      run: ({name}) => changeSetting("name", name.trim() && name, "deviceName"),
    },
  };

  function run(command) {
    const type = isString(command?.type) ? command.type : "";
    const reason = refusal(type, command) ?? commands[type].run(command);
    if (reason) publish({type: "commandFailed", command: type, reason});
  }

  function refusal(type, command) {
    if (!Object.hasOwn(commands, type)) return "invalid";
    const {fields = {}} = commands[type];
    if (!Object.entries(fields).every(([name, isValid]) => isValid(command[name]))) return "invalid";
    return engine || type.startsWith("set") ? undefined : "unsupported";
  }

  function add(picked) {
    for (const {files: chosen, problems} of picked) {
      const addedId = engine?.addFiles(chosen);
      if (!addedId) return;
      for (const path of problems) publish({type: "addedProblem", addedId, path, reason: "read"});
    }
  }

  // No key means that everything was deleted.
  addEventListener("storage", ({key}) => {
    if ([null, "autoDownload", "deviceName"].includes(key)) perform(takeSettings);
  });
  void begin();

  return {
    subscribe(listener) {
      let isOver = false;
      const receive = (event) => {
        if (!isOver) listener(event);
      };
      perform(() => {
        if (isOver) return;
        listeners.add(receive);
        deliver(snapshot(), [receive]);
      });
      return () => {
        isOver = true;
        listeners.delete(receive);
      };
    },

    send: (command) => perform(() => run(command)),

    addFiles(chosen) {
      // The list of an input is emptied with it.
      const picked = filesOf(chosen);
      perform(() => add(picked));
    },

    async addDropped(dataTransfer) {
      const own = items;
      const picked = await filesOfDrop(dataTransfer);
      // Files from before a clear must not reach the next device.
      if (own === items) perform(() => add(picked));
    },
  };
}
