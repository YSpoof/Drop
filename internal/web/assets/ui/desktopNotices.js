// The messages about what the desktop app could not do.

import {fill, wordsFor} from "./format.js";

// The page gives a refused text back and says so itself. After a click on a
// notification, nobody waits for more than the page to come to the front.
const quiet = new Set(["addText", "raise"]);

/**
 * @param {object} config
 * @param {Pick<import("../js/feed.js").Feed, "subscribe">} config.feed
 * @param {Pick<ReturnType<typeof import("./toasts.js").createToasts>, "add">} config.toasts
 * @param {object} config.texts `DesktopFailures` of the catalog
 */
export function tellFailures({feed, toasts, texts}) {
  const {refused, reasons, commands, dropInstead} = texts;
  // The default browser tells no path of a dropped file, and an app that is away
  // cannot ask for one.
  let canDrop = false;

  function tellRefused([name, ...others]) {
    if (name === undefined) return;
    toasts.add({
      kind: "error", group: "refused", count: others.length + 1,
      text: (count) => (count === 1 ? fill(refused.one, {name}) : fill(refused.many, {name, n: count - 1})),
    });
  }

  function tellFailed({command, reason}) {
    // The app refuses the others for another reason only when the page was too
    // early or too late with them, which the user cannot change.
    const isKnown = Object.hasOwn(commands, command) || reason === "system";
    if (quiet.has(command) || !isKnown) return;
    const failed = wordsFor(commands, command);
    const isPicker = command === "pickFiles" || command === "pickFolder";
    const text = reasons[reason] ?? (isPicker && canDrop ? `${failed} ${dropInstead}` : failed);
    // Many commands can fail at once.
    toasts.add({kind: "error", group: `failed ${text}`, text});
  }

  feed.subscribe((event) => {
    switch (event.type) {
      case "desktopInfo":
        canDrop = event.window === "app";
        break;
      case "connectionLost":
        canDrop = false;
        break;
      case "dropResult":
        tellRefused(event.names);
        break;
      case "commandFailed":
        tellFailed(event);
        break;
    }
  });
}
