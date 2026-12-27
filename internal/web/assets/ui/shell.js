// The bridge between the scripts and the templates: the module that sends and
// hears its events (transferNotices.js also hears drop:desktop, from its import on). Go names the fields of a detail with a capital letter,
// and internal/web/shell.go holds the structs.

/** @typedef {import("./sessionState.js").Session & {shareLink: string}} ShellSession */
/** @typedef {{toSend: number, toSendTexts: number, unfinished: number, unsaved: number}} Counts */
/**
 * @typedef {{name: string, autoDownload: boolean, notify: boolean, notifyBlocked: boolean,
 *   setupDone: boolean, donationDue: boolean, developer: boolean}} Settings
 */
/** @typedef {{sentFiles: number, sentSize: string, receivedFiles: number, receivedSize: string}} Stats */
/**
 * @typedef {{missing: string[], defaultName: string, installWay: import("./install.js").Way,
 *   installed: boolean, phone: boolean, canNotify: boolean}} Browser
 */

/**
 * What the user does in the shell. Each one runs within the event of the user,
 * so it may open a dialog, save a file or ask for a permission.
 *
 * @typedef {object} ShellHandlers
 * @property {() => void} host
 * @property {(code: string) => void} join
 * @property {() => void} leave the way home
 * @property {() => void} retry joins with the last code
 * @property {() => void} typed the code field changed below a failure
 * @property {(text: string) => void} sendText
 * @property {(settings: Settings) => void} saveSettings
 * @property {() => void} resetStats
 * @property {() => void} donationClosed
 * @property {() => void} saveAll the finished files on the home screen
 * @property {(which: "toSend" | "received") => void} discardAll
 * @property {(id: number) => void} toastAction
 * @property {(hold: {id: number, by: import("./toasts.js").Hold, held: boolean}) => void} toastHold
 *   the pointer or the focus is on a message, or has left it
 * @property {(name: string) => void} notice shows a message of the catalog
 * @property {() => void} install
 * @property {() => void} reload
 * @property {() => void} logo
 */

const heard = [
  "host", "join", "leave", "retry", "typed", "sendText", "saveSettings", "resetStats", "donationClosed", "saveAll",
  "discardAll", "toastAction", "toastHold", "notice", "install", "reload", "logo",
];

// The shell refuses a detail with more than 65,536 characters of JSON, where a
// character of a text can take 6.
const partLength = 10_000;

function renameKeys(value, rename) {
  if (Array.isArray(value)) return value.map((each) => renameKeys(each, rename));
  if (typeof value !== "object" || value === null) return value;
  return Object.fromEntries(Object.entries(value).map(([key, field]) => [rename(key[0]) + key.slice(1), field]));
}

const toGo = (value) => renameKeys(value, (letter) => letter.toUpperCase());
const fromGo = (value) => renameKeys(value, (letter) => letter.toLowerCase());

/**
 * Hears the shell, and returns the functions that send to it. Every detail holds
 * all fields of its type and no other one, or the shell refuses it.
 *
 * @param {Partial<ShellHandlers>} handlers
 */
export function createShell(handlers) {
  for (const name of heard) {
    addEventListener(`drop:${name}`, ({detail}) => handlers[name]?.(fromGo(detail)));
  }
  addEventListener("drop:mismatch", ({detail}) => reportError(new TypeError(`drop:${detail}`)));

  const sender = (name) => (value) => {
    dispatchEvent(new CustomEvent(`drop:${name}`, {detail: toGo(value)}));
  };
  const sendSheet = sender("sheet");
  return {
    /** @type {(session: ShellSession) => void} */
    session: sender("session"),
    /** @type {(counts: Counts) => void} */
    counts: sender("counts"),
    /** @type {(settings: Settings) => void} */
    settings: sender("settings"),
    /** @type {(stats: Stats) => void} */
    stats: sender("stats"),
    /** @type {(browser: Browser) => void} */
    browser: sender("browser"),
    /** @type {(toasts: import("./toasts.js").Toast[]) => void} */
    toasts: sender("toasts"),
    /**
     * Opens a sheet. The shell joins the parts of a long text.
     *
     * @param {{name: string, text: string, pasteThere: boolean}} sheet
     */
    sheet({text, ...sheet}) {
      const whole = text.toWellFormed();
      let from = 0;
      do {
        let to = from + partLength;
        // Not between the two halves of a character.
        if (whole.codePointAt(to - 1) > 0xffff) to--;
        sendSheet({...sheet, text: whole.slice(from, to)});
        from = to;
      } while (from < whole.length);
    },
  };
}

/**
 * What the page knows about the desktop app that it belongs to. `internal/web/desktop.go` holds the
 * struct.
 *
 * @typedef {{window: "app" | "tab" | "", platform: string, siteOrigin: string, downloadDir: string,
 *   downloadDirSet: boolean, downloadDirOk: boolean, menuEntry: "added" | "missing" | "",
 *   updateLink: string, folders: {id: string, name: string}[],
 *   away: "" | "connectionLost" | "appEnded" | "quitting" | "detached"}} Desktop
 */

/**
 * The part of the bridge that only the page of the desktop app has. It works before `createShell`.
 *
 * @param {(command: {type: string, id: string, on: boolean}) => void} onCommand
 * @returns {(desktop: Desktop) => void}
 */
export function connectDesktop(onCommand) {
  addEventListener("drop:desktopCommand", ({detail}) => onCommand(fromGo(detail)));
  return (desktop) => {
    const detail = toGo({...desktop, folders: toGo(desktop.folders)});
    dispatchEvent(new CustomEvent("drop:desktop", {detail}));
  };
}
