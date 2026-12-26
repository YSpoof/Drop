// The entry of the page inside the desktop app: its feed, store and host come
// from the app, over one WebSocket.

import {createDesktopFeed} from "./desktopFeed.js";
import {tellFailures} from "./desktopNotices.js";
import {connectDesktopShell} from "./desktopShell.js";
import {shellReady, start} from "./start.js";

/**
 * Listens before the page does. `firstState` is fulfilled when the app has sent
 * its state. The app tells the problems with the paths of its start only once,
 * directly after it, so `pageFeed` hands them to the page when that listens.
 */
function listenEarly(feed) {
  const {promise: firstState, resolve} = Promise.withResolvers();
  const problems = [];
  const leave = feed.subscribe((event) => {
    if (event.type === "resetEnd") resolve();
    if (event.type === "addedProblem") problems.push(event);
  });
  const pageFeed = {
    ...feed,
    subscribe(listener) {
      // New files are followed also in a folder that the system cannot watch, so
      // the page says nothing about it.
      const receive = (event) => {
        if (event.type !== "addedProblem" || event.reason !== "watch") listener(event);
      };
      const end = feed.subscribe(receive);
      leave();
      problems.splice(0).forEach(receive);
      return end;
    },
  };
  return {firstState, pageFeed};
}

/**
 * Gives each finished received file the action that shows it in the file
 * manager. The view of the trays asks `model` for the actions of a row, and hands
 * it the chosen one.
 */
function addShowInFolder({model, send}) {
  const {actionsOf, act} = model;
  const action = "showInFolder";
  const isStored = ({kind, side, state}) => kind === "file" && side === "received" && state === "done";
  model.actionsOf = (row) => (isStored(row) ? [action, ...actionsOf(row)] : actionsOf(row));
  model.act = (side, key, chosen, onCommit) => {
    if (chosen !== action) return act(side, key, chosen, onCommit);
    send({type: action, id: model.row(side, key).id});
    return undefined;
  };
}

async function startPage() {
  document.documentElement.dataset.desktop = "";
  const {feed, store, host} = createDesktopFeed();
  const {firstState, pageFeed} = listenEarly(feed);
  await shellReady();
  connectDesktopShell({feed, openLink: host.openLink});
  // Before it, the store does not know whether the first run is over.
  await firstState;
  const {toasts, model} = await start({feed: pageFeed, store, host});
  addShowInFolder({model, send: feed.send});
  tellFailures({feed, toasts, texts: JSON.parse(document.getElementById("texts").dataset.desktopFailures)});
}

// The error page loads this module too. Its connection would replace that of the
// page.
if (document.getElementById("trays")) startPage();
