// What the shell shows about the desktop app, and what the controls ask for that
// only the desktop app has.

import {connectDesktop} from "./shell.js";

function menuEntryOf(exists) {
  if (exists === undefined) return "";
  return exists ? "added" : "missing";
}

function commandOf({type, id, on}) {
  switch (type) {
    case "remove":
      return {type, ids: [id]};
    case "setMenuEntry":
      return {type, on};
    default:
      return {type};
  }
}

// Nothing can be added any more, but the listeners of ui/add.js still run in a page
// that is inert.
function refuseObjects() {
  document.querySelector("#addTools [data-part=overlay]").togglePopover(false);
  for (const type of ["dragenter", "dragover", "drop", "paste"]) {
    addEventListener(type, (event) => {
      event.preventDefault();
      event.stopImmediatePropagation();
      if (event.dataTransfer) event.dataTransfer.dropEffect = "none";
    }, {capture: true});
  }
}

/**
 * Tells the shell about the app, from the events that only its feed has, and
 * opens every link of the page outside of its window.
 *
 * @param {object} config
 * @param {Pick<import("../js/feed.js").Feed, "subscribe" | "send">} config.feed
 * @param {(address: string) => void} config.openLink
 */
export function connectDesktopShell({feed, openLink}) {
  const publish = connectDesktop((command) => feed.send(commandOf(command)));
  const folders = new Map(); // names by addedId
  let info = {window: "", platform: "", siteOrigin: "", downloadDir: "", downloadDirSet: false, downloadDirOk: false};
  let away = "";
  let replaying = false;

  function note(event) {
    switch (event.type) {
      case "reset":
        replaying = true;
        folders.clear();
        away = "";
        return true;
      case "resetEnd":
        replaying = false;
        return true;
      case "desktopInfo":
        info = event;
        return true;
      case "desktopFolder":
        if (event.removed) folders.delete(event.addedId);
        else folders.set(event.addedId, event.name);
        return true;
      case "connectionLost":
        away = event.type;
        return true;
      case "appEnded":
      case "detached":
      case "quitting":
        away = event.type;
        refuseObjects(); // Each of the three is the last event.
        return true;
      default:
        return false;
    }
  }

  feed.subscribe((event) => {
    if (!note(event) || replaying) return;
    const {window, platform, siteOrigin, downloadDir, downloadDirSet, downloadDirOk, menuEntry, updateLink = ""} = info;
    publish({
      window, platform, siteOrigin, downloadDir, downloadDirSet, downloadDirOk, updateLink, away,
      menuEntry: menuEntryOf(menuEntry),
      folders: Array.from(folders, ([id, name]) => ({id, name})),
    });
  });

  function openOutside(event) {
    const link = event.target.closest?.("a[href]");
    const isMenu = event.button === 2;
    if (!link || isMenu) return;
    event.preventDefault();
    openLink(link.href);
  }
  // A click with the middle button is no click event.
  for (const type of ["click", "auxclick"]) addEventListener(type, openOutside);
}
