// The way home over a feed that answers late, as that of the desktop app does
// while its connection is interrupted.

/**
 * Takes the events of the feed for the state of the session, and sends the
 * commands that lead home.
 *
 * @param {object} config
 * @param {ReturnType<typeof import("./sessionState.js").createSessionState>} config.session
 * @param {(command: import("./sessionState.js").FeedCommand) => void} config.send
 * @param {() => void} config.onArrive the user is home, and can connect again
 */
export function createWayHome({session, send, onArrive}) {
  let isUnderWay = false;
  // Whether a `clear` has no answer yet. A second one could empty the lists of
  // the next session.
  let isClearing = false;
  let replaying = false;
  let hasSession = false;

  function take(commands) {
    for (const command of commands) {
      if (command.type === "clear") {
        if (isClearing) continue;
        isClearing = true;
      }
      send(command);
    }
  }

  function look() {
    if (!isUnderWay || !session.session.ready) return;
    isUnderWay = false;
    onArrive();
  }

  function note({type, command}) {
    switch (type) {
      case "reset":
        replaying = true;
        hasSession = false;
        break;
      case "sessionStarted":
        hasSession = true;
        break;
      case "resetEnd":
        replaying = false;
        // Only `clear` makes the feed forget a session.
        if (!hasSession) isClearing = false;
        break;
      case "commandFailed":
        if (command === "clear") isClearing = false;
        break;
    }
  }

  return {
    /** Shows the home screen at once, and ends what is left of the session. */
    start() {
      isUnderWay = true;
      take(session.leave());
      look();
    },

    /** @param {import("./sessionState.js").FeedEvent} event */
    apply(event) {
      note(event);
      take(session.apply(event));
      // The user left before the feed had answered the command that starts it.
      if (event.type === "sessionStarted" && isUnderWay && !replaying) take(session.leave());
      look();
    },
  };
}
