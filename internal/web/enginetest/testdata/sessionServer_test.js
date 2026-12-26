// The rules of session.js for the signaling connection and the pairing, with a
// test for each scenario of peer-link under its name.

import {equal} from "../harness/assert.js";
import {
  away, code, connected, connecting, disconnected, ended, guest, host, hostAgain, invalid, join, joinFailed,
  leave, left, linkState, minute, other, peerHello, reconnecting, reconnectingGuest, second, serverDown, serverUp,
  Tab, unhost, waiting,
} from "./sessionDoubles.js";

export const timeout = 60_000;

const linkB = "00000000000000bb";
const linkC = "00000000000000cc";

// A host whose last peer has left while its hello on a new link is on the way.
async function leftBeforeItsHello() {
  const tab = new Tab();
  await tab.linkedHost();
  await tab.link.lose();
  await tab.offered(linkB);
  await tab.link.open(null);
  await tab.server.receive(left);
  tab.expect(reconnecting(guest), connecting(guest));
  return tab;
}

// A guest whose server restarted before its first link opened. Its join has no
// answer yet.
async function rejoinedBeforeTheFirstLink() {
  const tab = new Tab();
  await tab.joined();
  await tab.server.lose();
  await tab.pass(5 * second);
  await tab.server.welcome();
  tab.expect(serverDown, serverUp);
  tab.expectSent(join("token-1"));
  return tab;
}

export const tests = {
  async serverRestartDuringATransfer() {
    for (const role of ["linkedGuest", "linkedHost"]) {
      const tab = new Tab();
      await tab[role]();
      await tab.server.receive(disconnected);
      await tab.server.lose();
      await tab.pass(minute);
      tab.expect(serverDown);
      equal([tab.link.isClosed, tab.links.length], [false, 1]);
    }
  },

  async guestRestoresThePairing() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.pass(5 * second);
    await tab.server.lose();
    await tab.server.welcome();
    tab.expectSent(join("token-1"));
    await tab.paired(host, "token-2");
    tab.expect(serverDown, serverUp);
    equal([tab.links.length, tab.link.isClosed, tab.storage.kept.token], [1, false, "token-2"]);

    const hosting = new Tab();
    await hosting.linkedHost();
    await hosting.server.receive(disconnected);
    await hosting.paired(guest);
    await hosting.pass(minute);
    hosting.expect();
    hosting.expectSent();
    equal(hosting.link.isClosed, false);
  },

  async hostPageReloaded() {
    const tab = await reconnectingGuest();
    await tab.server.receive(away);
    await tab.pass(5 * second - 1); // The host is back after 2 seconds.
    tab.expectSent();
    await tab.pass(1);
    tab.expectSent(join("token-1"));
    await tab.paired(host, "token-2");
    await tab.link.open();
    tab.expect(joinFailed("away"), connecting(host), connected(host, "returned"));

    // The next loss begins with the short pause again.
    await tab.server.receive(disconnected);
    await tab.link.lose();
    tab.expectSent(join("token-2"));
    await tab.server.receive(away);
    await tab.pass(5 * second);
    tab.expectSent(join("token-2"));
    await tab.server.receive(away);
    await tab.pass(15 * second - 1);
    tab.expectSent();
    await tab.pass(1);
    tab.expectSent(join("token-2"));
  },

  // The join after the wait is the first repeat.
  async hostAwayAfterARefusedJoin() {
    const tab = await reconnectingGuest();
    await tab.server.receive({type: "joinFailed", reason: "rateLimited", retryAfter: 60});
    await tab.pass(minute);
    tab.expectSent(join("token-1"));
    await tab.server.receive(away);
    await tab.pass(15 * second - 1);
    tab.expectSent();
    await tab.pass(1);
    tab.expectSent(join("token-1"));
  },

  async hostChangesItsNetwork() {
    const tab = new Tab();
    await tab.linkedHost();
    await tab.pass(5 * second);
    await tab.server.lose();
    await tab.server.welcome();
    tab.expectSent(hostAgain);
    await tab.server.receive({type: "code", code, token: "code-token"});
    tab.expect(serverDown, serverUp);
  },

  async hostGetsAnotherCode() {
    const tab = new Tab();
    await tab.linkedHost();
    await tab.pass(5 * second);
    await tab.server.lose();
    await tab.server.welcome();
    await tab.server.receive({type: "code", code: "1111", token: "other"});
    tab.expect(serverDown, serverUp, {type: "code", code: "1111"});
    equal([tab.link.isClosed, tab.storage.kept.code], [false, "1111"]);
  },

  async codeBecomesFree() {
    const tab = new Tab();
    await tab.hosting();
    await tab.pass(5 * second);
    await tab.server.lose();
    await tab.server.welcome();
    tab.expectSent(hostAgain);
    for (let i = 0; i < 2; i++) {
      await tab.server.receive({type: "hostFailed", reason: "unavailable"});
      await tab.pass(15 * second);
      tab.expectSent(hostAgain);
    }
    tab.expect(serverDown, serverUp);
  },

  async networkChange() {
    for (const role of ["linkedGuest", "linkedHost"]) {
      const tab = new Tab();
      await tab[role]();
      tab.server.isDead = true;
      await tab.link.lose();
      await tab.pass(4 * second);
      equal(tab.connections.length, 1);
      await tab.pass(second);
      equal(tab.connections.length, 2);
    }
  },

  async serverThatDropsEachConnection() {
    const answers = {
      hosting: (tab) => tab.server.receive({type: "code", code, token: "code-token"}),
      linkedGuest: (tab) => tab.paired(host, "token-2"),
    };
    for (const [role, answer] of Object.entries(answers)) {
      const tab = new Tab();
      await tab[role]();
      await tab.server.lose();
      for (let dials = 1; dials < 10; dials++) {
        equal(tab.connections.length, dials);
        await tab.pass(5 * second - 1);
        equal(tab.connections.length, dials);
        await tab.pass(1);
        equal(tab.connections.length, dials + 1);
        await tab.server.welcome();
        await answer(tab);
        await tab.server.lose();
      }
    }
  },

  // The guest has nothing to ask, because its code is gone.
  async connectionWithoutAnAnswer() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.server.receive(disconnected);
    await tab.server.receive(invalid);
    await tab.pass(5 * second);
    await tab.server.lose();
    await tab.server.welcome();
    await tab.pass(5 * second);
    tab.expectSent();
    await tab.server.lose();
    equal(tab.connections.length, 3);
  },

  async pairingLostDuringAnAttempt() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.link.lose();
    await tab.server.lose();
    tab.expect(reconnecting(host), connecting(host), serverDown);
    await tab.pass(29 * second);
    tab.expect();
    await tab.pass(second);
    tab.expect(reconnecting(host));

    const hosting = new Tab();
    await hosting.linkedHost();
    await hosting.link.lose();
    await hosting.offered(linkB);
    await hosting.server.lose();
    await hosting.pass(34 * second);
    hosting.expect(reconnecting(guest), connecting(guest), serverDown);
    await hosting.pass(second);
    hosting.expect(reconnecting(guest));
  },

  async pairingLostBetweenTwoAttempts() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.link.lose();
    await tab.link.lose();
    await tab.server.lose();
    tab.expect(reconnecting(host), connecting(host), serverDown, reconnecting(host));

    const hosting = new Tab();
    await hosting.hosting();
    await hosting.paired(guest);
    await hosting.server.lose();
    hosting.expect(connecting(guest), serverDown, waiting(guest, "unreachable"));
  },

  async codeGivenToAnotherHostBeforeTheFirstLink() {
    const tab = await rejoinedBeforeTheFirstLink();
    await tab.paired(other, "token-2");
    tab.expect(ended("lost", {reason: "invalid"}));
    tab.expectSent(leave);
    equal([tab.links.length, tab.link.isClosed, tab.storage.kept], [1, true, null]);
  },

  async sameHostAfterARestartBeforeTheFirstLink() {
    const tab = await rejoinedBeforeTheFirstLink();
    await tab.paired(host, "token-2");
    equal([tab.links.length, tab.links[0].isClosed], [2, true]);
    await tab.link.open();
    tab.expect(connected(host));
    tab.expectSent();
  },

  async serverLostWhileTheHostIsAway() {
    const tab = new Tab();
    tab.session.join(code);
    await tab.server.welcome();
    await tab.server.receive(away);
    await tab.server.lose();
    tab.expect(serverUp, joinFailed("away"), linkState("connecting", null, {reason: "away"}), serverDown);
  },

  async messagesForTheOtherRole() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.server.receive({type: "code", code: "1111", token: "other"});
    await tab.server.receive({type: "hostFailed", reason: "unavailable"});
    tab.expect();
    equal([tab.storage.kept.code, tab.storage.kept.token], [code, "token-1"]);

    const hosting = new Tab();
    await hosting.hosting();
    await hosting.server.receive(invalid);
    hosting.expect();
    equal(hosting.session.active, true);
  },

  async nameChangedDuringASession() {
    const tab = new Tab();
    await tab.linkedGuest();
    tab.name = "Second name";
    await tab.pass(minute);
    equal([tab.connections.length, tab.server.hello.name], [1, "First name"]);
    tab.expectSent();
    await tab.server.lose();
    await tab.server.welcome();
    equal(tab.server.hello.name, "Second name");
  },

  async anotherGuestDuringASession() {
    const tab = new Tab();
    await tab.linkedHost();
    await tab.server.receive(disconnected);
    await tab.paired(other);
    tab.expectSent(leave);
    tab.expect();
    equal(tab.link.isClosed, false);
  },

  async anotherGuestWhileReconnecting() {
    const tab = new Tab();
    await tab.linkedHost();
    await tab.link.lose();
    await tab.server.receive(disconnected);
    await tab.paired(other);
    await tab.offered(linkB);
    await tab.link.open({...peerHello("b"), deviceId: "other-device"});
    tab.expect(reconnecting(guest), connecting(other), connected(other));
  },

  // The last peer leaves before its hello on a new link has arrived, and another
  // device joins while the host waits for that hello.
  async anotherGuestAfterTheLastPeerLeft() {
    const tab = await leftBeforeItsHello();
    await tab.paired(other);
    tab.expect(ended("ended"));
    // The server ignores unhost during a pairing.
    tab.expectSent(leave, unhost);
    equal([tab.link.isClosed, tab.session.active, tab.clock.waiting], [true, false, 0]);
  },

  async lastPeerJoinsAgainAfterLeaving() {
    const tab = await leftBeforeItsHello();
    await tab.paired(guest);
    equal(tab.link.isClosed, true);
    await tab.offered(linkC);
    await tab.link.open();
    await tab.pass(minute);
    tab.expect(connected(guest, "returned"));
    tab.expectSent();
    equal(tab.session.active, true);
  },

  // Only the peer of an open link can end the session.
  async anotherGuestAfterANewOneLeft() {
    const tab = new Tab();
    await tab.hosting();
    await tab.paired(guest);
    await tab.offered(linkB);
    await tab.link.open(null);
    await tab.server.receive(left);
    await tab.paired(other);
    await tab.offered(linkC);
    await tab.link.open();
    tab.expect(connecting(guest), connecting(other), connected(other));
    tab.expectSent();
  },

  async joinAfterGivingUp() {
    const tab = await reconnectingGuest();
    await tab.pass(10 * minute);
    tab.expect(ended("lost"));
    tab.session.join(code);
    await tab.server.welcome();
    tab.expectSent(join());
    await tab.paired(host, "token-2");
    await tab.link.open();
    tab.expect(serverUp, connecting(host), connected(host, "returned"));
  },

  async serverUpdatedDuringATransfer() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.pass(5 * second);
    await tab.server.lose();
    await tab.server.lose("unsupported");
    await tab.pass(11 * minute);
    tab.session.returned();
    equal([tab.connections.length, tab.link.isClosed], [2, false]);
    tab.expect(serverDown);
    await tab.link.lose();
    tab.expect(ended("serverUnsupported"));
  },

  async unsupportedWithoutALink() {
    const tab = new Tab();
    tab.session.host();
    await tab.server.lose("unsupported");
    tab.expect(ended("serverUnsupported"));
  },
};
