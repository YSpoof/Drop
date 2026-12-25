// Connects the feed, the store and the host of a page with the shell, the trays
// and the tools for adding.

import {createAdd} from "./add.js";
import {createDeveloperMode} from "./developer.js";
import {fill, plural} from "./format.js";
import {createPublisher} from "./publisher.js";
import {createSessionState} from "./sessionState.js";
import {addShared} from "./shared.js";
import {createShell} from "./shell.js";
import {createTextSender} from "./textSender.js";
import {createToasts} from "./toasts.js";
import {createTransferNotices} from "./transferNotices.js";
import {createTrayView} from "./trayView.js";
import {createWayHome} from "./wayHome.js";

/**
 * What a page does differently in a browser and in the window of the desktop app.
 *
 * @typedef {object} Host
 * @property {() => void} pickFiles called within the click, as is pickFolder
 * @property {() => void} pickFolder
 * @property {(address: string) => void} openLink
 * @property {(code: string) => string} shareLink empty when there is none
 * @property {() => string} defaultName of this device
 * @property {(title: string, options?: NotificationOptions) => Promise<boolean>} notify
 * @property {() => void} newerBuild the server has another build than the page
 * @property {boolean} [phone] a phone or a tablet
 * @property {ReturnType<typeof import("./install.js").createInstall> & {onChange: () => void}} [install]
 *   absent where the page cannot be installed. `start` sets its onChange
 */

const sides = ["own", "received"];
// How long the start waits for the feed to list the shared files.
const listMillis = 5000;
let isStarted = false;

/**
 * Before this moment no event reaches the shell. templstack tells it once,
 * perhaps before this module has loaded.
 */
export async function shellReady() {
  if (document.documentElement.dataset.templstack === "ready") return;
  const {promise, resolve} = Promise.withResolvers();
  document.addEventListener("templstack:ready", resolve, {once: true});
  await promise;
}

// Reads what the address asks for, and removes it.
function takeAddress() {
  const query = new URLSearchParams(location.search);
  if (location.search) history.replaceState(history.state, "", location.pathname);
  const code = query.get("c") ?? "";
  return {code: /^[0-9]{4}$/.test(code) ? code : "", shared: query.get("shared")};
}

/**
 * Starts the interface, once for a page: a second start fails. The promise is fulfilled when the page
 * listens to the feed and its address holds no code any more.
 *
 * @param {object} config
 * @param {Pick<import("../js/feed.js").Feed, "subscribe" | "send" | "addFiles" | "addDropped">} config.feed
 * @param {ReturnType<typeof import("./store.js").createStore>} config.store
 * @param {Host} config.host
 * @param {{now: () => number, timers: import("../js/batch.js").Timers}} [config.clock] for a test
 * @returns {Promise<{isActive: () => boolean, toasts: ReturnType<typeof createToasts>,
 *   model: ReturnType<typeof createTrayView>["model"]}>} whether the user can add items now, for the
 *   dialogs of the host, which can outlive a session, and the messages and items for the parts that
 *   only the desktop app has
 */
export async function start({feed, store, host, clock}) {
  if (isStarted) throw new Error("alreadyStarted");
  isStarted = true;
  await shellReady();
  const address = takeAddress();
  const {trays: trayTexts, add: addTexts, shell: texts} = Object.fromEntries(
    Object.entries(document.getElementById("texts").dataset).map(([name, json]) => [name, JSON.parse(json)]),
  );
  const {now, timers} = clock ?? {now: Date.now, timers: globalThis};

  let begun = false;
  // How many added files the feed has listed or named as a problem.
  let listed = 0;
  let onListed = () => {};
  let replaying = false;
  let saved;
  // The code that a waiting host showed last.
  let hostCode = "";
  // Whether the server has another build than the page.
  let isOutdated = false;

  const shell = createShell({
    host: () => connect({type: "host"}),
    join: (code) => connect({type: "join", code}),
    retry: () => connect({type: "join", code: session.session.code}),
    leave() {
      view.model.flush();
      wayHome.start();
    },
    typed: () => session.clearProblem(),
    sendText: (text) => textSender.send(text),
    saveSettings,
    resetStats: () => store.resetStats(),
    donationClosed: () => store.closeDonation(),
    saveAll: () => view.model.act("received", "", "save"),
    discardAll(which) {
      view.model.act(which === "toSend" ? "own" : "received", "", "remove");
      view.model.flush();
    },
    toastAction,
    toastHold: ({id, by, held}) => (held ? toasts.hold(id, by) : toasts.release(id, by)),
    notice,
    install: () => host.install?.prompt(),
    reload: () => location.reload(),
    logo: () => developer.tap(),
  });
  const developer = createDeveloperMode({
    store, now, onSwitch: (isOn) => notice(isOn ? "developerOn" : "developerOff"),
  });
  const publisher = createPublisher({
    shell, store, host, timers, session: () => session.session, model: () => view.model,
  });
  const {known} = publisher;
  const session = createSessionState({now, timers, onChange: publisher.session});
  const wayHome = createWayHome({session, send, onArrive});
  const toasts = createToasts({timers, onChange: shell.toasts});
  const notices = createTransferNotices({store, host, toasts, texts, onPermission: publisher.store});
  const view = createTrayView({
    trays: document.getElementById("trays"),
    texts: trayTexts,
    send,
    toasts,
    add: (kind) => adder.add(kind),
    onFinished: (side, bytes) => store.countFile(side === "own", bytes),
    onChange: publisher.itemsChanged,
    ...clock,
  });
  const openText = (text, pasteThere = false) => shell.sheet({name: "text", text, pasteThere});
  const textSender = createTextSender({send, openText, onRefused: () => notice("textNotSent")});
  const adder = createAdd({
    root: document.getElementById("addTools"),
    texts: addTexts,
    feed,
    host,
    // The home screen itself says what is ready to send.
    toasts: {add: (message) => (message.group === "added" && !isActive() ? undefined : toasts.add(message))},
    isActive,
    peerName: publisher.peerName,
    openText,
  });

  function send(command) {
    developer.log("command", command);
    feed.send(command);
  }

  function isActive() {
    return ["waiting", "transfer"].includes(session.session.screen);
  }

  const totalsOf = (side) => view.model.row(side, "").totals;
  const itemsOf = (side) => totalsOf(side).files + totalsOf(side).texts;

  // From the shell

  function connect(command) {
    const {ready, retryAfter} = session.session;
    if (ready && !known.starting && (command.type === "host" || retryAfter === 0)) begin(command);
  }

  // The feed of the desktop app answers late, and a second command would be refused.
  function begin(command) {
    if (known.connecting) return;
    known.connecting = true;
    send(command);
    publisher.session();
  }

  function endConnecting() {
    if (!known.connecting) return;
    known.connecting = false;
    publisher.session();
  }

  // At the end of the way home the page of another build may replace this one, but
  // not while the home screen shows something that would be gone.
  function onArrive() {
    const {screen, retryAfter} = session.session;
    const isEmpty = sides.every((side) => itemsOf(side) === 0);
    if (isOutdated && screen === "home" && retryAfter === 0 && isEmpty) host.newerBuild();
  }

  // The button of the message goes, and the focus with it. It moves to the tray
  // where a row came back, or to the heading.
  function toastAction(id) {
    const before = sides.map(itemsOf);
    toasts.act(id);
    const side = sides.find((each, i) => itemsOf(each) > before[i]);
    if (side) view.show(side);
    const next = side ? `[data-tray=${side}]` : "h1, dialog:modal [id$=Title]";
    Array.from(document.querySelectorAll(next)).findLast((element) => element.checkVisibility())
      ?.focus({preventScroll: true});
  }

  function notice(name) {
    toasts.add(texts.notices[name]);
  }

  function saveSettings({name, autoDownload, notify, setupDone}) {
    store.save({setupDone});
    if (notify) notices.turnOn();
    else store.save({notify});
    send({type: "setName", name});
    send({type: "setAutoDownload", on: autoDownload});
  }

  // From the feed

  function note(event) {
    switch (event.type) {
      case "reset":
        replaying = true;
        break;
      case "resetEnd":
        replaying = false;
        known.connecting = false; // The command can be lost with the connection to the engine.
        break;
      case "browserInfo":
        known.missing = event.missing;
        publisher.browser();
        break;
      case "settings":
        Object.assign(known, {name: event.name, autoDownload: event.autoDownload});
        publisher.store();
        break;
      case "sessionSaved":
        saved = event;
        break;
      case "server":
        if (event.version) isOutdated = event.version !== document.documentElement.dataset.build;
        break;
      case "code":
        if (hostCode && hostCode !== event.code && !replaying && session.session.screen === "waiting") {
          toasts.add({text: fill(texts.newCode, {code: event.code})});
        }
        hostCode = event.code;
        break;
      case "sessionStarted":
        known.connecting = false; // The change of the screen publishes it.
        if (!replaying) notices.sessionStarted();
        break;
      case "commandFailed":
        if (["host", "join"].includes(event.command)) endConnecting();
        break;
      case "sessionEnded":
        hostCode = "";
        break;
      case "transfersEnded":
        notices.transfersEnded(event);
        break;
      case "ownItem":
        // The user sees what was added. A changed file only takes its old place.
        if (!replaying && !event.replaces) view.show("own");
        break;
    }
  }

  const failedFiles = () => sides.reduce((sum, side) => sum + totalsOf(side).failed, 0);

  // Says how many files failed. The end of a session gives its own reason.
  function applyToTrays(event) {
    const before = failedFiles();
    view.apply(event);
    const count = failedFiles() - before;
    if (count <= 0 || replaying || event.reason === "sessionEnded") return;
    toasts.add({kind: "error", group: "failed", count, text: (sum) => plural(sum, texts.filesFailed)});
  }

  function receive(event) {
    developer.log("event", event);
    applyToTrays(event); // Before the end of a replay is noted, so that no old failure is told.
    note(event);
    noteAdded(event);
    if (!replaying && sides.some((side) => totalsOf(side).running > 0)) notices.transferRuns();
    adder.apply(event);
    textSender.apply(event);
    wayHome.apply(event);
    if (event.type !== "resetEnd") return;
    publisher.session();
    publisher.browser(); // Some feeds know the name of the device only now.
    if (begun) return;
    begun = true;
    startFirst();
  }

  function noteAdded({type}) {
    if (replaying || !["ownItem", "addedProblem"].includes(type)) return;
    listed++;
    onListed();
  }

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

  // The first session, from the address or from before a reload.
  async function startFirst() {
    if (known.missing.length > 0) return; // Nobody can connect, so the page stays as it is.
    const count = await addShared(feed.addFiles).catch(() => 0);
    await untilListed(count);
    if (address.shared === "failed" || (address.shared === "1" && count === 0)) notice("shareFailed");
    // As an error, it stays longer.
    if (saved?.ownItems > 0) toasts.add({kind: "error", text: plural(saved.ownItems, texts.chooseAgain)});
    const code = address.code || saved?.code;
    if (saved?.role === "host" && saved.code === code) {
      hostCode = code;
      begin({type: "host"});
    } else if (code) {
      begin({type: "join", code});
    }
    known.starting = false;
    publisher.session();
  }

  if (host.install) host.install.onChange = publisher.browser;
  store.subscribe(publisher.store);
  publisher.browser();
  publisher.store();
  feed.subscribe(receive);
  document.documentElement.dataset.drop = "started";
  return {isActive, toasts, model: view.model};
}
