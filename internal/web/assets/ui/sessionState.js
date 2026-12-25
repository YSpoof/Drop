// What the shell shows of a session, from the events of the feed.

/**
 * The events of the feed, as `session-feed` states them. A field without a
 * value is absent.
 *
 * @typedef {{type: "reset" | "resetEnd"}} AttachEvent
 * @typedef {{type: "settings", autoDownload: boolean, name: string}} SettingsEvent
 * @typedef {{type: "commandFailed", command: string, reason: string}} CommandFailedEvent
 *
 * @typedef {{type: "sessionStarted", role: "host" | "guest", code?: string,
 *   linked?: boolean}} SessionStartedEvent with `linked` only when repeated
 * @typedef {{type: "server", state: "connected" | "disconnected", version?: string,
 *   clientVersion?: number}} ServerEvent
 * @typedef {{type: "code", code: string}} CodeEvent
 * @typedef {{type: "joinFailed", reason: string, retryAfter?: number}} JoinFailedEvent
 * @typedef {{type: "linkState", state: "connecting" | "connected" | "reconnecting" | "waiting",
 *   deviceId?: string, peerName?: string, lan?: boolean, peer?: "returned" | "restarted" | "new",
 *   reason?: string, peerVersion?: number}} LinkStateEvent
 * @typedef {{type: "sessionEnded", outcome: string, reason?: string, retryAfter?: number,
 *   peerVersion?: number}} SessionEndedEvent
 *
 * @typedef {{type: "ownItem", id: string, addedId: string, kind: "file" | "text", name?: string,
 *   size?: number, text?: string}} OwnItemEvent
 * @typedef {{type: "ownState", id: string, addedId: string, state: string, reason?: string}} OwnStateEvent
 * @typedef {{type: "ownItemRemoved", id: string, addedId: string}} OwnItemRemovedEvent
 * @typedef {{type: "addedProblem", addedId: string, path: string, reason: string}} AddedProblemEvent
 * @typedef {{type: "offerReceived", id: string, kind: "file" | "text", name?: string, size?: number,
 *   held?: number, text?: string, replaces?: string}} OfferReceivedEvent
 * @typedef {{type: "receivedState", id: string, state: string, reason?: string,
 *   savedAs?: string}} ReceivedStateEvent
 * @typedef {{type: "offerRemoved", id: string}} OfferRemovedEvent
 * @typedef {{type: "progress", id: string, own: boolean, bytes: number, size: number}} ProgressEvent
 * @typedef {{type: "transfersEnded", received: number, delivered: number, failed: number}} TransfersEndedEvent
 *
 * @typedef {{type: "browserInfo", storage: "disk" | "memory", fileLimit?: number, saveByTap: boolean,
 *   missing: string[]}} BrowserInfoEvent
 * @typedef {{type: "sessionSaved", role: "host" | "guest", code: string, ownItems: number}} SessionSavedEvent
 * @typedef {{type: "copyState", ids: string[], state: "ready" | "saved" | "gone", name?: string}} CopyStateEvent
 *
 * @typedef {AttachEvent | SettingsEvent | CommandFailedEvent | SessionStartedEvent | ServerEvent |
 *   CodeEvent | JoinFailedEvent | LinkStateEvent | SessionEndedEvent | OwnItemEvent | OwnStateEvent |
 *   OwnItemRemovedEvent | AddedProblemEvent | OfferReceivedEvent | ReceivedStateEvent |
 *   OfferRemovedEvent | ProgressEvent | TransfersEndedEvent | BrowserInfoEvent | SessionSavedEvent |
 *   CopyStateEvent} FeedEvent
 */

/**
 * The commands of the feed.
 *
 * @typedef {{type: "host" | "end" | "clear"} | {type: "join", code: string} |
 *   {type: "addText", text: string} |
 *   {type: "remove" | "pull" | "stop" | "dismiss" | "save", ids: string[]} |
 *   {type: "setAutoDownload", on: boolean} | {type: "setName", name: string}} FeedCommand
 */

/**
 * What the shell shows. Every field is always present.
 *
 * @typedef {object} Session
 * @property {boolean} ready whether the user can host or join
 * @property {"home" | "joining" | "waiting" | "transfer"} screen
 * @property {"none" | "connecting" | "connected" | "reconnecting" | "ended"} link
 * @property {"" | "host" | "guest"} role
 * @property {string} code also after a failure, until the user goes home
 * @property {string} peer name of the other device, empty while unknown
 * @property {boolean} lan whether the open link stays in the same network
 * @property {boolean} hostAway whether the engine waits for a host that left for a moment
 * @property {boolean} serverLost whether a waiting host has no server
 * @property {string} problem the reason of a failed attempt or join, a code
 * @property {string} outcome how the session ended, a code; empty when this user ended it
 * @property {number} retryAfter seconds until a code is accepted again
 */

const home = Object.freeze({
  screen: "home", link: "none", role: "", code: "", peer: "", lan: false, hostAway: false, problem: "", outcome: "",
});

/**
 * Turns the events of the feed into the state of the session. The caller sends
 * the commands that `apply` and `leave` return, in their order.
 *
 * @param {object} config
 * @param {() => number} config.now the time in ms, which also runs while the page is suspended
 * @param {import("../js/batch.js").Timers} config.timers
 * @param {(session: Session) => void} config.onChange receives each new state, as a new object
 */
export function createSessionState({now, timers, onChange}) {
  const {setTimeout, clearTimeout} = timers;
  let facts = home;
  let attached = false;
  let replaying = false;
  let sessionReplayed = false;
  // What was shown before a replay, when no session ran then.
  let settled;
  let inSession = false;
  // Whether a link was open since the lists were last cleared.
  let linked = false;
  // Whether the user is on the way home, while the feed still has work to do.
  let leaving = false;
  let serverDown = false;
  let retryAt = 0;
  let retryAfter = 0;
  let retryTimer;
  let shown = snapshot();

  // The refusal of the server outlives the session that met it.
  function atHome() {
    return retryAfter > 0 ? {...home, problem: "rateLimited"} : home;
  }

  /** @returns {Session} */
  function snapshot() {
    const visible = leaving ? atHome() : facts;
    return {
      ...visible,
      ready: attached && !leaving,
      serverLost: serverDown && visible.screen === "waiting",
      retryAfter,
    };
  }

  function publish() {
    if (replaying) return;
    const next = snapshot();
    if (Object.keys(next).every((key) => next[key] === shown[key])) return;
    shown = next;
    onChange(shown);
  }

  // The next command on the way home. It ends when nothing is left to do.
  function nextStep() {
    if (inSession) return [{type: "end"}];
    if (linked) return [{type: "clear"}];
    leaving = false;
    facts = atHome();
    return [];
  }

  function scheduleTick() {
    clearTimeout(retryTimer);
    if (retryAfter > 0) retryTimer = setTimeout(tick, retryAt - now() - (retryAfter - 1) * 1000);
  }

  function tick() {
    const left = Math.max(0, Math.ceil((retryAt - now()) / 1000));
    // A clock that was set back must not make the wait longer.
    if (left > retryAfter) retryAt = now() + retryAfter * 1000;
    else retryAfter = left;
    scheduleTick();
    publish();
  }

  function startSession({role, code = "", linked: wasLinked = false}) {
    sessionReplayed = true;
    inSession = true;
    serverDown = false;
    linked ||= wasLinked;
    if (!replaying) leaving = false;
    const {peer} = facts;
    facts = {...home, role, code, screen: "waiting"};
    if (role === "guest") facts = {...facts, screen: "joining", link: "connecting"};
    // The lists still belong to the earlier peer, so they stay in view.
    if (linked) facts = {...facts, screen: "transfer", link: "reconnecting", peer};
  }

  function changeLink({state, reason = "", peerName = "", lan = false}) {
    if (state === "connected") {
      linked = true;
      facts = {...facts, screen: "transfer", link: "connected", peer: peerName, lan, hostAway: false, problem: ""};
      return;
    }
    if (state === "reconnecting") linked = true;
    const waiting = state === "waiting";
    const {peer} = facts;
    facts = {
      ...facts,
      link: waiting ? "none" : "connecting",
      peer: waiting ? "" : peerName,
      lan: false,
      hostAway: reason === "away",
      problem: waiting ? reason : "",
    };
    // Until the link is back, the steps in between are not shown.
    if (linked) facts = {...facts, screen: "transfer", link: "reconnecting", peer: peer || peerName};
  }

  function endSession({outcome, reason = "", retryAfter: seconds = 0}) {
    inSession = false;
    const {role, code} = facts;
    facts = linked
      ? {...facts, screen: "transfer", link: "ended", lan: false, hostAway: false, outcome, problem: reason}
      : {...home, role, code, outcome, problem: reason};
    if (seconds > 0 && !settled) {
      retryAt = now() + seconds * 1000;
      retryAfter = Math.ceil(seconds);
      scheduleTick();
    }
  }

  function beginReplay() {
    replaying = true;
    sessionReplayed = false;
    settled = attached && !inSession ? {facts, linked} : undefined;
  }

  function endReplay() {
    replaying = false;
    attached = true;
    if (!sessionReplayed) {
      // Only `clear` makes the feed forget a session, and it clears the lists too.
      inSession = false;
      linked = false;
      facts = atHome();
    } else if (!inSession && settled?.linked === linked) {
      // The user has seen this end, and perhaps left it behind.
      ({facts} = settled);
    }
    settled = undefined;
  }

  return {
    /** @returns {Session} */
    get session() {
      return shown;
    },

    /**
     * Applies an event. Events that say nothing about the session are ignored.
     * `joinFailed` is one of them: the engine joins again by itself, or
     * `sessionEnded` follows with the same reason.
     *
     * @param {FeedEvent} event
     * @returns {FeedCommand[]} the next step of the way home
     */
    apply(event) {
      let commands = [];
      switch (event.type) {
        case "reset":
          beginReplay();
          break;
        case "resetEnd":
          endReplay();
          if (leaving) commands = nextStep();
          break;
        case "sessionStarted":
          startSession(event);
          break;
        case "server":
          serverDown = event.state === "disconnected";
          break;
        case "code":
          facts = {...facts, code: event.code};
          break;
        case "linkState":
          changeLink(event);
          break;
        case "sessionEnded":
          endSession(event);
          if (leaving && !replaying) commands = nextStep();
          break;
      }
      publish();
      return commands;
    },

    /**
     * The way home: shows the home screen at once. The removals that can still
     * be undone have to be sent before the commands it returns.
     *
     * @returns {FeedCommand[]}
     */
    leave() {
      if (leaving) return [];
      leaving = true;
      const commands = replaying ? [] : nextStep();
      publish();
      return commands;
    },

    /** Takes the failure off the home screen, at the next input of the user. */
    clearProblem() {
      if (facts.screen !== "home" || retryAfter > 0) return;
      facts = {...facts, problem: "", outcome: ""};
      publish();
    },
  };
}
