// The measurement of page visits with Google Analytics. No measured address or
// title holds a code, so the caller removes it from the address first.

/**
 * Loads the measurement script, once for a page. Without an identifier, nothing
 * happens at all.
 *
 * @param {string | undefined} id of the Analytics property
 * @param {object} [config]
 * @param {Window & {dataLayer?: unknown[], gtag?: Function}} [config.window]
 * @param {string} [config.host] the origin of the script
 */
export function startAnalytics(id, {window: page = window, host = "https://www.googletagmanager.com"} = {}) {
  if (!id || page.gtag) return;
  const {document, location} = page;
  page.dataLayer ??= [];
  // gtag.js takes arguments objects only, not arrays.
  page.gtag = function () {
    page.dataLayer.push(arguments);
  };
  // Nothing for advertising. The tag can also look for e-mail addresses in the
  // page, which holds received texts: "user-provided data collection" has to be
  // off in the settings of the Analytics property as well.
  page.gtag("consent", "default", {ad_storage: "denied", ad_user_data: "denied", ad_personalization: "denied"});
  page.gtag("js", new Date());
  // A page of this origin can have led here from an address with a code, so only
  // scheme and host stay. An Android app has no origin that URL would give.
  const from = document.referrer.match(/^[^:]+:\/\/[^/?#]*/)?.[0];
  page.gtag("config", id, {page_location: location.origin, page_title: "Drop", ...(from && {page_referrer: from})});
  const script = document.createElement("script");
  script.async = true;
  script.src = `${host}/gtag/js?id=${encodeURIComponent(id)}`;
  document.head.append(script);
}
