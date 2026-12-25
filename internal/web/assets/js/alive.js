// What a browser does with a page that is hidden, shown again or closed, and
// what keeps a phone's screen on.

/**
 * @typedef {object} Alive
 * @property {(running: boolean) => void} transfers states whether a transfer
 *   runs or waits; the screen is kept on while one does. It can be repeated.
 */

/**
 * Watches the page from now on. One return can be reported by several events,
 * so `onReturned` can be called several times in a row.
 *
 * @param {object} config
 * @param {() => void} config.onReturned the page was shown or resumed, or the
 *   browser is online again: check the connections now
 * @param {() => void} config.onHidden no timer may run from now on
 * @param {() => void} config.onClose the page is closed or reloaded. It can be
 *   shown again from the cache of the browser, and then `onReturned` follows.
 * @param {Document} [config.document]
 * @param {EventTarget} [config.window]
 * @param {{wakeLock?: WakeLock}} [config.navigator]
 * @returns {Alive}
 */
export function createAlive({
  onReturned,
  onHidden,
  onClose,
  document = globalThis.document,
  window = globalThis,
  navigator = globalThis.navigator,
}) {
  let wanted = false;
  let asking = false;
  /** @type {WakeLockSentinel | undefined} */
  let lock;

  function release() {
    lock?.release().catch(() => {});
    lock = undefined;
  }

  // The browser ends a lock by itself when the page is hidden.
  async function hold() {
    if (!wanted || asking || lock?.released === false || document.visibilityState !== "visible") return;
    asking = true;
    try {
      lock = await navigator.wakeLock?.request("screen");
    } catch {
      // A refusal changes nothing.
    }
    asking = false;
    if (!wanted) release();
  }

  function returned() {
    onReturned();
    void hold();
  }

  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "hidden") onHidden();
    else returned();
  });
  document.addEventListener("resume", returned);
  window.addEventListener("pageshow", returned);
  window.addEventListener("online", returned);
  // WebKit gives the first lock only within a tap, and a transfer can start
  // without one. Captured, so that no element can keep the tap to itself.
  document.addEventListener("click", () => void hold(), {capture: true});
  // Not beforeunload, which also asks a page that then stays.
  window.addEventListener("pagehide", () => onClose());

  return {
    transfers(running) {
      wanted = running;
      if (running) void hold();
      else release();
    },
  };
}
