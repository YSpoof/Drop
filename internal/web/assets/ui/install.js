// The installation of the page as an app, and what the install sheet offers.

/**
 * How the page can be installed: "prompt" with the browser's dialog, "ios" with
 * the share button, "menu" with the browser's menu, or "" when it already runs
 * as an installed app or this browser gets no steps.
 *
 * @typedef {"prompt" | "ios" | "menu" | ""} Way
 */

// TikTok sends the Version/ of Safari too.
const tikTok = /musical_ly|trill_|BytedanceWebview/;
// The browsers of iOS that add to the home screen: Safari, Chrome, Firefox and
// Edge. The browser inside an app, such as that of Instagram, names none.
const iosBrowser = /Version\/|CriOS|FxiOS|EdgiOS/;

// An iPad says by default that it is a Mac.
function isIos({userAgent, maxTouchPoints}) {
  return /iPhone|iPad|iPod/.test(userAgent) || (userAgent.includes("Macintosh") && maxTouchPoints > 1);
}

// The way of a browser that offers no dialog.
function wayByHand(browser) {
  const {userAgent} = browser;
  if (isIos(browser)) return iosBrowser.test(userAgent) && !tikTok.test(userAgent) ? "ios" : "";
  // The view inside an Android app cannot install.
  if (userAgent.includes("; wv)")) return "";
  // Firefox on a computer has no entry for it in its menu.
  return userAgent.includes("Firefox/") && !userAgent.includes("Android") ? "" : "menu";
}

/**
 * Keeps the browser's offer to install the page. Create it before the page has
 * loaded, or the offer is missed.
 *
 * @param {object} [config]
 * @param {Window} [config.window]
 * @param {Pick<Navigator, "userAgent" | "maxTouchPoints"> & {standalone?: boolean}} [config.navigator]
 * @param {() => void} [config.onChange] runs when way() or installed() changes
 */
export function createInstall({window: page = window, navigator: browser = page.navigator, onChange = () => {}} = {}) {
  const display = page.matchMedia("(display-mode: standalone)");
  let offer = null;
  let added = false;

  // Home screen apps of iOS tell it through the navigator.
  const installed = () => added || display.matches || browser.standalone === true;

  page.addEventListener("beforeinstallprompt", (event) => {
    event.preventDefault(); // No banner of the browser.
    offer = event;
    added = false;
    onChange();
  });
  page.addEventListener("appinstalled", () => {
    offer = null;
    added = true;
    onChange();
  });
  display.addEventListener("change", onChange);

  return {
    installed,
    /** @returns {Way} */
    way() {
      if (installed()) return "";
      return offer ? "prompt" : wayByHand(browser);
    },
    /**
     * Shows the browser's dialog. Call it while the user's click is handled.
     *
     * @returns {Promise<boolean>} true when the user accepted
     */
    async prompt() {
      const event = offer;
      if (!event) return false;
      offer = null; // The browser takes each offer once.
      const shown = event.prompt();
      onChange();
      try {
        await shown;
        return (await event.userChoice).outcome === "accepted";
      } catch {
        return false; // For example when the click is too long ago.
      }
    },
  };
}
