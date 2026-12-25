// The messages about what the desktop app could not do.

import {fill} from "./format.js";

/**
 * @param {object} config
 * @param {Pick<import("../js/feed.js").Feed, "subscribe">} config.feed
 * @param {Pick<ReturnType<typeof import("./toasts.js").createToasts>, "add">} config.toasts
 * @param {object} config.texts `DesktopFailures` of the catalog
 */
export function tellFailures({feed, toasts, texts}) {
  const {refused, reasons, commands, dropInstead} = texts;
  // The default browser tells no path of a dropped file.
  let canDrop = false;

  function tellRefused([name, ...others]) {
    if (name === undefined) return;
    toasts.add({
      kind: "error", group: "refused", count: others.length + 1,
      text: (count) => (count === 1 ? fill(refused.one, {name}) : fill(refused.many, {name, n: count - 1})),
    });
  }

  function tellFailed({command, reason}) {
    const failed = commands[command];
    if (!failed) return;
    const isPicker = command === "pickFiles" || command === "pickFolder";
    const text = reasons[reason] ?? (isPicker && canDrop ? `${failed} ${dropInstead}` : failed);
    toasts.add({kind: "error", text});
  }

  feed.subscribe((event) => {
    switch (event.type) {
      case "desktopInfo":
        canDrop = event.window === "app";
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
