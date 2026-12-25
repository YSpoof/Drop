// What the user adds to send: the dialogs for files and folders, drops anywhere
// on the window, paste, and the messages about what was added.

import {fill, plural, wordsFor} from "./format.js";

/** @typedef {import("./sessionState.js").FeedEvent} FeedEvent */

/**
 * Whether the browser can choose folders. Older browsers of phones have the
 * property and open a dialog without folders, so no phone or tablet gets one.
 * An iPad says by default that it is a Mac.
 */
export function canPickFolders() {
  const {userAgent, maxTouchPoints} = navigator;
  const isMobile = /Android|iPhone|iPad|iPod/.test(userAgent) || (userAgent.includes("Macintosh") && maxTouchPoints > 1);
  return !isMobile && "webkitdirectory" in HTMLInputElement.prototype;
}

// Runs at once, within the event. A failure of the feed must not stop the page.
async function handOver(add) {
  try {
    await add();
  } catch (error) {
    console.error(error);
  }
}

const hasFiles = ({types}) => types.includes("Files");
const isTextField = (target) => Boolean(target.closest?.(":read-write"));
// Copied cells are a text, HTML and a picture of them. A copied picture or file
// has no such pair.
const isCopiedText = (types) => types.includes("text/plain") && types.includes("text/html");

/**
 * The `pickFiles` and `pickFolder` of the browser's `host`. Each one opens its
 * dialog, so it has to be called within the click.
 *
 * @param {object} config
 * @param {HTMLElement} config.root the element of `AddTools`
 * @param {{addFiles: (files: ArrayLike<File>) => void}} config.feed gets what was chosen
 * @param {() => boolean} [config.isActive] as for `createAdd`. What is chosen while it is false, such
 *   as in a dialog that outlived the session, is not added
 * @param {AbortSignal} [config.signal] ends the listening
 * @returns {{pickFiles: () => void, pickFolder: () => void}}
 */
export function createPickers({root, feed, isActive = () => true, signal}) {
  const picker = (kind) => {
    const input = root.querySelector(`[data-pick=${kind}]`);
    input.addEventListener("change", () => {
      if (isActive()) handOver(() => feed.addFiles(input.files));
      // So that the same file can be chosen again.
      input.value = "";
    }, {signal});
    return () => input.click();
  };
  return {pickFiles: picker("files"), pickFolder: picker("folder")};
}

/**
 * Answers the entries for adding, takes drops and pastes while `isActive`, and
 * says what was added. It listens on the window until `signal` ends it.
 *
 * @param {object} config
 * @param {HTMLElement} config.root the element of `AddTools`
 * @param {object} config.texts `AddTexts` of the catalog
 * @param {object} config.feed
 * @param {(files: File[]) => void} config.feed.addFiles gets the pictures of the clipboard
 * @param {(dataTransfer: DataTransfer) => void} config.feed.addDropped called within the event
 * @param {{pickFiles: () => void, pickFolder: () => void}} config.host
 * @param {Pick<ReturnType<typeof import("./toasts.js").createToasts>, "add">} config.toasts
 * @param {() => boolean} config.isActive whether the user can add now, which is on the waiting and
 *   transfer screens
 * @param {() => string} config.peerName of the other device, empty while there is none
 * @param {(text: string, pasteThere?: boolean) => void} config.openText opens the text sheet with
 *   this text. With `pasteThere` the sheet asks the user to paste there
 * @param {AbortSignal} [config.signal] ends the listening, before another one is created
 */
export function createAdd({root, texts, feed, host, toasts, isActive, peerName, openText, signal}) {
  const overlay = root.querySelector("[data-part=overlay]");
  const destination = overlay.querySelector("[data-part=destination]");
  // What is dragged from within the page, such as a picture of it.
  let dragged;
  // Where the drag is.
  let entered;
  let replaying = false;

  if (!canPickFolders()) {
    for (const entry of document.querySelectorAll("[data-add=folder]")) entry.hidden = true;
  }

  // A node that left the page sends no dragend.
  const isForeign = ({dataTransfer}) => !dragged?.isConnected && hasFiles(dataTransfer);

  // The browser would open what is dropped, also a link or a text. Only a text
  // field may take what is not a file.
  function takeOver(event) {
    if (hasFiles(event.dataTransfer) || !isTextField(event.target)) event.preventDefault();
  }

  function drag(event) {
    takeOver(event);
    const canAdd = isForeign(event) && isActive();
    if (event.defaultPrevented) event.dataTransfer.dropEffect = canAdd ? "copy" : "none";
    const name = peerName();
    destination.textContent = name ? fill(texts.dropPeer, {name}) : texts.dropWaiting;
    overlay.togglePopover(canAdd);
  }

  function drop(event) {
    takeOver(event);
    overlay.togglePopover(false);
    if (isForeign(event) && isActive()) handOver(() => feed.addDropped(event.dataTransfer));
  }

  function paste(event) {
    const {target, clipboardData} = event;
    if (!isActive() || isTextField(target)) return;
    const text = clipboardData.getData("text/plain");
    const files = hasFiles(clipboardData) && !(text && isCopiedText(clipboardData.types));
    if (!files && !text) return;
    // The sheet may take the focus, and the text must not arrive there twice.
    event.preventDefault();
    if (files) handOver(() => feed.addDropped(clipboardData));
    else openText(text);
  }

  async function pasteClipboard() {
    const pictures = [];
    let text = "";
    try {
      for (const item of await navigator.clipboard.read()) {
        const type = item.types.find((each) => each.startsWith("image/"));
        if (type && !isCopiedText(item.types)) {
          const name = `image.${type.slice("image/".length).split("+")[0]}`;
          pictures.push(new File([await item.getType(type)], name, {type}));
        } else if (item.types.includes("text/plain")) {
          text ||= await (await item.getType("text/plain")).text();
        }
      }
    } catch {
      // Refused, or the browser cannot read the clipboard.
    }
    // The session can end while the browser asks for the permission.
    if (!isActive()) return;
    if (pictures.length > 0) handOver(() => feed.addFiles(pictures));
    else openText(text, !text);
  }

  const listen = (type, listener) => addEventListener(type, listener, {signal});
  listen("dragstart", ({target, defaultPrevented}) => {
    // A cancelled drag sends no dragend.
    if (!defaultPrevented) dragged = target;
  });
  listen("dragend", () => { dragged = undefined; });
  listen("dragenter", (event) => {
    entered = event.target;
    drag(event);
  });
  listen("dragover", drag);
  // The next element is entered before the last one is left. So the drag is gone
  // when it leaves the element that it entered last.
  listen("dragleave", ({target}) => {
    if (target === entered) overlay.togglePopover(false);
  });
  listen("drop", drop);
  listen("paste", paste);

  return {
    /**
     * An entry for adding was activated. It has to be called within the click.
     *
     * @param {"files" | "folder" | "text" | "paste"} kind
     */
    add(kind) {
      switch (kind) {
        case "files":
          return host.pickFiles();
        case "folder":
          return host.pickFolder();
        case "text":
          return openText("");
        case "paste":
          return pasteClipboard();
      }
    },

    /** @param {FeedEvent} event */
    apply(event) {
      switch (event.type) {
        case "reset":
          replaying = true;
          break;
        case "resetEnd":
          replaying = false;
          break;
        case "ownItem":
          // A file that replaces a changed one was not added by the user.
          if (replaying || event.kind !== "file" || event.replaces) break;
          toasts.add({kind: "success", group: "added", text: (count) => plural(count, texts.addedFiles)});
          break;
        case "addedProblem":
          toasts.add({
            // Not by addedId, because each loose file has its own.
            group: `addedProblem ${event.reason}`,
            // A watched folder that is only scanned still sends its files.
            kind: event.reason === "watch" ? "info" : "error",
            text: (count) => (count === 1
              ? fill(wordsFor(texts.added, event.reason), {path: event.path})
              : fill(wordsFor(texts.addedMany, event.reason), {n: count})),
          });
          break;
      }
    },
  };
}
