// The entry of the page inside the desktop app: its feed, store and host come
// from the app, over one WebSocket.

import {createDesktopFeed} from "./desktopFeed.js";
import {tellFailures} from "./desktopNotices.js";
import {connectDesktopShell} from "./desktopShell.js";
import {addShowInFolder} from "./desktopTrays.js";
import {shellReady, start} from "./start.js";

async function firstState(feed) {
  const {promise, resolve} = Promise.withResolvers();
  const leave = feed.subscribe(({type}) => {
    if (type === "resetEnd") resolve();
  });
  await promise;
  leave();
}

// New files are followed also in a folder that the system cannot watch, so the
// page says nothing about it.
const withoutWatchProblems = (feed) => ({
  ...feed,
  subscribe: (listener) => feed.subscribe((event) => {
    if (event.type !== "addedProblem" || event.reason !== "watch") listener(event);
  }),
});

async function startPage() {
  document.documentElement.dataset.desktop = "";
  const {feed, store, host} = createDesktopFeed();
  await shellReady();
  connectDesktopShell({feed, openLink: host.openLink});
  // Before it, the store does not know whether the first run is over.
  await firstState(feed);
  const {toasts, model} = await start({feed: withoutWatchProblems(feed), store, host});
  addShowInFolder({model, send: feed.send});
  tellFailures({feed, toasts, texts: JSON.parse(document.getElementById("texts").dataset.desktopFailures)});
}

// The error page loads this module too. Its connection would replace that of the
// page.
if (document.getElementById("trays")) startPage();
