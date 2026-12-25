// Files that Android shared to the app. worker/serviceWorker.js stores them, and
// names the store, its headers and its lock alike.

const shareStore = "dropShare";
const shareLifetime = 24 * 60 * 60 * 1000;

/**
 * Hands the shared files that no page has read yet to add, in their order, and
 * deletes the stored copies once add has finished. When add fails, they stay for
 * the next page. Files older than 24 hours are deleted unread. Without a store,
 * as in a private window, there are no files.
 *
 * @param {(files: File[]) => unknown} add not called without files; may return a
 *   promise
 * @returns {Promise<number>} how many files were added
 */
export async function addShared(add) {
  const known = await globalThis.caches?.has(shareStore).catch(() => false);
  if (!known) return 0;
  // The worker holds the lock while it stores a share, another tab while it reads.
  return navigator.locks.request(shareStore, () => readStore(add));
}

async function readStore(add) {
  const store = await caches.open(shareStore);
  const entries = await store.keys();
  const files = [];
  for (const entry of entries) {
    const response = await store.match(entry);
    if (Date.now() - Number(response.headers.get("X-Shared-At")) <= shareLifetime) files.push(await toFile(response));
  }
  if (files.length > 0) await add(files);
  await Promise.all(entries.map((entry) => store.delete(entry)));
  return files.length;
}

async function toFile(response) {
  const { headers } = response;
  return new File([await response.blob()], decodeURIComponent(headers.get("X-File-Name")), {
    type: headers.get("Content-Type") ?? "",
    lastModified: Number(headers.get("X-Shared-At")),
  });
}
