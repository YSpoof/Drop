// The page of download_test.go: it registers the service worker of the web app
// and streams made-up files through js/download.js.
import {createDownloads} from "../js/download.js";
import {content, kib, pause} from "./downloadDoubles.js";

// The address chooses the way without a service worker.
const downloads = createDownloads(location.search === "?memory" ? {serviceWorker: null} : {});
const sinks = new Map();

/** How each file ended, by its id: "done" or the reason of the failure. */
globalThis.ends = {};
globalThis.sent = {};
/** What the promise closed of each file said, by its id: null for a whole file. */
globalThis.closedAs = {};
/** How often another worker took over this page. */
globalThis.takeovers = 0;
globalThis.modeOf = () => downloads.mode;
globalThis.abortFile = (id) => sinks.get(id).abort();
/** Sends some more of a file that was sent with `hold`. */
globalThis.sendMore = (id) => sinks.get(id).write(content(0, 256 * kib));
/** Ends a file that was sent with `hold`, and notes its end. */
globalThis.endFile = (id) => note(id, sinks.get(id).end());

async function note(id, end) {
  try {
    await end;
    globalThis.ends[id] = "done";
  } catch (error) {
    globalThis.ends[id] = error.reason ?? String(error);
  }
}

// Not awaited: a registration waits for a worker that is being installed.
void navigator.serviceWorker.register("/worker/serviceWorker.js", {type: "module", scope: "/", updateViaCache: "none"});
const {active} = await navigator.serviceWorker.ready;
globalThis.controlledAtStart = navigator.serviceWorker.controller !== null;
while (active.state !== "activated") await pause(20);
navigator.serviceWorker.addEventListener("controllerchange", () => globalThis.takeovers++);
globalThis.ready = true;

/**
 * Sends one file and notes its end.
 *
 * @param {object} options
 * @param {string} options.id
 * @param {string} options.name
 * @param {number} options.size the announced size
 * @param {number} [options.bytes] how many bytes are sent, the size by default
 * @param {boolean} [options.hold] whether the file is left without an end
 * @param {number} [options.every] the pause between two chunks in ms
 * @param {number} [options.stall] one pause of so many ms after the first half
 */
globalThis.sendFile = async ({id, name, size, bytes = size, hold = false, every = 0, stall = 0}) => {
  let sink;
  try {
    sink = await downloads.open({name, size});
    sinks.set(id, sink);
    void sink.closed.then((reason) => (globalThis.closedAs[id] = reason ?? null));
    for (let at = 0; at < bytes; at += 256 * kib) {
      const to = Math.min(at + 256 * kib, bytes);
      await sink.write(content(at, to));
      globalThis.sent[id] = to;
      if (every) await pause(every);
      if (stall && at < bytes / 2 && to >= bytes / 2) await pause(stall);
    }
  } catch (error) {
    globalThis.ends[id] = error.reason ?? String(error);
    return;
  }
  if (!hold) await note(id, sink.end());
};
