// The system notification at the end of the transfers. The caller decides when it
// appears, and gives its words.

const answerTime = 1000;

/**
 * Shows a system notification, which replaces the earlier one. A click on it
 * brings this page to the front. The service worker shows it when it answers
 * within 1 second, and the page itself otherwise.
 *
 * @param {string} title
 * @param {NotificationOptions} [options]
 * @returns {Promise<boolean>} false when the browser shows none: it has no
 *   notifications, the user has not allowed them, or it needs a service worker
 */
export async function notify(title, options = {}) {
  if (globalThis.Notification?.permission !== "granted") return false;
  const shown = { tag: "transfersEnded", ...options };
  const worker = await findWorker();
  try {
    if (worker) {
      await worker.registration.showNotification(title, { ...shown, data: { windowId: worker.windowId } });
      return true;
    }
    const notification = new Notification(title, shown);
    notification.onclick = () => {
      window.focus();
      notification.close();
    };
    return true;
  } catch {
    return false; // Chrome on Android refuses the constructor.
  }
}

/** The registration and the id of this window, or null without our worker. */
async function findWorker() {
  const { promise, resolve } = Promise.withResolvers();
  setTimeout(resolve, answerTime, null);
  askWorker(resolve).catch(() => resolve(null));
  return promise;
}

async function askWorker(resolve) {
  const registration = await navigator.serviceWorker.getRegistration("/");
  const { port1, port2 } = new MessageChannel();
  port1.onmessage = ({ data }) => resolve({ registration, windowId: data });
  registration.active.postMessage("windowId", [port2]);
}
