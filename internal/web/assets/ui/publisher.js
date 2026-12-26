// What the shell shows, from the session, the items, the stored values and the
// host of the page.

import {size} from "./format.js";

const countsMillis = 250;
// What text.Clean removes from a name of another device.
const unsafe = /[\p{Cc}\p{Bidi_Control}\u2028\u2029]/gu;

/**
 * What the start of the page knows beside the session. It changes these fields,
 * and publishes then.
 *
 * @typedef {object} Known
 * @property {boolean} starting the address or a saved session had no turn yet, before which the user
 *   cannot connect
 * @property {boolean} connecting the feed has not yet answered the command that starts a session
 * @property {string[]} missing what the browser lacks
 * @property {string} name the stored name of the device, as the feed told it
 * @property {boolean} autoDownload
 */

/**
 * @param {object} config
 * @param {ReturnType<typeof import("./shell.js").createShell>} config.shell
 * @param {() => import("./sessionState.js").Session} config.session
 * @param {() => ReturnType<typeof import("./trayModel.js").createTrayModel>} config.model
 * @param {ReturnType<typeof import("./store.js").createStore>} config.store
 * @param {import("./start.js").Host} config.host
 * @param {import("../js/batch.js").Timers} config.timers
 */
export function createPublisher({shell, session, model, store, host, timers}) {
  /** @type {Known} */
  const known = {starting: true, connecting: false, missing: [], name: "", autoDownload: false};
  let countsTimer;
  // Whether the shell knows of a transfer that has not ended.
  let hasUnfinished = false;
  let isLooking = false;

  const peerName = () => session().peer.replace(unsafe, "");

  const totalsOf = (side) => model().row(side, "").totals;
  const unfinishedOf = ({running, waiting}) => running + waiting;
  const countUnfinished = () => unfinishedOf(totalsOf("own")) + unfinishedOf(totalsOf("received"));

  function publishCounts() {
    timers.clearTimeout(countsTimer);
    countsTimer = undefined;
    const own = totalsOf("own");
    const received = totalsOf("received");
    const unfinished = countUnfinished();
    hasUnfinished = unfinished > 0;
    shell.counts({
      toSend: own.offered + own.texts,
      toSendTexts: own.texts,
      unfinished,
      unsaved: received.unsaved,
    });
  }

  return {
    known,
    /** The name of the other device, safe to show. */
    peerName,

    session() {
      // An idle home screen opens a sheet, and has to know first what waits there.
      if (countsTimer !== undefined) publishCounts();
      const facts = session();
      const {ready, role, code} = facts;
      const {starting, connecting, missing} = known;
      shell.session({
        ...facts,
        ready: ready && !starting && !connecting && missing.length === 0,
        peer: peerName(),
        shareLink: role === "host" && code ? host.shareLink(code) : "",
      });
    },

    /**
     * The numbers of the items may have changed. They are read a moment later, but that the last
     * transfer ended or a first one began is told as soon as the model has done its work: whether
     * the page asks before it leaves a session depends on it.
     */
    itemsChanged() {
      countsTimer ??= timers.setTimeout(publishCounts, countsMillis);
      if (isLooking) return;
      isLooking = true;
      queueMicrotask(() => {
        isLooking = false;
        if (countUnfinished() > 0 !== hasUnfinished) publishCounts();
      });
    },

    store() {
      const {notify, developer, sentFiles, sentBytes, receivedFiles, receivedBytes} = store.values();
      const permission = globalThis.Notification?.permission;
      shell.settings({
        name: known.name,
        autoDownload: known.autoDownload,
        notify: notify && permission === "granted",
        notifyBlocked: permission === "denied",
        setupDone: !store.firstRunDue(),
        donationDue: store.donationDue(),
        developer,
      });
      shell.stats({sentFiles, sentSize: size(sentBytes), receivedFiles, receivedSize: size(receivedBytes)});
    },

    browser() {
      const {install} = host;
      shell.browser({
        missing: known.missing,
        defaultName: host.defaultName(),
        installWay: install?.way() ?? "",
        installed: install?.installed() ?? false,
        phone: host.phone ?? false,
        canNotify: "Notification" in globalThis,
      });
    },
  };
}
