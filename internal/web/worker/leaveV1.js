// The worker at /service-worker.js, the address of the worker of v1. A browser
// that still shows the stored v1 looks for a new worker only there, so this file
// is served without an end date. It deletes the stores of v1 and loads the open
// pages of v1 again. It has no fetch handler, so every page then comes from the
// network. The page of v2 registers its own worker, which replaces this one.
//
// v1 registered a module, and older builds of it perhaps a classic script. This
// file works as both, so it has no import and no export.

const answerTime = 1000;

self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (event) => event.waitUntil(leave()));

async function leave() {
  const names = await caches.keys();
  await Promise.all(names.filter((name) => name.startsWith("drop-")).map((name) => caches.delete(name)));
  await self.clients.claim();
  const pages = await self.clients.matchAll({ type: "window" });
  await Promise.all(
    pages.map(async (page) => {
      if (!hasCode(page) && !(await isV2(page))) loadAgain(page);
    }),
  );
}

/** Tells a share link of v2, whose page may be too busy to answer in time. */
function hasCode(page) {
  return new URL(page.url).searchParams.has("c");
}

/** Asks a page. ui/answer.js answers in v2, and nothing answers in v1. */
function isV2(page) {
  const { promise, resolve } = Promise.withResolvers();
  const { port1, port2 } = new MessageChannel();
  port1.onmessage = () => resolve(true);
  setTimeout(resolve, answerTime, false);
  page.postMessage("isV2", [port2]);
  return promise;
}

// Browsers hold the navigation until activate has finished. So nothing may wait
// for it here, or the worker waits for itself and the tab hangs.
function loadAgain(page) {
  const { pathname, search } = new URL(page.url);
  page.navigate(pathname === "/" ? "/" + search : "/").catch(() => {});
}
