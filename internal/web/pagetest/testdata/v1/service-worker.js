// The install, activate and fetch code of the worker of v1
// (frontend/src/service-worker/index.ts), without downloads and shares.
const CACHE_NAME = "drop-1766600000000";
const ASSETS = ["/_app/immutable/app.js", "/_app/immutable/app.css", "/manifest.json", "/"];

self.addEventListener("install", (event) => {
  self.skipWaiting();
  event.waitUntil(caches.open(CACHE_NAME).then((cache) => cache.addAll(ASSETS)));
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    (async () => {
      const keys = await caches.keys();
      await Promise.all(keys.filter((key) => key !== CACHE_NAME).map((key) => caches.delete(key)));
      await self.clients.claim();
    })(),
  );
});

self.addEventListener("message", (event) => {
  if (event.data?.type === "claim") event.waitUntil(self.clients.claim());
});

self.addEventListener("fetch", (event) => {
  const { request } = event;
  const url = new URL(request.url);
  if (request.method !== "GET") return;
  if (url.protocol !== "http:" && url.protocol !== "https:") return;

  event.respondWith(
    (async () => {
      const cached = await caches.match(request, { cacheName: CACHE_NAME });
      if (cached) return cached;

      try {
        return await fetch(request);
      } catch {
        if (request.mode === "navigate") {
          const fallback = await caches.match("/", { cacheName: CACHE_NAME });
          if (fallback) return fallback;
        }
        return Response.error();
      }
    })(),
  );
});
