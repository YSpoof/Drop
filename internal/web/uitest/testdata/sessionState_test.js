import {createSessionState} from "../ui/sessionState.js";
import {equal} from "../harness/assert.js";
import {createClock} from "./clock.js";
import {events} from "./events.js";

const homeSession = {
  screen: "home", link: "none", role: "", code: "", peer: "", lan: false, hostAway: false, problem: "", outcome: "",
  ready: true, serverLost: false, retryAfter: 0,
};
const end = {type: "end"};
const clear = {type: "clear"};

const reset = {type: "reset"};
const resetEnd = {type: "resetEnd"};
const host = {type: "sessionStarted", role: "host"};
const guest = {type: "sessionStarted", role: "guest", code: "4821"};
const code = {type: "code", code: "4821"};
const link = (state, fields) => ({type: "linkState", state, ...fields});
const pairing = link("connecting", {deviceId: "d1", peerName: "Ana"});
const connected = link("connected", {deviceId: "d1", peerName: "Ana", lan: true, peer: "new"});
const reconnecting = link("reconnecting", {deviceId: "d1", peerName: "Ana"});
const away = link("connecting", {reason: "away"});
const awayAnswer = {type: "joinFailed", reason: "away"};
const ended = (outcome, fields) => ({type: "sessionEnded", outcome, ...fields});
const invalid = ended("joinFailed", {reason: "invalid"});

// A state after the given events, with the commands and the states it reported.
function start(...first) {
  const clock = createClock();
  const seen = [];
  const commands = [];
  const state = createSessionState({now: clock.now, timers: clock.timers, onChange: (session) => seen.push(session)});
  const test = {
    clock,
    seen,
    commands,
    state,
    apply(...list) {
      for (const event of list) commands.push(...state.apply(event));
      return test;
    },
    leave() {
      commands.push(...state.leave());
      return test;
    },
    // Compares the named fields only.
    shows(want) {
      const {session} = state;
      equal(Object.fromEntries(Object.keys(want).map((key) => [key, session[key]])), want);
      return test;
    },
    sent(...want) {
      equal(commands.splice(0), want);
      return test;
    },
  };
  return test.apply(reset, resetEnd, ...first);
}

export const tests = {
  // The first table of D6.
  hostStarts() {
    start(host).shows({screen: "waiting", link: "none", role: "host", code: ""}).apply(code).shows({code: "4821"});
  },
  guestStarts() {
    start(guest).shows({screen: "joining", link: "connecting", role: "guest", code: "4821"});
  },
  guestTriesAgain() {
    start(guest, connected, ended("lost"), guest)
      .shows({screen: "transfer", link: "reconnecting", peer: "Ana", outcome: "", problem: ""})
      .apply(pairing).shows({screen: "transfer", link: "reconnecting"})
      .apply(connected).shows({screen: "transfer", link: "connected"});
  },
  linkOpens() {
    start(guest, pairing, connected).shows({screen: "transfer", link: "connected", peer: "Ana", lan: true});
    start(guest, link("connected", {lan: false})).shows({peer: "", lan: false});
  },
  linkLostAndBack() {
    const test = start(host, code, pairing, connected);
    const before = test.seen.length;
    test.apply(reconnecting).shows({screen: "transfer", link: "reconnecting", peer: "Ana", lan: false})
      .apply(pairing).shows({screen: "transfer", link: "reconnecting"})
      .apply(connected).shows({screen: "transfer", link: "connected", lan: true});
    equal(test.seen.length - before, 2);
  },
  restoredSession() {
    start(guest, link("reconnecting", {deviceId: "d1"})).shows({screen: "transfer", link: "reconnecting", peer: ""})
      .apply(pairing).shows({link: "reconnecting", peer: "Ana"})
      .apply(connected).shows({link: "connected", peer: "Ana"});
    start(host, link("reconnecting", {deviceId: "d1"}), code)
      .shows({screen: "transfer", link: "reconnecting", role: "host", code: "4821"})
      .apply(ended("lost")).shows({screen: "transfer", link: "ended", outcome: "lost"});
  },
  hostAway() {
    const test = start(guest, awayAnswer, away).shows({screen: "joining", hostAway: true, link: "connecting", problem: ""});
    const before = test.seen.length;
    test.apply(awayAnswer, awayAnswer, awayAnswer).shows({screen: "joining", hostAway: true}).sent();
    equal(test.seen.length, before);
    test.apply(pairing).shows({screen: "joining", hostAway: false, peer: "Ana"});
  },
  hostAwayWhenTryingAgain() {
    start(guest, connected, ended("lost"), guest, away)
      .shows({screen: "transfer", link: "reconnecting", hostAway: true}).sent();
  },
  linkBeforeTheFirst() {
    start(host, code, pairing).shows({screen: "waiting", link: "connecting", peer: "Ana"});
    start(guest, pairing).shows({screen: "joining", link: "connecting", peer: "Ana"});
  },
  hostWaitsAgain() {
    for (const reason of ["unreachable", "updateNeeded", "left"]) {
      start(host, code, pairing, link("waiting", {reason}))
        .shows({screen: "waiting", link: "none", code: "4821", peer: "", problem: reason})
        .apply(pairing).shows({problem: ""});
      start(host, code, connected, reconnecting, pairing, link("waiting", {reason}))
        .shows({screen: "transfer", link: "reconnecting", peer: "Ana", problem: reason})
        .apply(connected).shows({link: "connected", problem: ""});
    }
  },
  serverLost() {
    const lost = {type: "server", state: "disconnected"};
    start(host, code, lost).shows({screen: "waiting", serverLost: true, code: "4821"})
      .apply({type: "server", state: "connected"}).shows({serverLost: false});
    start(host, code, connected, lost).shows({screen: "transfer", serverLost: false});
    start(guest, lost).shows({screen: "joining", serverLost: false});
  },
  changedCode() {
    start(host, code, {type: "code", code: "0937"}).shows({screen: "waiting", code: "0937"});
  },

  // The second table of D6.
  outcomes() {
    for (const [outcome, reason] of [
      ["ended"], ["lost"], ["joinFailed", "invalid"], ["joinFailed", "busy"], ["joinFailed", "away"],
      ["unreachable"], ["serverUnreachable"], ["noCode"], ["replaced"], ["updateNeeded"], ["serverUnsupported"],
    ]) {
      const last = ended(outcome, reason && {reason});
      const problem = reason ?? "";
      start(guest, pairing, last)
        .shows({screen: "home", link: "none", outcome, problem, code: "4821", ready: true}).sent();
      start(guest, connected, last)
        .shows({screen: "transfer", link: "ended", outcome, problem, code: "4821", peer: "Ana", lan: false}).sent();
      start(guest, connected, ended("lost"), guest, last)
        .shows({screen: "transfer", link: "ended", outcome, problem, code: "4821", peer: "Ana"}).sent();
    }
  },
  endedByThisUser() {
    start(guest, pairing).leave().apply(ended("ended")).shows(homeSession);
    start(guest, connected).leave().apply(ended("ended"), reset, resetEnd).shows(homeSession);
  },
  hostStaysAway() {
    start(guest, awayAnswer, away, awayAnswer, ended("joinFailed", {reason: "away"}))
      .shows({screen: "home", hostAway: false, outcome: "joinFailed", problem: "away"}).sent();
  },
  problemClearedByInput() {
    const test = start(guest, invalid).shows({problem: "invalid", code: "4821"});
    test.state.clearProblem();
    test.shows({screen: "home", problem: "", outcome: ""});
    const trays = start(guest, connected, ended("lost"));
    trays.state.clearProblem();
    trays.shows({outcome: "lost"});
  },

  // The way home.
  leaveWithoutSession() {
    start().leave().sent().shows(homeSession);
    start(guest, invalid).leave().sent().shows(homeSession);
  },
  leaveBeforeALink() {
    for (const before of [[guest], [guest, pairing], [guest, awayAnswer, away], [host, code], [host, code, pairing]]) {
      start(...before).leave().sent(end).shows({...homeSession, ready: false})
        .apply(awayAnswer, pairing).shows({screen: "home", ready: false})
        .apply(ended("ended")).sent().shows(homeSession);
    }
  },
  leaveWithALink() {
    for (const before of [[connected], [connected, reconnecting], [connected, reconnecting, pairing], [reconnecting]]) {
      start(guest, ...before).leave().sent(end).shows({...homeSession, ready: false})
        .apply(ended("ended")).sent(clear).shows({...homeSession, ready: false})
        .apply(reset).shows({ready: false}).sent()
        .apply(resetEnd).sent().shows(homeSession);
    }
  },
  leaveEndedTrays() {
    start(guest, connected, ended("lost")).leave().sent(clear).shows({...homeSession, ready: false})
      .apply(reset, resetEnd).sent().shows(homeSession)
      .leave().sent();
  },
  leaveAfterFailedSecondTry() {
    start(guest, connected, ended("lost"), guest, invalid).leave().sent(clear);
    start(guest, connected, ended("lost"), guest).leave().sent(end).apply(ended("ended")).sent(clear);
  },
  // The lists are clean again, so what the user adds for the next device stays.
  leaveAfterClearing() {
    start(guest, connected).leave().apply(ended("ended"), reset, resetEnd).sent(end, clear)
      .apply(guest, invalid).leave().sent();
  },
  linkOpensWhileLeaving() {
    start(guest, pairing).leave().sent(end).apply(connected).shows({screen: "home"}).apply(ended("ended")).sent(clear);
  },
  leaveTwice() {
    start(guest, connected).leave().leave().sent(end).apply(ended("ended")).leave().sent(clear);
  },
  peerEndsFirst() {
    start(guest, connected).leave().sent(end).apply(ended("lost")).sent(clear).shows({screen: "home", outcome: ""});
  },

  // Attaching.
  notReadyBeforeTheFirstState() {
    const clock = createClock();
    const seen = [];
    const state = createSessionState({now: clock.now, timers: clock.timers, onChange: (session) => seen.push(session)});
    equal(state.session, {...homeSession, ready: false});
    state.apply(reset);
    equal(state.session.ready, false);
    state.apply(resetEnd);
    equal(seen, [homeSession]);
  },
  attachedAgain() {
    const test = start(guest, connected);
    const before = test.seen.length;
    test.apply(reset, guest, connected, resetEnd).shows({screen: "transfer", link: "connected"});
    equal(test.seen.length, before);
    test.apply(reset, guest, pairing, resetEnd).shows({screen: "transfer", link: "reconnecting", peer: "Ana"})
      .leave().sent(end);
  },
  attachedToARunningSession() {
    start().apply(reset, host, code, connected, resetEnd).shows({screen: "transfer", code: "4821", ready: true});
    start().apply(reset, guest, reconnecting, ended("lost"), resetEnd)
      .shows({screen: "transfer", link: "ended", outcome: "lost"}).leave().sent(clear);
  },
  attachedAgainWhileLeaving() {
    start(guest, connected).leave().sent(end).apply(reset, guest, connected, resetEnd)
      .sent(end).shows({screen: "home", ready: false})
      .apply(reset, guest, connected, ended("ended"), resetEnd).sent(clear)
      .apply(reset, resetEnd).sent().shows(homeSession);
    start(guest, connected).apply(reset).leave().sent().apply(guest, connected, resetEnd).sent(end);
  },

  // The page has not seen the link itself.
  attachedWhileConnectingAgain() {
    const attach = (first, ...rest) => start().apply(reset, first, ...rest, resetEnd);
    for (const role of [guest, host]) {
      attach({...role, linked: true}, pairing).shows({screen: "transfer", link: "reconnecting", peer: "Ana"})
        .leave().sent(end).apply(ended("ended")).sent(clear);
      attach(role, pairing).leave().sent(end).apply(ended("ended")).sent();
    }
    attach({...host, linked: true}, link("waiting", {reason: "left"})).shows({screen: "transfer", problem: "left"});
    attach({...guest, linked: true}, pairing, invalid)
      .shows({screen: "transfer", link: "ended", problem: "invalid"}).leave().sent(clear);
  },
  replayAfterLeaving() {
    const test = start(guest).leave().apply(ended("ended")).sent(end).shows(homeSession);
    const before = test.seen.length;
    test.apply(reset, guest, ended("ended"), resetEnd).sent().shows(homeSession);
    equal(test.seen.length, before);
  },
  replayAfterAClearedFailure() {
    const test = start(guest, invalid).apply(reset, guest, invalid, resetEnd).shows({problem: "invalid"});
    test.state.clearProblem();
    test.apply(reset, guest, invalid, resetEnd).shows({screen: "home", problem: "", outcome: ""});
  },
  replayDuringTheCountdown() {
    const refused = ended("joinFailed", {reason: "rateLimited", retryAfter: 48});
    const test = start(guest, refused);
    test.clock.pass(40_000);
    test.apply(reset, guest, refused, resetEnd).shows({problem: "rateLimited", retryAfter: 8});
    test.clock.pass(8000);
    test.apply(reset, guest, refused, resetEnd).shows({retryAfter: 0});
    equal(test.clock.pending, 0);
  },
  replayOfAnEndNotSeen() {
    start(guest).apply(reset, guest, invalid, resetEnd).shows({screen: "home", problem: "invalid"});
    start(guest, connected, ended("lost")).apply(reset, guest, reconnecting, ended("lost"), resetEnd)
      .shows({screen: "transfer", link: "ended", outcome: "lost", peer: "Ana"}).leave().sent(clear);
  },

  // The countdown.
  countdown() {
    const test = start(guest, ended("joinFailed", {reason: "rateLimited", retryAfter: 48}))
      .shows({screen: "home", problem: "rateLimited", retryAfter: 48});
    test.clock.pass(999);
    test.shows({retryAfter: 48});
    test.clock.pass(1);
    test.shows({retryAfter: 47});
    test.state.clearProblem();
    test.shows({problem: "rateLimited"});
    test.clock.pass(46_999);
    test.shows({retryAfter: 1});
    test.clock.pass(1);
    test.shows({retryAfter: 0});
    equal(test.clock.pending, 0);
    test.state.clearProblem();
    test.shows({problem: "", outcome: ""});
  },
  countdownWithAJump() {
    const test = start(guest, ended("joinFailed", {reason: "rateLimited", retryAfter: 48}));
    test.clock.jump(30_000);
    test.clock.pass(1000);
    test.shows({retryAfter: 17});
    test.clock.jump(-3_600_000);
    test.clock.pass(1000);
    test.shows({retryAfter: 17});
    test.clock.pass(1000);
    test.shows({retryAfter: 16});
    test.clock.jump(3_600_000);
    test.clock.pass(1000);
    test.shows({retryAfter: 0});
    equal(test.clock.pending, 0);
  },
  countdownOnTheWayHome() {
    const test = start(guest, connected, ended("lost"), guest, ended("joinFailed", {reason: "rateLimited", retryAfter: 5}))
      .shows({screen: "transfer", retryAfter: 5}).leave().apply(reset, resetEnd)
      .shows({...homeSession, problem: "rateLimited", retryAfter: 5});
    test.clock.pass(5000);
    test.shows({retryAfter: 0});
  },

  everyEvent() {
    const test = start();
    for (const event of events) test.apply(JSON.parse(JSON.stringify(event)));
    test.sent().shows({screen: "transfer", link: "ended", outcome: "lost", code: "4821", peer: "Ana"});
  },
};
