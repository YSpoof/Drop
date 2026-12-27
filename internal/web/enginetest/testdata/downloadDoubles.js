// What the tests of downloads share: stand-ins for the browser around
// js/download.js, and content that tells every byte by its place.

import {createDownloads} from "../js/download.js";
import {createClock, turn} from "./memLink.js";

export const kib = 1024;
export const mib = 1024 * kib;

export function pause(milliseconds = 0) {
  const {promise, resolve} = Promise.withResolvers();
  setTimeout(resolve, milliseconds);
  return promise;
}

// Time for the messages that are on their way.
async function deliver() {
  for (let i = 0; i < 3; i++) await turn();
  await pause(5);
}

/** Waits in real time, because messages and locks do not follow the clock. */
export async function until(condition) {
  while (!condition()) await pause(1);
}

/** A part of the file whose 32-bit words count up from 0. Both ends are even to 4. */
export function content(from, to) {
  const words = new Uint32Array((to - from) / 4);
  for (let i = 0; i < words.length; i++) words[i] = from / 4 + i;
  return new Uint8Array(words.buffer);
}

/** The state of a promise, which can be read at once. */
export function watch(promise) {
  const seen = {state: "pending", ends: 0};
  const end = (state) => {
    seen.state = state;
    seen.ends++;
  };
  promise.then(() => end("done"), (error) => end(error.reason ?? String(error)));
  return seen;
}

/** A page with the given worker as its controller, null for none. */
export function createPage(worker) {
  const clock = createClock();
  const serviceWorker = Object.assign(new EventTarget(), {
    controller: worker,
    ready: Promise.withResolvers().promise,
  });
  const window = new EventTarget();
  let frame;
  const page = {
    /** The addresses that the page opened in a frame. */
    opened: [],
    /** How many frames are in the page. */
    frames: 0,
    /** The links that were clicked. */
    links: [],
    serviceWorker,
    /** What the page was told about its mode. */
    modes: [],
    /** Passes time, with a moment for the messages at each timer. */
    pass: (milliseconds) => clock.pass(milliseconds, deliver),
    control(next) {
      serviceWorker.controller = next;
      serviceWorker.dispatchEvent(new Event("controllerchange"));
    },
    /** The newest frame loads a document, null for one that the page cannot read. */
    load(contentDocument) {
      frame.contentDocument = contentDocument;
      frame.onload?.();
    },
    hide: () => window.dispatchEvent(new Event("pagehide")),
  };
  const document = {
    createElement: () => ({
      click() {
        page.links.push(this);
      },
      remove: () => page.frames--,
    }),
    body: {
      append(element) {
        frame = element;
        page.opened.push(frame.src);
        page.frames++;
      },
    },
  };
  page.timers = clock.timers;
  page.downloads = createDownloads({serviceWorker, document, window, timers: clock.timers,
    onMode: (mode) => page.modes.push(mode)});
  return page;
}
