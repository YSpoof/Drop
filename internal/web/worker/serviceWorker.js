// The service worker of the web app. It keeps the files of its build, streams
// received files into downloads, takes the files that Android shares to the app,
// and answers a click on a notification. Pages always come from the network.
import { createDownloads, holdStreams } from "../worker/downloads.js";
import { buildFiles, publicFiles, version } from "./serviceWorkerBuild.js";

const buildStore = `dropWeb-${version}`;
const buildPaths = new Set([...buildFiles, ...publicFiles]);

// ui/shared.js reads this store and names it, its headers and its lock alike.
const shareStore = "dropShare";
const sharePath = "/web-share-catcher/";
const shareLifetime = 24 * 60 * 60 * 1000;
const maxSharedFiles = 500;
const maxSharedBytes = 4 * 1024 ** 3;

const downloads = createDownloads();
const activated = Promise.withResolvers();

self.addEventListener("install", (event) => event.waitUntil(install()));
self.addEventListener("activate", (event) => event.waitUntil(activate().finally(activated.resolve)));

async function install() {
  const store = await caches.open(buildStore);
  await store.addAll([...buildPaths]);
  // Firefox ends the streams of a worker that is replaced as finished files.
  await holdStreams(activated.promise);
  await self.skipWaiting();
}

async function activate() {
  const names = await caches.keys();
  const old = names.filter((name) => name !== buildStore && name !== shareStore);
  await Promise.all(old.map((name) => caches.delete(name)));
  // A setting of the registration, which an earlier worker may have turned on.
  await self.registration.navigationPreload?.disable();
  await self.clients.claim();
}

self.addEventListener("fetch", (event) => {
  const { method, url } = event.request;
  const { origin, pathname } = new URL(url);
  if (origin !== self.location.origin) return;
  if (method === "GET" && buildPaths.has(pathname)) event.respondWith(buildFile(event.request, pathname));
  if (method === "GET" && downloads.isDownload(pathname)) event.respondWith(downloads.answer(pathname));
  if (method === "POST" && pathname === sharePath) event.respondWith(receiveShare(event.request));
});

async function buildFile(request, pathname) {
  const stored = await caches.match(pathname, { cacheName: buildStore }).catch(() => undefined);
  return stored ?? fetch(request);
}

async function receiveShare(request) {
  try {
    const form = await request.formData();
    // A form without a chosen file sends one without name and content.
    const files = form.getAll("files").filter((file) => file instanceof File && (file.name !== "" || file.size > 0));
    await navigator.locks.request(shareStore, () => storeShare(files));
    return Response.redirect("/?shared=1", 303);
  } catch (error) {
    // Unread files of an earlier share may be there, so the address tells.
    console.warn("the shared files were not stored:", error);
    return Response.redirect("/?shared=failed", 303);
  }
}

async function storeShare(files) {
  const store = await caches.open(shareStore);
  const unread = await unreadShare(store);
  const bytes = files.reduce((sum, file) => sum + file.size, unread.bytes);
  if (unread.count + files.length > maxSharedFiles || bytes > maxSharedBytes) {
    throw new RangeError(`${unread.count + files.length} files with ${bytes} bytes are too many`);
  }
  const added = [];
  try {
    for (const file of files) {
      const address = sharePath + crypto.randomUUID();
      added.push(address);
      await store.put(address, sharedEntry(file));
    }
  } catch (error) {
    await Promise.all(added.map((address) => store.delete(address)));
    throw error;
  }
}

/** Counts what no page has read yet, and deletes what is too old to be read. */
async function unreadShare(store) {
  const unread = { count: 0, bytes: 0 };
  for (const request of await store.keys()) {
    const { headers } = await store.match(request);
    if (Date.now() - Number(headers.get("X-Shared-At")) > shareLifetime) {
      await store.delete(request);
      continue;
    }
    unread.count++;
    unread.bytes += Number(headers.get("X-File-Size"));
  }
  return unread;
}

function sharedEntry(file) {
  return new Response(file, {
    headers: {
      "Content-Type": file.type,
      "X-File-Name": encodeURIComponent(file.name.toWellFormed()),
      "X-File-Size": String(file.size),
      "X-Shared-At": String(Date.now()),
    },
  });
}

self.addEventListener("message", (event) => {
  const { data, ports, source } = event;
  // ui/notify.js puts the id of its window into the notification.
  if (data === "windowId") ports[0]?.postMessage(source.id);
  // The others come from js/download.js.
  switch (data?.type) {
    case "download":
      downloads.announce(data, ports[0]);
      break;
    case "keepalive":
      downloads.answerKeepalive();
      break;
    case "claim":
      // A page that was loaded past the worker has none until it is claimed.
      event.waitUntil(self.clients.claim());
      break;
  }
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  event.waitUntil(showWindow(event.notification.data?.windowId));
});

async function showWindow(id) {
  const page = id && (await self.clients.get(id));
  await (page ? page.focus() : self.clients.openWindow("/"));
}
