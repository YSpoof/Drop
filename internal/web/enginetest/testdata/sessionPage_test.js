// The rules of session.js for a reload and for a page in the background, with a
// test for each scenario of browser-transfer, and of a restored session of
// peer-link, under its name.

import {equal} from "../harness/assert.js";
import {
  away, code, connected, connecting, ended, guest, host, hostAgain, invalid, join, joinFailed, leave, linkState,
  minute, other, reconnecting, reconnectingGuest, second, serverDown, serverUp, Tab, TabStorage, waiting,
} from "./sessionDoubles.js";

export const timeout = 60_000;

const linkB = "00000000000000bb";

// The page is loaded again and continues as guest or host.
async function reloaded(tab) {
  const next = tab.reload();
  equal(next.session.restore(), true);
  return next;
}

const keptSession = {
  async filesNotDeliveredYet() {
    const tab = new Tab();
    await tab.linkedGuest();
    tab.session.setOwnItems(5);
    tab.session.setOwnItems(3);
    const next = tab.reload();
    equal(next.session.saved(), {role: "guest", code, ownItems: 3});
    equal(tab.storage.kept, {
      role: "guest", code, token: "token-1", peerDeviceId: "host-device", hostDeviceId: "host-device", ownItems: 3,
      time: tab.clock.now(),
    });
  },

  async manyChangesOfTheOwnItemsAreOneWrite() {
    const tab = new Tab();
    await tab.linkedGuest();
    const {writes} = tab.storage;
    for (let count = 1; count <= 100; count++) tab.session.setOwnItems(count);
    equal(tab.storage.writes - writes, 0);
    await tab.pass(499);
    // A later change does not put the write off.
    tab.session.setOwnItems(99);
    equal(tab.storage.writes - writes, 0);
    await tab.pass(1);
    equal([tab.storage.writes - writes, tab.storage.kept.ownItems], [1, 99]);
    await tab.pass(10 * second);
    equal(tab.storage.writes - writes, 1);
    tab.session.setOwnItems(98);
    await tab.pass(500);
    equal([tab.storage.writes - writes, tab.storage.kept.ownItems], [2, 98]);
  },

  async pageLeftRightAfterAChange() {
    for (const event of ["hidden", "closed"]) {
      const tab = new Tab();
      await tab.linkedGuest();
      const {writes} = tab.storage;
      tab.session.setOwnItems(5);
      tab.session.setOwnItems(3);
      tab.session[event]();
      equal([tab.storage.writes - writes, tab.storage.kept.ownItems], [1, 3]);
      await tab.pass(second);
      equal(tab.storage.writes - writes, 1);
      equal((await reloaded(tab)).session.saved().ownItems, 3);
    }
  },

  async serverNotReachedRightAfterAChange() {
    const tab = new Tab();
    await tab.joined();
    const next = await reloaded(tab);
    await next.pass(10 * second - 1);
    next.session.setOwnItems(3);
    await next.pass(1);
    next.expect(ended("serverUnreachable"));
    equal(next.session.saved().ownItems, 3);
  },

  async entryIsRenewed() {
    const tab = new Tab();
    tab.session.host();
    await tab.server.welcome();
    equal(tab.storage.kept, null);
    await tab.server.receive({type: "code", code, token: "code-token"});
    const time = tab.clock.now();
    equal(tab.storage.kept, {role: "host", code, token: "code-token", ownItems: 0, time});
    await tab.pass(59 * second);
    equal(tab.storage.kept.time, time);
    await tab.pass(second);
    equal(tab.storage.kept.time, time + minute);
    await tab.pass(second);
    tab.session.hidden();
    equal(tab.storage.kept.time, time + minute + second);
  },

  async tabRestoredOnTheNextDay() {
    const tab = new Tab();
    await tab.linkedGuest();
    const next = tab.reload();
    tab.clock.jump(10 * minute);
    equal(next.session.saved()?.code, code);
    tab.clock.jump(1);
    equal([next.session.saved(), next.session.restore(), next.session.active], [null, false, false]);
    next.session.join(code);
    await next.server.welcome();
    next.expect(serverUp);
    next.expectSent(join());
  },

  async sessionEndedByTheUser() {
    const tab = new Tab();
    await tab.linkedGuest();
    tab.session.end();
    equal(tab.reload().session.saved(), null);
  },

  async entryStaysWithoutAServer() {
    const tab = new Tab();
    await tab.joined();
    const {time} = tab.storage.kept;
    const next = await reloaded(tab);
    await next.pass(10 * second);
    next.expect(ended("serverUnreachable"));
    equal(next.session.saved(), {role: "guest", code, ownItems: 0});
    equal(next.storage.kept.time, time);
  },

  async entryStaysOldWithoutAnAnswer() {
    const tab = new Tab();
    await tab.joined();
    const {time} = tab.storage.kept;
    let next = tab;
    for (let passed = 0; passed < 10 * minute; passed += 5 * second) {
      next = await reloaded(next);
      await next.pass(5 * second);
      next.session.hidden();
      equal(next.storage.kept.time, time);
    }
    await next.pass(1);
    equal(next.reload().session.saved(), null);
  },

  async entryIsYoungAfterAnAnswer() {
    const tab = new Tab();
    await tab.joined();
    await tab.pass(second);
    const next = await reloaded(tab);
    await next.server.welcome();
    await next.server.receive(away);
    next.session.hidden();
    equal(next.storage.kept.time, next.clock.now());
  },

  async damagedEntry() {
    for (const entry of ["{", "null", "[]", '{"role":"host","code":"4821"}']) {
      const storage = new TabStorage();
      storage.setItem("session", entry);
      equal(new Tab({storage}).session.saved(), null);
    }
  },

  async storageRefused() {
    const refuse = () => {
      throw new DOMException("refused", "SecurityError");
    };
    const tab = new Tab({storage: {getItem: refuse, setItem: refuse, removeItem: refuse}});
    await tab.linkedGuest();
    equal(tab.session.saved(), null);
    tab.session.end();
    tab.expect(ended("ended"));
  },

  async hostReloads() {
    const tab = new Tab();
    await tab.linkedHost();
    const next = tab.reload();
    next.session.host();
    next.expect(reconnecting({deviceId: "guest-device"}));
    await next.server.welcome();
    next.expectSent(hostAgain);
    await next.server.receive({type: "code", code, token: "code-token"});
    await next.paired(guest);
    await next.offered(linkB);
    await next.link.open();
    next.expect(serverUp, {type: "code", code}, connecting(guest), connected(guest));
  },

  async guestReloads() {
    const tab = new Tab();
    await tab.linkedGuest();
    const next = tab.reload();
    next.session.join(code);
    await next.server.welcome();
    next.expectSent(join("token-1"));
    await next.paired(host, "token-2");
    await next.link.open();
    next.expect(reconnecting({deviceId: "host-device"}), serverUp, connecting(host), connected(host));
  },

  async noLinkBeforeTheReload() {
    const tab = new Tab();
    await tab.joined();
    const next = await reloaded(tab);
    await next.server.welcome();
    next.expectSent(join("token-1"));
    await next.server.receive(away);
    next.expect(serverUp, joinFailed("away"), linkState("connecting", null, {reason: "away"}));
    await next.pass(5 * second);
    next.expectSent(join("token-1"));
  },

  async anotherSessionThanTheKeptOne() {
    const tab = new Tab();
    await tab.linkedGuest();
    const next = tab.reload();
    next.session.join("1234");
    await next.server.welcome();
    next.expect(serverUp);
    next.expectSent({type: "join", code: "1234"});
    equal(next.storage.kept.code, "1234");

    const hosting = next.reload();
    hosting.session.host();
    await hosting.server.welcome();
    hosting.expectSent({type: "host"});
    equal(hosting.storage.kept, null);
  },
};

const restored = {
  async hostAway() {
    for (const answer of [away, {type: "joinFailed", reason: "busy"}]) {
      const tab = new Tab();
      await tab.linkedGuest();
      const next = await reloaded(tab);
      await next.server.welcome();
      next.expectSent(join("token-1"));
      await next.server.receive(answer);
      await next.pass(4 * second);
      next.expectSent();
      await next.pass(second);
      next.expectSent(join("token-1"));
      next.expect(reconnecting({deviceId: "host-device"}), serverUp, joinFailed(answer.reason));
    }
  },

  async codeOfAStranger() {
    const tab = new Tab();
    await tab.linkedGuest();
    const next = await reloaded(tab);
    await next.server.welcome();
    next.server.take();
    await next.paired(other, "token-2");
    next.expect(reconnecting({deviceId: "host-device"}), serverUp, ended("lost", {reason: "invalid"}));
    next.expectSent(leave);
    equal(next.links.length, 0);
  },

  async guestReloadedBeforeItsFirstLinkCodeGivenToAnotherHost() {
    const tab = new Tab();
    await tab.joined();
    const next = await reloaded(tab);
    await next.server.welcome();
    next.server.take();
    await next.paired(other, "token-2");
    next.expect(serverUp, ended("lost", {reason: "invalid"}));
    next.expectSent(leave);
    equal(next.links.length, 0);
  },

  async guestReloadedBeforeItsFirstLinkSameHost() {
    const tab = new Tab();
    await tab.joined();
    const next = await reloaded(tab);
    await next.server.welcome();
    next.server.take();
    await next.paired(host, "token-2");
    next.expect(serverUp, connecting(host));
    next.expectSent();
    equal(next.links.length, 1);
  },

  async guestReloadedBeforeItsFirstLinkCountsAsNeverLinked() {
    const tab = new Tab();
    await tab.joined();
    const next = await reloaded(tab);
    next.session.hidden();
    equal([next.storage.kept.hostDeviceId, next.storage.kept.peerDeviceId], ["host-device", undefined]);
    await next.server.welcome();
    await next.server.receive(invalid);
    next.expect(serverUp, joinFailed("invalid"), ended("joinFailed", {reason: "invalid"}));
  },

  async noFreeCode() {
    const tab = new Tab();
    await tab.linkedHost();
    const next = await reloaded(tab);
    await next.server.welcome();
    next.server.take();
    await next.server.receive({type: "hostFailed", reason: "unavailable"});
    await next.pass(14 * second);
    next.expectSent();
    await next.pass(second);
    next.expectSent(hostAgain);
  },

  async slowLinkOfARestoredHost() {
    const tab = new Tab();
    await tab.linkedHost();
    const next = await reloaded(tab);
    await next.server.welcome();
    await next.server.receive({type: "code", code, token: "code-token"});
    next.server.take();
    await next.paired(guest);
    await next.offered(linkB);
    await next.pass(35 * second);
    equal([next.link.isClosed, next.session.active], [true, true]);
    next.expectSent();
  },

  async serverNotReachedAfterAReload() {
    const tab = new Tab();
    await tab.linkedGuest();
    const next = await reloaded(tab);
    await next.pass(16 * second);
    next.expect(reconnecting({deviceId: "host-device"}), serverDown);
    equal(next.connections.length, 2);
  },

  async givenUpAfterAReload() {
    const tab = new Tab();
    await tab.linkedGuest();
    const next = await reloaded(tab);
    await next.server.welcome();
    await next.paired(host, "token-2");
    next.server.take();
    await next.pass(10 * minute);
    equal(next.events.at(-1), ended("lost"));
    next.expectSent();
    equal([next.server.ended, next.session.saved()], ["closed", null]);
  },
};

const page = {
  async phoneUnlockedAfter2Minutes() {
    for (const role of ["linkedGuest", "linkedHost"]) {
      const tab = new Tab();
      await tab[role]();
      tab.clock.jump(2 * minute);
      tab.server.isDead = true;
      tab.link.isDead = true;
      tab.session.returned();
      tab.session.returned();
      equal(tab.link.isReleased || tab.links.length === 2, true);
      await tab.pass(6 * second);
      equal(tab.connections.length, 2);
      await tab.server.welcome();
      tab.expectSent(role === "linkedHost" ? hostAgain : join("token-1"));
    }
  },

  async phoneUnlockedAfter12Minutes() {
    const tab = await reconnectingGuest();
    await tab.server.receive(away);
    tab.events = [];
    await tab.pass(3 * second);
    tab.session.hidden();
    tab.clock.jump(12 * minute);
    tab.server.isDead = true;
    tab.session.returned();
    await tab.pass(5 * second);
    equal(tab.connections.length, 2);
    await tab.server.welcome();
    tab.expectSent(join("token-1"));
    await tab.pass(8 * minute);
    tab.expect(serverDown, serverUp);
    await tab.paired(host, "token-2");
    await tab.link.open();
    tab.expect(connecting(host), connected(host, "returned"));
  },

  async shortLookAtAnotherApp() {
    const tab = new Tab();
    await tab.linkedGuest();
    tab.session.hidden();
    tab.clock.jump(3 * second);
    tab.session.returned();
    await tab.pass(minute);
    tab.expect();
    tab.expectSent();
    equal([tab.connections.length, tab.links.length, tab.link.isClosed], [1, 1, false]);
  },

  async onlineAgain() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.pass(5 * second);
    await tab.server.lose();
    await tab.server.lose();
    equal(tab.connections.length, 2);
    tab.session.returned();
    equal(tab.connections.length, 3);
    tab.session.returned();
    equal(tab.connections.length, 3);
  },

  async joinWaitsAfterAShortLook() {
    const tab = await reconnectingGuest();
    await tab.server.receive({type: "joinFailed", reason: "rateLimited", retryAfter: 60});
    tab.clock.jump(30 * second);
    tab.session.returned();
    tab.expectSent();
    tab.clock.jump(30 * second);
    tab.session.returned();
    tab.expectSent(join("token-1"));
  },

  async reloadOfAHost() {
    const tab = new Tab();
    await tab.linkedHost();
    tab.session.closed();
    equal([tab.link.isClosed, tab.server.ended], [true, "closed"]);
    equal(tab.link.sent.some(({type}) => type === "bye"), false);
    tab.expect(serverDown, reconnecting(guest));
    tab.expectSent();
    equal(tab.storage.kept.peerDeviceId, "guest-device");
  },

  async pageReturnsAfterItWasClosed() {
    const tab = new Tab();
    await tab.linkedGuest();
    tab.session.closed();
    tab.clock.jump(5 * minute);
    tab.session.returned();
    tab.expect(serverDown, reconnecting(host));
    await tab.server.welcome();
    tab.expectSent(join("token-1"));
    await tab.paired(host, "token-2");
    await tab.link.open();
    tab.expect(serverUp, connecting(host), connected(host, "returned"));
  },

  async returnDuringAnAttemptToConnect() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.pass(5 * second);
    await tab.server.lose();
    equal(tab.connections.length, 2);
    tab.clock.jump(4 * second);
    tab.session.returned();
    equal(tab.connections.length, 2);
    tab.clock.jump(12 * minute);
    for (let i = 0; i < 3; i++) tab.session.returned();
    equal([tab.connections.length, tab.connections[1].ended], [3, "closed"]);
    await tab.server.welcome();
    tab.expectSent(join("token-1"));
    tab.expect(serverDown, serverUp);
  },

  async pageClosedTwice() {
    const tab = new Tab();
    await tab.linkedGuest();
    tab.session.closed();
    tab.session.closed();
    tab.expect(serverDown, reconnecting(host));
    tab.session.returned();
    await tab.pass(10 * minute);
    equal(tab.events.at(-1), ended("lost"));
  },

  async pageClosedDuringAnAttempt() {
    const tab = new Tab();
    await tab.hosting();
    await tab.paired(guest);
    tab.session.closed();
    tab.expect(connecting(guest), serverDown, waiting(guest, "unreachable"));
  },

  async pageReturnsToAnEndedSession() {
    for (const code of [undefined, "1234"]) {
      const tab = new Tab();
      await tab.linkedGuest();
      const next = await reloaded(tab);
      next.session.end();
      if (code) next.session.join(code);
      const {kept} = tab.storage;
      tab.events = [];
      tab.session.hidden();
      tab.session.returned();
      tab.expect(ended("ended"));
      equal([tab.connections.length, tab.storage.kept], [1, kept]);
    }
  },

  async pageReturnsWithoutAStorage() {
    const refuse = () => {
      throw new DOMException("refused", "SecurityError");
    };
    const refused = {getItem: refuse, setItem: refuse, removeItem: refuse};
    const full = {getItem: () => null, setItem: refuse, removeItem() {}};
    for (const storage of [refused, full]) {
      const tab = new Tab({storage});
      await tab.linkedGuest();
      tab.session.closed();
      tab.session.returned();
      equal([tab.connections.length, tab.session.active], [2, true]);
    }
  },

  async reloadWithoutASupportedPage() {
    const tab = new Tab();
    await tab.linkedGuest();
    await tab.server.lose("unsupported");
    tab.session.closed();
    equal(new Tab({clock: tab.clock, storage: tab.storage}).session.saved()?.code, code);
    tab.events = [];
    tab.session.returned();
    tab.expect(ended("serverUnsupported"));
    equal(tab.connections.length, 1);
  },

  async pageClosedDuringTheGoodbye() {
    const tab = new Tab();
    await tab.linkedGuest();
    tab.link.isSlow = true;
    tab.session.end();
    tab.expectSent(leave);
    tab.session.closed();
    tab.expect(ended("ended"));
    tab.link.release();
    tab.expect();
    equal(tab.storage.kept, null);
  },
};

// Content keys as the receiver makes them: a SHA-256 in hexadecimal.
const keys = (count, from = 0) => Array.from({length: count}, (_, i) => (from + i).toString(16).padStart(64, "0"));
const [first] = keys(1);

const finishedContent = {
  async receiverReloaded() {
    const tab = new Tab();
    await tab.linkedGuest();
    tab.session.addFinished(keys(3));
    equal(tab.storage.kept.finished, keys(3));
    const next = await reloaded(tab);
    equal(keys(4).map(next.session.hasFinished), [true, true, true, false]);
    next.session.hidden();
    equal([next.storage.kept.finished, next.storage.kept.hostDeviceId], [keys(3), "host-device"]);
  },

  async zipOfManyFilesIsOneWrite() {
    const tab = new Tab();
    await tab.linkedHost();
    const {writes} = tab.storage;
    tab.session.addFinished(keys(100));
    equal([tab.storage.writes - writes, tab.storage.kept.finished], [1, keys(100)]);
  },

  async moreThan10000FinishedFiles() {
    const tab = new Tab();
    await tab.linkedGuest();
    tab.session.addFinished(keys(10_000));
    tab.session.addFinished([first]); // downloaded again, so no longer the oldest
    tab.session.addFinished(keys(1, 10_000));
    equal(tab.storage.kept.finished.length, 10_000);
    const next = await reloaded(tab);
    for (const {session} of [tab, next]) {
      equal([first, ...keys(2, 1), ...keys(1, 10_000)].map(session.hasFinished), [true, false, true, true]);
    }
  },

  async storageRefusesTheLargerEntry() {
    const storage = new TabStorage();
    storage.limit = 1000;
    const tab = new Tab({storage});
    await tab.linkedGuest();
    tab.session.addFinished(keys(2));
    equal(storage.kept.finished, keys(2));
    tab.session.addFinished(keys(20, 2));
    equal([storage.kept.finished ?? null, storage.kept.hostDeviceId], [null, "host-device"]);
    equal(tab.session.hasFinished(first), true);
    const next = await reloaded(tab);
    equal(next.session.hasFinished(first), false);
    await next.server.welcome();
    next.expectSent(join("token-1"));
  },

  async sessionEndForgetsTheKeptKeys() {
    const tab = new Tab();
    await tab.linkedGuest();
    tab.session.addFinished(keys(1));
    tab.session.end();
    tab.session.addFinished(keys(1, 1)); // a download that the end completes
    equal(tab.storage.kept, null);
    equal(tab.reload().session.hasFinished(first), false);
    // The page itself remembers until clear, also for its next session.
    equal(keys(2).map(tab.session.hasFinished), [true, true]);
    tab.session.host();
    await tab.server.welcome();
    await tab.server.receive({type: "code", code, token: "code-token"});
    equal(tab.storage.kept.finished, keys(2));
  },

  async listsCleared() {
    // The entry outlives its session when the server was not reached.
    const tab = new Tab();
    await tab.joined();
    tab.session.addFinished(keys(2));
    const next = await reloaded(tab);
    await next.pass(10 * second);
    next.expect(ended("serverUnreachable"));
    equal(next.storage.kept.finished, keys(2));
    next.session.clearFinished();
    equal(next.session.hasFinished(first), false);
    equal([next.storage.kept.finished ?? null, next.storage.kept.hostDeviceId], [null, "host-device"]);
    equal(next.reload().session.hasFinished(first), false);
  },
};

export const tests = {...keptSession, ...restored, ...page, ...finishedContent};
