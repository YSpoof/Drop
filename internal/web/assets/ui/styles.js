// Loads a page again that lost a stylesheet on the way, before it starts.

const key = "reloadedForStyles";

// After a failure Chrome keeps a sheet that cannot be read, and Firefox one
// without rules. Without a sheet the stylesheet is still on its way.
function hasRules({sheet}) {
  try {
    return sheet.cssRules.length > 0;
  } catch {
    return false;
  }
}

/**
 * Loads the page again when a stylesheet of the site failed, once until all have
 * arrived. Only for a page that has not started, which has nothing to lose.
 *
 * @returns {Promise<boolean>} whether the page is being replaced, so it must not start
 */
export async function reloadForStyles() {
  const links = Array.from(document.head.querySelectorAll("link[rel=stylesheet]"))
    .filter(({href}) => href.startsWith(location.origin + "/"));
  const haveArrived = () => links.every(hasRules);
  // WebKit runs modules while stylesheets are on their way. The load event waits for them.
  if (!haveArrived() && document.readyState !== "complete") {
    const {promise, resolve} = Promise.withResolvers();
    addEventListener("load", resolve, {once: true});
    await promise;
  }
  try {
    if (haveArrived()) {
      sessionStorage.removeItem(key);
      return false;
    }
    if (sessionStorage.getItem(key) !== null) return false;
    sessionStorage.setItem(key, "");
  } catch {
    return false; // Without the mark the page could be loaded again without end.
  }
  location.reload();
  return true;
}
