import {createInstall} from "../ui/install.js";
import {equal} from "../harness/assert.js";

const webKit = "AppleWebKit/605.1.15 (KHTML, like Gecko)";
const iPhone = `Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) ${webKit}`;

const agents = {
  computer: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/140.0 Safari/537.36",
  android: "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 Chrome/140.0 Mobile Safari/537.36",
  androidFirefox: "Mozilla/5.0 (Android 14; Mobile; rv:143.0) Gecko/143.0 Firefox/143.0",
  iphone: `${iPhone} Version/18.0 Mobile/15E148 Safari/604.1`,
  iosChrome: `${iPhone} CriOS/140.0 Mobile/15E148 Safari/604.1`,
  iosFirefox: `${iPhone} FxiOS/143.0 Mobile/15E148 Safari/605.1.15`,
  iosEdge: `${iPhone} EdgiOS/140.0 Mobile/15E148 Safari/605.1.15`,
  mac: `Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) ${webKit} Version/18.0 Safari/605.1.15`,
  iosInstagram: `${iPhone} Mobile/15E148 Instagram 300.0.0.0 (iPhone15,2; iOS 18_0) Safari/604.1`,
  iosFacebook: `${iPhone} Mobile/15E148 Safari/604.1 [FBAN/FBIOS;FBAV/500.0]`,
  iosTikTok: `${iPhone} Version/18.0 Mobile/15E148 Safari/604.1 musical_ly_43.9.0 BytedanceWebview/d8a21c6`,
  webView: "Mozilla/5.0 (Linux; Android 10; K; wv) AppleWebKit/537.36 Version/4.0 Chrome/140.0 Mobile Safari/537.36",
  linuxFirefox: "Mozilla/5.0 (X11; Linux x86_64; rv:143.0) Gecko/20100101 Firefox/143.0",
  windowsFirefox: "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:143.0) Gecko/20100101 Firefox/143.0",
};

function setup({agent = "computer", touchPoints = 0, standalone, display = false} = {}) {
  const page = new EventTarget();
  const media = Object.assign(new EventTarget(), {matches: display});
  page.matchMedia = (query) => (query === "(display-mode: standalone)" ? media : null);
  const changes = {count: 0};
  const install = createInstall({
    window: page,
    navigator: {userAgent: agents[agent], maxTouchPoints: touchPoints, standalone},
    onChange: () => changes.count++,
  });
  return {page, media, changes, install};
}

// A prompt event as the browser fires it, with the answer of the user.
function offer(page, outcome = "accepted") {
  const event = Object.assign(new Event("beforeinstallprompt", {cancelable: true}), {
    prompts: 0,
    prompt: async () => void event.prompts++,
    userChoice: Promise.resolve({outcome}),
  });
  page.dispatchEvent(event);
  return event;
}

const state = ({install}) => [install.way(), install.installed()];

// Each of these browsers without a prompt gets this way.
function ways(names, way, touchPoints = 0) {
  for (const agent of names) equal([agent, ...state(setup({agent, touchPoints}))], [agent, way, false]);
}

export const tests = {
  async install() {
    const target = setup();
    const event = offer(target.page);
    equal([event.defaultPrevented, target.changes.count, ...state(target)], [true, 1, "prompt", false]);
    const answer = target.install.prompt();
    // The dialog opens while the click is handled.
    equal(event.prompts, 1);
    equal(await answer, true);
    equal([target.changes.count, ...state(target)], [2, "menu", false]);
    equal([await target.install.prompt(), event.prompts], [false, 1]);
  },

  async dismissedDialog() {
    const target = setup();
    offer(target.page, "dismissed");
    equal(await target.install.prompt(), false);
    // The browser can offer it again.
    offer(target.page);
    equal(state(target), ["prompt", false]);
  },

  async rejectedPrompt() {
    const target = setup();
    const event = offer(target.page);
    event.prompt = () => Promise.reject(new DOMException("no click", "NotAllowedError"));
    equal(await target.install.prompt(), false);
    equal(state(target), ["menu", false]);
  },

  async browserWithoutAPrompt() {
    ways(["computer", "android", "androidFirefox", "mac"], "menu");
    equal(await setup().install.prompt(), false);
  },

  iPhone() {
    ways(["iphone", "iosChrome", "iosFirefox", "iosEdge"], "ios", 5);
  },

  iPadThatSaysItIsAMac() {
    ways(["mac"], "ios", 5);
  },

  browserInsideAnApp() {
    ways(["iosInstagram", "iosFacebook", "iosTikTok"], "", 5);
    ways(["webView"], "");
  },

  firefoxOnAComputer() {
    ways(["linuxFirefox", "windowsFirefox"], "");
  },

  alreadyInstalled() {
    equal(state(setup({display: true})), ["", true]);
    equal(state(setup({agent: "iphone", standalone: true})), ["", true]);
  },

  installedWhileThePageIsOpen() {
    const target = setup();
    offer(target.page);
    target.page.dispatchEvent(new Event("appinstalled"));
    equal([target.changes.count, ...state(target)], [2, "", true]);
    // Removed again, the browser offers it.
    offer(target.page);
    equal(state(target), ["prompt", false]);
  },

  displayModeChanges() {
    const target = setup();
    target.media.matches = true;
    target.media.dispatchEvent(new Event("change"));
    equal([target.changes.count, ...state(target)], [1, "", true]);
  },

  // The real window and navigator, which the other tests replace.
  realBrowser() {
    equal(state({install: createInstall()}), ["menu", false]);
  },
};
