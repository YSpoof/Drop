// The rules of session.js in one page, with a test for each scenario of
// peer-link under its name. sessionServer_test.js has those of the signaling
// connection, sessionPage_test.js those of a reload and of a page in the
// background.

import {equal, throws} from "../harness/assert.js";
import {settle, turn} from "./memLink.js";
import {
  away, code, connected, connecting, disconnected, ended, guest, host, hostAgain, invalid, join, joinFailed,
  leave, left, linkState, minute, offerOf, other, peerHello, reconnecting, reconnectingGuest, second,
  serverDown, serverUp, Tab, unhost, waiting,
} from "./sessionDoubles.js";

export const timeout = 60_000;

const linkA = "00000000000000aa";
const linkB = "00000000000000bb";
const linkC = "00000000000000cc";

// A client that has sent its hello on its first link and has none of the peer.
async function greeting(role) {
  const tab = new Tab();
  if (role === "guest") {
    await tab.joined();
  } else {
    await tab.hosting();
    await tab.paired(guest);
    await tab.offered(linkA);
  }
  await tab.link.open(null);
  tab.events = [];
  return [tab, role === "guest" ? host : guest];
}

const firstContact = {
  async connectsAsHost() {
    const tab = new Tab();
    tab.session.host();
    equal(tab.session.active, true);
    await tab.server.welcome([{urls: ["stun:one"]}]);
    tab.expect(serverUp);
    tab.expectSent({type: "host"});
    await tab.server.receive({type: "code", code, token: "code-token"});
    await tab.paired(guest);
    tab.expect({type: "code", code}, connecting(guest));
    equal(tab.links.length, 0);
    await tab.offered(linkA);
    const {id, role, iceServers} = tab.link.config;
    equal({id, role, iceServers}, {id: linkA, role: "host", iceServers: [{urls: ["stun:one"]}]});
    equal(tab.link.received, [offerOf(linkA)]);
    await tab.link.open();
    tab.expect(connected(guest));
    tab.expectSent();
  },

  async connectsAsGuest() {
    const tab = new Tab();
    tab.session.join(code);
    await tab.server.welcome();
    tab.expectSent(join());
    await tab.paired(host, "token-1");
    tab.expect(serverUp, connecting(host));
    equal(tab.link.config.role, "guest");
    tab.link.config.send(offerOf(tab.link.id));
    tab.expectSent({type: "signal", data: offerOf(tab.link.id)});
    await tab.link.open();
    tab.expect(connected(host));
    equal(tab.link.sent.map(({type}) => type), ["hello", "offersEnd"]);
    await throws(() => tab.session.host(), /is running/);
  },

  async newerHost() {
    const tab = new Tab();
    await tab.joined();
    await tab.link.open(peerHello("a", 3));
    tab.expect(ended("updateNeeded", {peerVersion: 3}));
    equal([tab.link.isClosed, tab.server.ended], [true, "closed"]);
    tab.expectSent();
  },

  async newerGuest() {
    const tab = new Tab();
    await tab.hosting();
    await tab.paired(guest);
    await tab.offered(linkA);
    await tab.link.open(peerHello("a", 3));
    tab.expect(connecting(guest), waiting(guest, "updateNeeded", {peerVersion: 3}));
    await tab.server.receive(disconnected);
    tab.expect();
    await tab.paired(other);
    await tab.offered(linkB);
    await tab.link.open();
    tab.expect(connecting(other), connected(other));
  },

  async noDirectPath() {
    const tab = new Tab();
    await tab.joined();
    await tab.pass(29 * second);
    tab.expect();
    await tab.pass(second);
    tab.expect(ended("unreachable"));
    equal([tab.link.isClosed, tab.session.active, tab.clock.waiting], [true, false, 0]);
  },

  async linkFailsBeforeItOpens() {
    const tab = new Tab();
    await tab.joined();
    await tab.link.lose();
    equal(tab.links.length, 1);
    tab.refusesLinks = true;
    await tab.pass(second);
    tab.refusesLinks = false;
    await tab.pass(second);
    equal(tab.links.length, 2);
    await tab.link.open();
    tab.expect(connected(host));
    await tab.pass(minute);
    tab.expect();
  },

  async guestWithABlockedNetwork() {
    const tab = new Tab();
    await tab.hosting();
    await tab.paired(guest);
    await tab.offered(linkA);
    tab.expect(connecting(guest));
    await tab.pass(34 * second);
    tab.expect();
    tab.expectSent();
    await tab.pass(second);
    tab.expect(waiting(guest, "unreachable"));
    tab.expectSent(leave);
    equal(tab.link.isClosed, true);
    await tab.paired(other);
    await tab.offered(linkB);
    await tab.link.open();
    tab.expect(connecting(other), connected(other));
  },

  async answerFails() {
    const candidate = {type: "candidate", link: linkA, candidate: {candidate: "candidate:1", sdpMid: "0"}};
    const answer = {type: "description", link: linkA, description: {type: "answer", sdp: "v=0"}};
    const offered = async () => {
      const tab = new Tab();
      await tab.hosting();
      await tab.paired(guest);
      await tab.offered(linkA);
      await tab.server.receive({type: "signal", data: candidate});
      return tab;
    };

    const tab = await offered();
    await tab.link.lose();
    equal([tab.links.length, tab.link.id, tab.link.received], [2, linkA, [offerOf(linkA), candidate]]);
    tab.link.config.send(answer);
    tab.expectSent({type: "signal", data: answer});
    await tab.link.open();
    tab.expect(connecting(guest), connected(guest));

    // One more attempt for each offer, within the same limit.
    const failing = await offered();
    await failing.pass(20 * second);
    await failing.link.lose();
    await failing.link.lose();
    equal(failing.links.length, 2);
    await failing.offered(linkB);
    await failing.link.lose();
    equal([failing.links.length, failing.link.received], [4, [offerOf(linkB)]]);
    await failing.pass(15 * second);
    failing.expect(connecting(guest), waiting(guest, "unreachable"));
    failing.expectSent(leave);

    const answered = await offered();
    answered.link.config.send(answer);
    await answered.link.lose();
    equal(answered.links.length, 1);

    const alone = await offered();
    await alone.server.lose();
    await alone.link.lose();
    equal(alone.links.length, 1);
  },

  async severalAttemptsAfterALoss() {
    const tab = new Tab();
    await tab.linkedHost();
    await tab.link.lose();
    await tab.server.receive(disconnected);
    await tab.paired(guest);
    await tab.offered(linkB);
    await tab.pass(32 * second);
    await tab.offered(linkC);
    await tab.pass(34 * second);
    equal(tab.link.isClosed, false);
    await tab.pass(second);
    equal([tab.link.id, tab.link.isClosed], [linkC, true]);
    tab.expect(reconnecting(guest), connecting(guest));
    tab.expectSent();
  },

  async wrongCode() {
    const tab = new Tab();
    tab.session.join(code);
    await tab.server.welcome();
    await tab.server.receive(invalid);
    tab.expect(serverUp, joinFailed("invalid"), ended("joinFailed", {reason: "invalid"}));
  },

  async joinRefusedForAWhile() {
    const tab = new Tab();
    tab.session.join(code);
    await tab.server.welcome();
    await tab.server.receive({type: "joinFailed", reason: "rateLimited", retryAfter: 42});
    const details = {retryAfter: 42};
    tab.expect(
      serverUp, joinFailed("rateLimited", details), ended("joinFailed", {reason: "rateLimited", ...details}));
  },

  async noCode() {
    const tab = new Tab();
    tab.session.host();
    await tab.server.welcome();
    await tab.server.receive({type: "hostFailed", reason: "unavailable"});
    tab.expect(serverUp, ended("noCode"));
  },

  async serverNotReached() {
    const tab = new Tab();
    tab.session.host();
    await tab.pass(9 * second);
    tab.expect();
    await tab.pass(second);
    tab.expect(ended("serverUnreachable"));
  },

  async serverLostLater() {
    const tab = new Tab();
    await tab.hosting();
    await tab.pass(5 * second);
    await tab.server.lose();
    tab.expect(serverDown);
    equal(tab.connections.length, 2);
    for (const connections of [3, 4, 5]) {
      await tab.pass(15 * second);
      equal(tab.connections.length, connections);
    }
    tab.expect();
    await tab.server.welcome();
    tab.expect(serverUp);
    tab.expectSent(hostAgain);
  },

  async hostReturnsBeforeTheFirstJoin() {
    const tab = new Tab();
    tab.session.join(code);
    await tab.server.welcome();
    for (let i = 0; i < 3; i++) {
      tab.expectSent(join());
      await tab.server.receive(away);
      await tab.pass(4 * second);
      tab.expectSent();
      await tab.pass(second);
    }
    await tab.paired(host, "token-1");
    const failed = joinFailed("away");
    tab.expect(serverUp, failed, linkState("connecting", null, {reason: "away"}), failed, failed, connecting(host));
    await tab.link.open();
    tab.expect(connected(host));
  },

  async hostDoesNotReturn() {
    const tab = new Tab();
    tab.session.join(code);
    await tab.server.welcome();
    await tab.server.receive(away);
    await tab.pass(5 * second);
    tab.events = [];
    await tab.server.receive(invalid);
    tab.expect(joinFailed("invalid"), ended("joinFailed", {reason: "invalid"}));
  },

  async anotherGuestWasFaster() {
    const tab = new Tab();
    tab.session.join(code);
    await tab.server.welcome();
    await tab.server.receive(away);
    await tab.pass(5 * second);
    tab.events = [];
    await tab.server.receive({type: "joinFailed", reason: "busy"});
    tab.expect(joinFailed("busy"), ended("joinFailed", {reason: "busy"}));
  },

  async hostStaysAway() {
    const tab = new Tab();
    tab.session.join(code);
    await tab.server.welcome();
    for (let passed = 0; passed < 10 * minute; passed += 5 * second) {
      equal(tab.session.active, true);
      await tab.server.receive(away);
      await tab.pass(5 * second);
    }
    equal(tab.events.at(-1), ended("joinFailed", {reason: "away"}));
  },
};

const reconnect = {
  async signalingStillPaired() {
    const tab = new Tab();
    await tab.linkedGuest();
    const first = tab.link;
    await first.lose();
    tab.expect(reconnecting(host), connecting(host));
    equal([tab.links.length, tab.link.id === first.id], [2, false]);
    first.config.send(offerOf(first.id));
    tab.link.config.send(offerOf(tab.link.id));
    tab.expectSent({type: "signal", data: offerOf(tab.link.id)});
    await tab.link.open();
    tab.expect(connected(host, "returned"));
    await tab.pass(11 * minute);
    tab.expect();
  },

  async linkIsTriedAgain() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.link.lose();
    await tab.pass(29 * second);
    equal(tab.links.length, 2);
    await tab.pass(second);
    equal([tab.links.length, tab.links[1].isClosed], [3, true]);
    tab.expect(reconnecting(host), connecting(host));
    tab.expectSent();
  },

  async newOfferDuringALink() {
    const tab = new Tab();
    await tab.linkedHost();
    const [first] = tab.links;
    await tab.offered(linkA);
    equal(tab.links.length, 1);
    await tab.offered(linkB);
    equal([tab.links.length, first.isClosed], [2, true]);
    await tab.link.open();
    tab.expect(reconnecting(guest), connecting(guest), connected(guest, "returned"));
  },

  async hostReturns() {
    const tab = await reconnectingGuest();
    // The joins come at 0, 5, 20, 35 and 50 seconds.
    for (const [i, pause] of [5, 15, 15, 15].entries()) {
      await tab.server.receive(i % 2 ? {type: "joinFailed", reason: "busy"} : away);
      await tab.pass((pause - 1) * second);
      tab.expectSent();
      await tab.pass(second);
      tab.expectSent(join("token-1"));
    }
    tab.events = [];
    await tab.paired(host, "token-2");
    await tab.link.open();
    tab.expect(connecting(host), connected(host, "returned"));
  },

  async joinIsRefusedForAWhile() {
    const tab = await reconnectingGuest();
    await tab.server.receive({type: "joinFailed", reason: "rateLimited", retryAfter: 60});
    await tab.pass(59 * second);
    tab.expectSent();
    await tab.pass(second);
    tab.expectSent(join("token-1"));
  },

  async wrongRetryAfter() {
    for (const [retryAfter, wait] of [[Number.MAX_SAFE_INTEGER, 900], [-5, 1], [undefined, 1]]) {
      const tab = new Tab();
      await tab.linkedGuest();
      await tab.server.receive(disconnected);
      tab.server.take();
      await tab.server.receive({type: "joinFailed", reason: "rateLimited", retryAfter});
      await tab.pass(wait * second - 1);
      tab.expectSent();
      await tab.pass(1);
      tab.expectSent(join("token-1"));
    }
  },

  async guestChangesItsNetwork() {
    const tab = new Tab();
    await tab.linkedGuest();
    tab.server.isDead = true;
    await tab.link.lose();
    await tab.pass(5 * second);
    equal(tab.connections.length, 2);
    await tab.server.welcome();
    tab.expectSent(join("token-1"));
    await tab.paired(host, "token-2");
    await tab.link.open();
    tab.expect(
      reconnecting(host), connecting(host), serverDown, serverUp, connected(host, "returned"));
  },

  async codeNoLongerExists() {
    const tab = await reconnectingGuest();
    await tab.server.receive(invalid);
    tab.expect(joinFailed("invalid"), ended("lost", {reason: "invalid"}));
    tab.expectSent();
    equal(tab.server.ended, "closed");
  },

  async restartedHost() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.link.lose();
    await tab.server.receive(left);
    tab.expect(reconnecting(host), connecting(host), reconnecting(host));
    await tab.pass(14 * second);
    tab.expectSent();
    await tab.pass(second);
    tab.expectSent(join("token-1"));
    await tab.server.receive(away);
    await tab.pass(5 * second);
    tab.expectSent(join("token-1"));
    await tab.server.receive(away);
    // The time counts from the loss and not from the join.
    for (let passed = 20; passed < 600; passed += 15) {
      equal(tab.session.active, true);
      await tab.pass(15 * second);
      await tab.server.receive(away);
    }
    equal(tab.events.at(-1), ended("lost"));
  },

  async hostEndsTheSessionWhileReconnecting() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.link.lose();
    await tab.server.receive(left);
    await tab.pass(15 * second);
    tab.events = [];
    await tab.server.receive(invalid);
    tab.expect(joinFailed("invalid"), ended("ended"));
  },

  async codeIsStillGone() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.server.receive(disconnected);
    await tab.server.receive(invalid);
    tab.expect(joinFailed("invalid"));
    tab.expectSent(join("token-1"));
    await tab.pass(minute);
    await tab.server.lose();
    await tab.server.welcome();
    tab.expectSent();
    tab.events = [];
    await tab.link.lose();
    tab.expectSent(join("token-1"));
    await tab.server.receive(invalid);
    tab.expect(reconnecting(host), joinFailed("invalid"), ended("lost", {reason: "invalid"}));
  },

  async codeGivenToAnotherHost() {
    const tab = await reconnectingGuest();
    await tab.paired(other, "token-2");
    tab.expect(ended("lost", {reason: "invalid"}));
    tab.expectSent(leave);
    equal(tab.links.length, 1);
  },

  async codeGivenToAnotherHostDuringALink() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.server.receive(disconnected);
    tab.expectSent(join("token-1"));
    await tab.paired(other, "token-2");
    tab.expectSent(leave);
    await tab.pass(minute);
    await tab.server.lose();
    await tab.server.welcome();
    tab.expectSent();
    tab.expect(serverDown, serverUp);
    equal([tab.links.length, tab.link.isClosed, tab.session.active], [1, false, true]);
  },

  async hostNeverReturns() {
    const tab = await reconnectingGuest();
    await tab.pass(10 * minute - second);
    tab.expect();
    await tab.pass(second);
    tab.expect(ended("lost"));
    tab.expectSent();
  },

  async phoneLocked() {
    const tab = await reconnectingGuest();
    await tab.pass(minute);
    tab.clock.jump(30 * minute);
    await tab.pass(8 * minute);
    tab.expect();
    await tab.pass(minute);
    tab.expect(ended("lost"));
  },

  async laptopThatSlept() {
    const tab = await reconnectingGuest();
    await tab.server.receive(away);
    tab.clock.jump(120 * minute);
    await tab.pass(5 * second);
    tab.expectSent(join("token-1"));
    await tab.pass(8 * minute);
    equal(tab.session.active, true);
    await tab.pass(minute);
    equal(tab.events.at(-1), ended("lost"));
  },

  async clockSetBack() {
    const tab = await reconnectingGuest();
    await tab.pass(minute);
    tab.clock.jump(-60 * minute);
    await tab.pass(9 * minute);
    tab.expect();
    await tab.pass(5 * second);
    tab.expect(ended("lost"));
  },

  async hostWaitsWithoutALimit() {
    const tab = new Tab();
    await tab.linkedHost();
    await tab.link.lose();
    await tab.server.receive(disconnected);
    await tab.pass(60 * minute);
    tab.expect(reconnecting(guest));
  },
};

const ends = {
  async userEndsTheSession() {
    const tab = new Tab();
    await tab.linkedGuest();
    tab.link.isSlow = true;
    tab.session.end();
    tab.session.end();
    equal([tab.link.sent.at(-1), tab.link.isClosed], [{type: "bye"}, true]);
    tab.expect();
    tab.expectSent(leave);
    tab.link.release();
    tab.expect(ended("ended"));
    tab.expectSent();
    equal([tab.server.ended, tab.session.active, tab.clock.waiting], ["closed", false, 0]);

    const peer = new Tab();
    await peer.linkedGuest();
    peer.link.say({type: "bye"});
    await peer.pass(minute);
    peer.expect(ended("ended"));
    peer.expectSent();
  },

  async endWithALinkThatNeverDrains() {
    for (const [role, sent] of [["linkedGuest", [leave]], ["linkedHost", [leave, unhost]]]) {
      const tab = new Tab();
      await tab[role]();
      tab.link.isSlow = true;
      tab.session.end();
      equal(tab.link.sent.at(-1), {type: "bye"});
      tab.expectSent(...sent);
      equal(tab.server.ended, "closed");
      await tab.pass(2 * second - 1);
      tab.expect();
      await tab.pass(1);
      tab.expect(ended("ended"));
      equal([tab.session.active, tab.clock.waiting], [false, 0]);
      tab.link.release();
      tab.expect();
    }
  },

  // The leave comes from the server, or not at all, while the messages wait.
  async goodbyeBehindManyOffers() {
    const offers = Array.from({length: 1000}, (_, i) => (
      {type: "offer", kind: "text", id: i.toString(16).padStart(32, "0"), text: "text"}
    ));
    for (const [role, sent] of [["linkedGuest", []], ["linkedHost", [unhost]]]) {
      for (const hasLeave of [false, true]) {
        const tab = new Tab();
        await tab[role]();
        tab.link.queue(...offers, {type: "bye"});
        while (tab.link.waiting > 991) await turn();
        const steps = [tab.link.lose()];
        if (hasLeave) steps.push(tab.server.receive(left));
        equal([tab.link.isClosed, tab.link.waiting > 900], [false, true]);
        if (hasLeave) tab.expectSent(...sent);
        await Promise.all(steps);
        equal(tab.events.filter(({type}) => type === "offerReceived").length, 1000);
        equal(tab.events.filter(({type}) => type === "sessionEnded"), [ended("ended")]);
        equal(tab.events.at(-1), ended("ended"));
        equal([tab.link.isClosed, tab.clock.waiting], [true, 0]);
      }
    }
  },

  async leaveBeforeTheHello() {
    const offer = {type: "offer", kind: "text", id: "1".repeat(32), text: "text"};
    for (const role of ["guest", "host"]) {
      const [tab, peer] = await greeting(role);
      await tab.server.receive(left);
      await tab.pass(second);
      tab.expect();
      tab.link.queue(peerHello(), offer, {type: "bye"});
      await settle();
      equal(tab.events.shift(), connected(peer));
      equal(tab.events.filter(({type}) => type === "offerReceived").length, 1);
      equal(tab.events.at(-1), ended("ended"));
      equal([tab.link.isClosed, tab.clock.waiting], [true, 0]);
    }
  },

  async leaveWithoutAHello() {
    const outcomes = {guest: ended("unreachable"), host: waiting(guest, "left")};
    for (const [role, outcome] of Object.entries(outcomes)) {
      const [tab] = await greeting(role);
      await tab.server.receive(left);
      await tab.pass(2 * second - 1);
      tab.expect();
      await tab.pass(1);
      tab.expect(outcome);
      equal(tab.link.isClosed, true);

      const [lost] = await greeting(role);
      await lost.server.receive(left);
      await lost.link.lose();
      lost.expect(outcome);
      await lost.pass(minute);
      lost.expect();
    }
  },

  async joinAgainAfterLeaving() {
    const [tab] = await greeting("host");
    await tab.server.receive(left);
    await tab.paired(guest);
    equal(tab.link.isClosed, true);
    await tab.offered(linkB);
    await tab.link.open();
    await tab.pass(minute);
    tab.expect(connected(guest));
    equal(tab.session.active, true);
  },

  async hostEndsTheSession() {
    const tab = new Tab();
    await tab.linkedHost();
    tab.session.end();
    tab.expect(ended("ended"));
    tab.expectSent(leave, unhost);

    const idle = new Tab();
    await idle.hosting();
    idle.session.end();
    idle.expectSent(unhost);

    const told = new Tab();
    await told.linkedHost();
    told.link.say({type: "bye"});
    told.expect(ended("ended"));
    told.expectSent(leave, unhost);
  },

  async endBeforeTheServerAnswers() {
    const tab = new Tab();
    tab.session.host();
    tab.session.end();
    await settle();
    tab.expect(ended("ended"));
    equal([tab.server.ended, tab.clock.waiting], ["closed", 0]);
  },

  async nextSessionAfterTheEnd() {
    const tab = new Tab();
    await tab.linkedHost();
    tab.session.end();
    tab.session.join("1234");
    await tab.server.welcome();
    tab.expect(ended("ended"), serverUp);
    tab.expectSent({type: "join", code: "1234"});
  },

  async firstLinkNotPossible() {
    const tab = new Tab();
    await tab.joined();
    await tab.pass(30 * second);
    tab.expectSent();
    equal(tab.server.ended, "closed");

    const hosting = new Tab();
    await hosting.hosting();
    await hosting.paired(guest);
    await hosting.offered(linkA);
    await hosting.server.receive(disconnected);
    hosting.expect(connecting(guest), waiting(guest, "unreachable"));
    hosting.expectSent();
  },

  async peerLeavesWhileReconnecting() {
    const tab = new Tab();
    await tab.linkedHost();
    await tab.link.lose();
    await tab.server.receive(left);
    tab.expect(reconnecting(guest), ended("ended"));
    tab.expectSent(unhost);
  },

  async peerLeavesDuringALink() {
    for (const role of ["linkedGuest", "linkedHost"]) {
      const tab = new Tab();
      await tab[role]();
      await tab.server.receive(left);
      equal([tab.server.ended, tab.link.isClosed], ["closed", false]);
      await tab.pass(2 * second - 1);
      tab.expect();
      await tab.pass(1);
      tab.expect(ended("ended"));
      equal(tab.link.isClosed, true);
    }
  },

  async guestCancelsBeforeTheLinkOpens() {
    const tab = new Tab();
    await tab.hosting();
    await tab.paired(guest);
    await tab.server.receive(left);
    tab.expect(connecting(guest), waiting(guest, "left"));
    await tab.pass(minute);
    tab.expect();
    tab.expectSent();
  },

  async hostGivesUpTheFirstLink() {
    const tab = new Tab();
    await tab.joined();
    await tab.server.receive(left);
    tab.expect(ended("unreachable"));
  },

  async duplicatedBrowserTab() {
    for (const role of ["linkedGuest", "linkedHost"]) {
      const tab = new Tab();
      await tab[role]();
      await tab.server.lose("replaced");
      tab.expect(ended("replaced"));
      tab.expectSent();
      equal([tab.link.isClosed, tab.link.sent.some(({type}) => type === "bye")], [true, false]);
      await tab.pass(minute);
      equal(tab.connections.length, 1);
    }
  },

  async ownReconnect() {
    const tab = new Tab();
    await tab.linkedGuest();
    const old = tab.server;
    old.isDead = true;
    await tab.link.lose();
    await tab.pass(5 * second);
    old.ended = null;
    await old.lose("replaced");
    equal([tab.session.active, tab.connections.length], [true, 2]);
  },
};

export const tests = {...firstContact, ...reconnect, ...ends};
