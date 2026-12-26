// A session as host or guest: pairs through the signaling server, runs the
// engine on a link to the peer, and restores whichever of the two is lost. The
// Go twin is internal/rtc/session.go.

import {decodeNegotiation, joinReasons, peerLeftReasons, roles, validCode} from "./wire.js";

const second = 1000;
const minute = 60 * second;

// The guest gives up a link first, so the host rarely has to send leave.
const guestLinkLimit = 30 * second;
const hostLinkLimit = 35 * second;
const linkRetryPause = second;
// How long the end of a session waits for the last messages on the link and,
// after a leave of the peer, how long a link that is opening may take for the
// hello.
const byeLimit = 2 * second;
const redialPause = 5 * second;
// Between two requests to host or join. The short one is for a guest that was
// never paired, and for the first repeat when a guest joins again.
const askPause = 15 * second;
const shortAskPause = 5 * second;
// How long a guest tries to restore a link, or to join a host that is away.
const reconnectLimit = 10 * minute;
const countInterval = 5 * second;
const maxCountStep = minute;
// The longest block of the server. setTimeout runs at once above 24 days.
const maxRetryAfter = 15 * minute;

const entryKey = "session";
const entryInterval = minute;
// As long as the server reserves a code. Later it may belong to a stranger.
const entryLimit = 10 * minute;

/**
 * What the tab keeps of a session under the key "session", as JSON.
 *
 * @typedef {object} Kept
 * @property {"host" | "guest"} role
 * @property {string} code
 * @property {string} [token] of the code or, for a guest, of its last pairing
 * @property {string} [peerDeviceId] the peer of the last open link
 * @property {number} ownItems the number of own files that are not delivered
 * @property {number} time when it was written, or that of the entry it continues
 *   while the server has not answered
 */

/**
 * @typedef {object} SessionConfig
 * @property {Pick<ReturnType<typeof import("./engine.js").createEngine>, "serve" | "end">} engine
 * @property {(config: {hello: () => object, onMessage: (message: import("./wire.js").Message) => void,
 *   onEnd: (reason: import("./signaling.js").SignalingEnd) => void}) => import("./signaling.js").Signaling} connect
 *   connectSignaling with the addresses filled in
 * @property {(config: {id: string, role: "host" | "guest", iceServers: RTCIceServer[],
 *   send: (data: object) => void, onOpen: () => void, onEnd: () => void}) =>
 *   import("./engine.js").Link & import("./link.js").Negotiator & {check: () => void}} createLink
 *   check() ends the link when, by the clock, it was disconnected for too long
 * @property {() => string} newLinkId
 * @property {() => object} hello returns the values for the next signaling
 *   connection
 * @property {() => number} now the wall clock in milliseconds
 * @property {import("./batch.js").Timers} timers
 * @property {Pick<Storage, "getItem" | "setItem" | "removeItem">} storage that of the tab
 * @property {(event: {type: string, [field: string]: any}) => void} emit gets
 *   server, code, joinFailed, linkState and, at the end, sessionEnded, with the
 *   fields of the session feed. It must not call the session, except to start
 *   the next one after sessionEnded
 */

/**
 * Creates what runs the sessions of a page, one at a time.
 *
 * @param {SessionConfig} config
 */
export function createSession(config) {
  const {now, storage} = config;
  let running = null;
  let ownItems = 0;

  /** @returns {Kept | null} */
  function read() {
    try {
      const kept = JSON.parse(storage.getItem(entryKey));
      const isRecent = Math.abs(now() - kept.time) <= entryLimit;
      return isRecent && Object.hasOwn(roles, kept.role) && validCode(kept.code) ? kept : null;
    } catch {
      return null; // no entry, a damaged one, or no access to the storage
    }
  }

  // Returns what is stored now. Without a code there is nothing to continue.
  function write(entry) {
    try {
      if (entry?.code) {
        storage.setItem(entryKey, JSON.stringify({...entry, ownItems}));
        return entry;
      }
      storage.removeItem(entryKey);
    } catch {
      // The session works without it, but not across a reload.
    }
    return null;
  }

  // Whether the entry of a session is still there. Another page of the tab can
  // have ended that session, or begun one of its own.
  function holds({role, code}) {
    try {
      const kept = JSON.parse(storage.getItem(entryKey));
      return kept?.role === role && kept.code === code;
    } catch {
      return true; // It is not known.
    }
  }

  function start(kept) {
    if (running) throw new Error("session: one is running");
    running = run(config, kept, {write, holds}, () => {
      running = null;
    });
  }

  return {
    /** Whether a session runs. It does until sessionEnded. */
    get active() {
      return running !== null;
    },

    /**
     * What an earlier page left to continue, for sessionSaved.
     *
     * @returns {{role: "host" | "guest", code: string, ownItems: number} | null}
     */
    saved() {
      const kept = read();
      return kept && {role: kept.role, code: kept.code, ownItems: kept.ownItems};
    },

    /** Starts a session as host. It continues a kept one. */
    host() {
      const kept = read();
      start(kept?.role === roles.host ? kept : {role: roles.host});
    },

    /** Starts a session as guest. It continues a kept one with the same code. @param {string} code */
    join(code) {
      const kept = read();
      start(kept?.role === roles.guest && kept.code === code ? kept : {role: roles.guest, code});
    },

    /** Continues the kept session, whatever its role is. @returns {boolean} whether there is one */
    restore() {
      const kept = read();
      if (kept) start(kept);
      return kept !== null;
    },

    /** The user ends the session. sessionEnded follows within 2 seconds. */
    end: () => running?.end(),

    /** Sets the number of own files that are not delivered, at any time. @param {number} count */
    setOwnItems(count) {
      if (count === ownItems) return;
      ownItems = count;
      running?.save();
    },

    /** The page is visible, resumed or online again. */
    returned: () => running?.returned(),

    /** The page is hidden and may be ended without another word. */
    hidden: () => running?.save(),

    /** The page goes away. If it comes back, returned goes on with the session. */
    closed: () => running?.closed(),
  };
}

// A timer that can run early, because timers stand still in a suspended page.
function createTimer({setTimeout, clearTimeout}, now) {
  let timer;
  let due = 0;
  let action = null;

  function stop() {
    clearTimeout(timer);
    action = null;
  }

  function fire() {
    const act = action;
    stop();
    act?.();
  }

  return {
    stop,
    fire,
    isRunning: () => action !== null,
    isOverdue: () => action !== null && now() >= due,
    start(milliseconds, act) {
      stop();
      action = act;
      due = now() + milliseconds;
      timer = setTimeout(fire, milliseconds);
    },
  };
}

// Runs one session. With a kept peer it counts as one that has just lost its
// link to this peer. Every function runs to its end without waiting, and what
// belongs to an earlier connection or link is recognized by its object.
function run(config, kept, {write, holds}, onOver) {
  const {engine, connect, createLink, newLinkId, hello, now, timers, emit} = config;
  const isHost = kept.role === roles.host;
  let {code, token, peerDeviceId: lastPeer} = kept;

  const running = [];
  const timer = () => {
    const created = createTimer(timers, now);
    running.push(created);
    return created;
  };
  const entryTimer = timer();
  const redial = timer(); // runs between two connections to the server
  const askTimer = timer(); // runs while host or join has to wait
  const openLimit = timer(); // from the first pairing of a guest to its first open link
  const linkLimit = timer(); // ends an attempt to open a link, the pause after one, or the wait for a bye
  const tick = timer(); // runs while the reconnect time counts

  let server = null; // {connection, dialed, isOpen}
  let isServerUp;
  let iceServers = [];
  let wasAnswered = false; // the server has answered a host or a join
  let isUnsupported = false; // the server must not be contacted again

  let pair = null; // the paired device, as linkState describes it
  let isAsking = false; // the answer to host or join is still to come
  let link = null; // {id, peer, signals, link, isOpen, hasLeft, lose}
  let shown = {}; // the last linkState, as {state, peer, text}
  let shownCode; // of a host

  // Of a guest:
  let isCodeGone = false; // so it does not join
  let joinPause = shortAskPause; // before the next repeat when it joins again
  let hasHostLeft = false; // between two links; the next join tells why
  let hostId = lastPeer; // or, without one, that of the first pairing
  let counted = 0;
  let lastTick = 0;

  let end = null; // the event sessionEnded, once the session has to end
  let isByUser = false;
  let stored = kept.time ? kept : null; // the entry of this session

  const isEntryGone = () => stored !== null && !holds(stored);

  // Until the server has answered, a continued entry keeps its time. Trying
  // again and again must not make it younger than the code is known to be.
  function save() {
    if (end || isEntryGone()) return;
    const time = wasAnswered || !kept.time ? now() : kept.time;
    stored = write({role: kept.role, code, token, peerDeviceId: lastPeer, time});
    entryTimer.start(entryInterval, save);
  }

  function report(state, peer, details) {
    const event = {type: "linkState", state, ...peer, ...details};
    const text = JSON.stringify(event);
    if (text === shown.text) return;
    shown = {state, peer, text};
    emit(event);
  }

  function reportServerDown() {
    if (isServerUp !== false) emit({type: "server", state: "disconnected"});
    isServerUp = false;
  }

  // The end of the session.

  function finish(outcome, details) {
    end = {type: "sessionEnded", outcome, ...details};
    for (const {stop} of running) stop();
    if (outcome !== "serverUnreachable" && !isEntryGone()) write(null);
    if (isByUser) engine.end(true);
    // The server gets its messages before the wait for the link, which can be
    // stalled, or cut off with the page. To the host, leave means that the user
    // of the guest ended the session.
    if (pair && (isHost || isByUser)) tell({type: "leave"});
    if (isHost) tell({type: "unhost"});
    closeServer(); // The browser still sends what was told.
    // The leave of the peer can overtake its last messages on the link, too.
    if (outcome === "ended" && link?.isOpen) linkLimit.start(byeLimit, conclude);
    else conclude();
  }

  function conclude() {
    linkLimit.stop();
    const last = link;
    link = null;
    engine.end();
    last?.link.close(); // The engine has closed only one that it serves.
    onOver();
    emit(end);
  }

  // The connection to the signaling server.

  function dial() {
    const at = {connection: null, dialed: now(), isOpen: false};
    server = at;
    at.connection = connect({
      hello,
      onMessage: (message) => {
        if (at === server && !end) handlers[message.type]?.(message);
      },
      onEnd: (reason) => {
        if (at === server) onServerGone(reason);
      },
    });
    at.connection.opened.then((welcome) => {
      if (welcome && at === server && !end) onWelcome(welcome);
    });
  }

  function tell(message) {
    if (server?.isOpen) server.connection.send(message);
  }

  function closeServer() {
    const closed = server;
    server = null;
    pair = null;
    isAsking = false;
    closed?.connection.close();
  }

  // Whether the last dial is long enough ago for the next one.
  const isServerOld = () => now() - server.dialed >= redialPause;

  function onWelcome(welcome) {
    server.isOpen = true;
    isServerUp = true;
    iceServers = welcome.iceServers;
    emit({type: "server", state: "connected", version: welcome.version, clientVersion: welcome.clientVersion});
    ask();
  }

  function onServerGone(reason) {
    // A server that drops each connection must not be dialed without a pause.
    const isPauseOver = server.isOpen && isServerOld();
    closeServer();
    if (end) return;
    if (reason === "replaced") {
      finish("replaced");
      return;
    }
    isUnsupported = reason === "unsupported";
    if (isUnsupported && !link?.isOpen) {
      finish("serverUnsupported");
      return;
    }
    if (!wasAnswered && !lastPeer) {
      finish("serverUnreachable");
      return;
    }
    reportServerDown();
    if (!link) reportFailed("unreachable");
    if (isUnsupported) return;
    if (isPauseOver) dial();
    else redial.start(redialPause, dial);
  }

  // Asks for a code or a pairing when there is none, unless the answer or the
  // time for the next request is still to come.
  function ask() {
    if (!server?.isOpen || pair || isAsking || askTimer.isRunning() || isCodeGone) return;
    isAsking = true;
    tell({type: isHost ? "host" : "join", code, token});
  }

  function onAnswer() {
    isAsking = false;
    wasAnswered = true;
  }

  const peerOf = ({peer, lan}) => ({deviceId: peer.deviceId, peerName: peer.name, lan});

  // The link.

  // Opens a link to the paired device. There is no other one. A host collects
  // signals until its first own, to answer the offer again if the link fails.
  function startLink(id, signals = null) {
    const at = {id, peer: pair, signals, link: null, isOpen: false, hasLeft: false, lose: null};
    link = at;
    try {
      at.link = createLink({
        id,
        role: kept.role,
        iceServers,
        send: (data) => {
          at.signals = null;
          if (at === link && pair) tell({type: "signal", data});
        },
        onOpen: () => {
          if (at === link) serve(at);
        },
        onEnd: () => {
          // Otherwise the engine reports it.
          if (!at.lose || end) onLinkEnd(at, {reason: "lost"});
        },
      });
    } catch {
      // The browser refuses an ICE server. The next welcome can have others.
      onLinkEnd(at, {reason: "lost"});
    }
  }

  function serve(at) {
    // A closed link tells the engine nothing, so dropLink needs its handler.
    const listen = (handlers) => {
      at.lose = handlers.end;
      at.link.listen(handlers);
    };
    engine.serve(Object.create(at.link, {listen: {value: listen}}), {
      onOpen: ({peer}) => onOpen(at, peer),
      onEnd: (reason) => onLinkEnd(at, reason),
    });
  }

  // Closes the current link without a bye.
  function dropLink() {
    const dropped = link;
    link = null;
    if (dropped?.lose) dropped.lose();
    else dropped?.link.close();
  }

  function onOpen(at, peer) {
    at.isOpen = true;
    lastPeer = at.peer.deviceId;
    for (const {stop} of [openLimit, linkLimit, tick]) stop();
    save();
    report("connected", at.peer, {peer});
    if (at.hasLeft) finish("ended");
  }

  function onPeerLeft({reason}) {
    if (!pair) return; // It crossed a leave of this side.
    const {deviceId} = pair;
    const isIntended = reason === peerLeftReasons.left;
    pair = null;
    if (isIntended && link?.lose && !link.isOpen) {
      // The peer may have had an open link and ended the session. Its hello is
      // then still on the way, because the leave does not wait for the link.
      link.hasLeft = true;
      linkLimit.start(byeLimit, () => onUnpaired(deviceId, true));
    } else {
      onUnpaired(deviceId, isIntended);
    }
  }

  function onLinkEnd(at, {reason, version}) {
    if (at !== link) return; // dropped before
    link = null;
    if (end) {
      if (linkLimit.isRunning()) conclude();
      return;
    }
    if (at.signals && !at.lose && pair) {
      // Chrome can fail to make an answer. The guest has seen nothing of it.
      startLink(at.id);
      for (const data of at.signals) link?.link.negotiate(data);
      return;
    }
    const details = version === undefined ? {} : {peerVersion: version};
    if (reason === "bye") {
      finish("ended");
    } else if (at.isOpen) {
      onLost(at);
    } else if (at.hasLeft && reason !== "version") {
      onUnpaired(at.peer.deviceId, true);
    } else if (isHost) {
      onGuestLinkFailed(at, reason === "version", details);
    } else if (reason === "version") {
      finish("updateNeeded", details);
    } else {
      linkLimit.start(linkRetryPause, openLink);
    }
  }

  function onLost({peer}) {
    if (isUnsupported) {
      finish("serverUnsupported");
      return;
    }
    report("reconnecting", peer);
    // After a change of the network a dead connection still looks open.
    if (server?.isOpen) server.connection.ping();
    if (isHost) return;
    isCodeGone = false;
    hasHostLeft = false;
    startCounting();
    openLink();
    ask();
  }

  // An attempt has ended with the pairing. A host that has lost the link to this
  // device goes on waiting for it, and any other waits for the next join.
  function reportFailed(reason) {
    const {state, peer} = shown;
    if (state !== "connecting" || !peer) return;
    if (peer.deviceId === lastPeer) report("reconnecting", peer);
    else if (isHost) report("waiting", peer, {reason});
  }

  // The host.

  const hostHandlers = {
    code(message) {
      onAnswer();
      ({code, token} = message);
      save();
      if (code !== shownCode) emit({type: "code", code});
      shownCode = code;
    },
    hostFailed() {
      onAnswer();
      if (code) askTimer.start(askPause, ask);
      else finish("noCode");
    },
    paired(message) {
      const peer = peerOf(message);
      const isLastPeer = peer.deviceId === lastPeer;
      if (link?.isOpen) {
        if (isLastPeer) pair = peer;
        else tell({type: "leave"});
        return;
      }
      if (link?.hasLeft && link.peer.deviceId === lastPeer && !isLastPeer) {
        // The last peer has ended the session, and only its hello was awaited.
        // The server ignores unhost until a leave ends the new pairing.
        pair = peer;
        finish("ended");
        return;
      }
      // A link to the same device can still open.
      if (link?.peer.deviceId !== peer.deviceId || link.hasLeft) {
        dropLink();
        linkLimit.stop();
      }
      pair = peer;
      report("connecting", peer);
      if (!isLastPeer) linkLimit.start(hostLinkLimit, giveUpGuest);
    },
    signal({data}) {
      if (!pair) return;
      takeOffer(decodeNegotiation(JSON.stringify(data)));
      link?.signals?.push(data);
      link?.link.negotiate(data); // It ignores what belongs to another link.
    },
    peerLeft: onPeerLeft,
  };

  function onGuestLeft(deviceId, isIntended) {
    if (isIntended && deviceId === lastPeer) {
      finish("ended");
      return;
    }
    if (link?.isOpen) return;
    dropLink();
    linkLimit.stop();
    reportFailed(isIntended ? "left" : "unreachable");
  }

  function takeOffer({type, link: id, description}) {
    if (type !== "description" || description.type !== "offer" || id === link?.id) return;
    const last = link;
    dropLink();
    // The guest has noticed the loss first.
    if (last?.isOpen) report("reconnecting", last.peer);
    report("connecting", pair);
    if (pair.deviceId === lastPeer) {
      linkLimit.start(hostLinkLimit, () => {
        dropLink();
        if (!pair) reportFailed();
      });
    }
    startLink(id, []);
  }

  // No link to a new device has opened in time. After leave, the code accepts
  // the next join.
  function giveUpGuest() {
    dropLink();
    if (pair) tell({type: "leave"});
    pair = null;
    reportFailed("unreachable");
  }

  function onGuestLinkFailed({peer}, isOtherVersion, details) {
    if (isOtherVersion) report("waiting", peer, {reason: "updateNeeded", ...details});
    // While a new device is paired, it may offer another link until the limit.
    // One with another version is about to end its session, and a leave could
    // overtake the reason for it.
    if (pair && peer.deviceId !== lastPeer) return;
    linkLimit.stop();
    if (!pair) reportFailed("unreachable");
  }

  // The guest.

  const guestHandlers = {
    joinFailed(message) {
      onAnswer();
      onJoinFailed(message);
    },
    paired(message) {
      onAnswer();
      const peer = peerOf(message);
      hostId ??= peer.deviceId;
      if (peer.deviceId !== hostId) {
        // The code belongs to a stranger now.
        tell({type: "leave"});
        onCodeGone();
        return;
      }
      pair = peer;
      ({token} = message);
      hasHostLeft = false;
      joinPause = shortAskPause;
      save();
      if (isNew()) {
        tick.stop(); // It counted the time that the host was away.
        openLimit.start(guestLinkLimit, () => finish("unreachable"));
      }
      if (!link?.isOpen) replaceLink();
    },
    signal({data}) {
      if (pair) link?.link.negotiate(data);
    },
    peerLeft: onPeerLeft,
  };
  const handlers = isHost ? hostHandlers : guestHandlers;
  const onUnpaired = isHost ? onGuestLeft : onHostLeft;

  // Whether the guest was never paired.
  const isNew = () => !lastPeer && !openLimit.isRunning();

  function onJoinFailed(message) {
    emit(message);
    const {reason, retryAfter} = message;
    if (isNew()) {
      if (reason !== joinReasons.away) {
        finish("joinFailed", {reason, ...(retryAfter && {retryAfter})});
        return;
      }
      report("connecting", null, {reason});
      if (!tick.isRunning()) startCounting();
      askTimer.start(shortAskPause, ask);
      return;
    }
    switch (reason) {
      case joinReasons.invalid:
        onCodeGone();
        break;
      case joinReasons.rateLimited:
        askTimer.start(Math.min(Math.max(retryAfter ?? 0, 1) * second, maxRetryAfter), ask);
        joinPause = askPause;
        break;
      default:
        hasHostLeft = false;
        askTimer.start(joinPause, ask);
        joinPause = askPause;
    }
  }

  // The code no longer leads to the host.
  function onCodeGone() {
    if (link?.isOpen) isCodeGone = true;
    else if (hasHostLeft) finish("ended");
    else finish("lost", {reason: joinReasons.invalid});
  }

  function onHostLeft(deviceId, isIntended) {
    if (link?.isOpen) {
      if (isIntended) finish("ended");
      else ask();
      return;
    }
    dropLink();
    linkLimit.stop();
    if (!isIntended) {
      reportFailed();
      ask();
    } else if (!lastPeer) {
      finish("unreachable");
    } else {
      // The host may only have given up this attempt. The pause also keeps the
      // guest from joining in a loop.
      hasHostLeft = true;
      reportFailed();
      askTimer.start(askPause, ask);
    }
  }

  // Offers a new link to the paired host, unless there is one.
  function openLink() {
    if (link) return;
    if (!pair) {
      reportFailed();
      return;
    }
    report("connecting", pair);
    linkLimit.start(guestLinkLimit, replaceLink);
    startLink(newLinkId());
  }

  function replaceLink() {
    dropLink();
    openLink();
  }

  function startCounting() {
    counted = 0;
    lastTick = now();
    tick.start(countInterval, count);
  }

  // Time in which the page was suspended counts as at most maxCountStep, and
  // hidden tabs that get one timer run in a minute count fully.
  function count() {
    const time = now();
    counted += Math.min(Math.max(time - lastTick, 0), maxCountStep);
    lastTick = time;
    if (counted < reconnectLimit) tick.start(countInterval, count);
    else if (lastPeer) finish("lost");
    else finish("joinFailed", {reason: joinReasons.away});
  }

  if (stored) entryTimer.start(entryInterval, save);
  else save();
  if (lastPeer) {
    report("reconnecting", {deviceId: lastPeer});
    if (!isHost) startCounting();
  }
  dial();

  return {
    save,

    end() {
      if (end) return;
      isByUser = true;
      finish("ended");
    },

    returned() {
      if (end) return;
      if (redial.isRunning()) {
        redial.fire();
      } else if (server?.isOpen) {
        server.connection.ping();
      } else if (server && isServerOld()) {
        // The attempt began before the page was suspended.
        closeServer();
        dial();
      }
      if (askTimer.isOverdue()) askTimer.fire();
      link?.link.check();
    },

    closed() {
      if (end) {
        conclude();
        return;
      }
      save();
      const last = link;
      dropLink();
      closeServer();
      reportServerDown();
      if (isUnsupported) {
        // The page that a reload brings may be supported, so the entry stays.
        redial.start(redialPause, () => finish("serverUnsupported"));
        return;
      }
      if (last?.isOpen) onLost(last);
      else reportFailed("unreachable");
      redial.start(redialPause, () => {
        if (isEntryGone()) finish("ended");
        else dial();
      });
    },
  };
}
