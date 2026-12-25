// The developer mode: the taps on the logo that switch it, and what the console
// of the browser shows of the feed while it is on.

const neededTaps = 5;
const tapsMillis = 2000;
// More taps of the same burst must not switch it off again.
const pauseMillis = 500;
// What a session is protected by, and what the user wrote.
const secrets = ["code", "text"];

const withoutSecrets = (message) =>
  Object.fromEntries(Object.entries(message).map(([key, value]) => [key, secrets.includes(key) ? "hidden" : value]));

/**
 * @param {object} config
 * @param {Pick<ReturnType<typeof import("./store.js").createStore>, "values" | "save">} config.store
 * @param {() => number} config.now milliseconds
 * @param {(isOn: boolean) => void} config.onSwitch
 */
export function createDeveloperMode({store, now, onSwitch}) {
  let taps = [];
  let lastTap = -Infinity;

  const isOn = () => store.values().developer;

  function turn(on) {
    taps = [];
    store.save({developer: on});
    onSwitch(on);
  }

  return {
    /** A tap on the logo: the fifth within 2 seconds turns the mode on, and one turns it off. */
    tap() {
      const at = now();
      const isBurst = at - lastTap < pauseMillis;
      lastTap = at;
      if (isOn()) {
        if (!isBurst) turn(false);
        return;
      }
      taps = [...taps.filter((tap) => at - tap <= tapsMillis), at];
      if (taps.length === neededTaps) turn(true);
    },

    /**
     * @param {"event" | "command"} kind
     * @param {{type: string, [field: string]: any}} message
     */
    log(kind, message) {
      if (isOn()) console.log(`drop ${kind}`, withoutSecrets(message));
    },
  };
}
