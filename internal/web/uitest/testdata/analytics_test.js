import {startAnalytics} from "../ui/analytics.js";
import {equal} from "../harness/assert.js";

// A window that only records what is added to its head.
function page(referrer = "") {
  const scripts = [];
  return {
    scripts,
    location: {origin: "https://drop.example"},
    document: {referrer, createElement: () => ({}), head: {append: (script) => scripts.push(script)}},
  };
}

// The calls of gtag, without the time.
const calls = ({dataLayer}) => dataLayer.map((entry) => [...entry]).map(([name, ...rest]) =>
  name === "js" ? [name] : [name, ...rest]);

export const tests = {
  withoutAnIdentifier() {
    for (const id of ["", undefined]) {
      const target = page();
      startAnalytics(id, {window: target});
      equal([target.scripts, target.dataLayer, target.gtag], [[], undefined, undefined]);
    }
  },

  loadsOnce() {
    const target = page();
    startAnalytics("G-TEST", {window: target});
    startAnalytics("G-TEST", {window: target});
    equal(target.scripts, [{async: true, src: "https://www.googletagmanager.com/gtag/js?id=G-TEST"}]);
    equal(calls(target), [
      ["consent", "default", {ad_storage: "denied", ad_user_data: "denied", ad_personalization: "denied"}],
      ["js"],
      ["config", "G-TEST", {page_location: "https://drop.example", page_title: "Drop"}],
    ]);
    // gtag.js ignores arrays.
    equal(Object.prototype.toString.call(target.dataLayer[0]), "[object Arguments]");
  },

  referrerWithoutItsPath() {
    for (const [referrer, sent] of [
      ["https://drop.example/?c=4821", "https://drop.example"],
      ["https://drop.example:8443#4821", "https://drop.example:8443"],
      ["android-app://com.google.android.gm/", "android-app://com.google.android.gm"],
    ]) {
      const target = page(referrer);
      startAnalytics("G-TEST", {window: target});
      equal(calls(target)[2][2].page_referrer, sent);
    }
  },
};
