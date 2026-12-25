// The kind of this device, for its default name and its icon.

/**
 * @typedef {"androidPhone" | "androidTablet" | "iPhone" | "iPad" | "windows" | "mac" | "linux" |
 *   "chromebook" | "other"} DeviceKind
 */

/**
 * @param {Pick<Navigator, "userAgent" | "maxTouchPoints">} browser
 * @returns {DeviceKind}
 */
export function deviceKind({userAgent, maxTouchPoints}) {
  const has = (word) => userAgent.includes(word);
  if (has("iPhone") || has("iPod")) return "iPhone";
  // An iPad says by default that it is a Mac, and no Mac has a touch screen.
  if (has("iPad") || (has("Macintosh") && maxTouchPoints > 1)) return "iPad";
  if (has("Android")) return has("Mobile") ? "androidPhone" : "androidTablet";
  if (has("Windows")) return "windows";
  if (has("Macintosh")) return "mac";
  if (has("CrOS")) return "chromebook";
  return has("Linux") ? "linux" : "other";
}

/**
 * Whether the system can stop a page in the background, as phones and tablets do.
 *
 * @param {DeviceKind} kind
 */
export const isHandheld = (kind) => ["androidPhone", "androidTablet", "iPhone", "iPad"].includes(kind);
