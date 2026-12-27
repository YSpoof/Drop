// What the page says around transfers: the hint on a phone and the offer of a
// notification when they start, and the notification when they have ended.

import {plural} from "./format.js";

const permission = () => globalThis.Notification?.permission;

// Only the desktop app sends its state to the shell. It is heard from the import
// on, because the first one is sent before the page is started.
let isAppWindow = false;
addEventListener("drop:desktop", ({detail}) => { isAppWindow = detail.Window === "app"; });

// A browser does not always learn that its window was minimized or covered, and
// the page stays visible then. So in its own window the desktop app also asks
// whether that window is the active one.
const isUnseen = () => document.hidden || (isAppWindow && !document.hasFocus());

/**
 * @param {object} config
 * @param {ReturnType<typeof import("./store.js").createStore>} config.store
 * @param {import("./start.js").Host} config.host
 * @param {Pick<ReturnType<typeof import("./toasts.js").createToasts>, "add">} config.toasts
 * @param {object} config.texts `ShellTexts` of the catalog
 * @param {() => void} config.onPermission the user changed the permission in the browser
 */
export function createTransferNotices({store, host, toasts, texts, onPermission}) {
  const {notices, keepOpen, notifyOffer, finished} = texts;
  let hasStarted = false;

  // Asks the browser within the click. Without a permission the setting is off,
  // also when the user closed the question, which blocks nothing.
  async function turnOn() {
    let answer = permission();
    if (answer === "default") answer = await Notification.requestPermission();
    const isAllowed = answer === "granted";
    store.save({notify: isAllowed});
    if (answer === "denied") toasts.add(notices.notifyBlocked);
    return isAllowed;
  }

  function offerNotification() {
    const {notify, notifyOffered} = store.values();
    if (notify || notifyOffered || permission() !== "default") return;
    store.save({notifyOffered: true});
    toasts.add({
      ...notifyOffer,
      async action() {
        if (await turnOn()) toasts.add(notices.notifyOn);
      },
    });
  }

  navigator.permissions?.query({name: "notifications"})
    .then((status) => status.addEventListener("change", onPermission), () => {}); // Some browsers do not know the name.

  return {
    turnOn,

    /** The next transfer is the first one of a session. */
    sessionStarted() {
      hasStarted = false;
    },

    /** A transfer is running. */
    transferRuns() {
      if (hasStarted) return;
      hasStarted = true;
      // With an action the message stays longer.
      if (host.phone) toasts.add({...keepOpen, action() {}});
      offerNotification();
    },

    /** @param {import("./sessionState.js").TransfersEndedEvent} event */
    transfersEnded({received, delivered, failed}) {
      const parts = [[received, finished.received], [delivered, finished.delivered], [failed, finished.failed]]
        .filter(([count]) => count > 0)
        .map(([count, words]) => plural(count, words));
      if (!isUnseen() || !store.values().notify || parts.length === 0) return;
      host.notify(finished.title, {body: parts.join(" ")});
    },
  };
}
