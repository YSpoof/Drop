// The entry of the web app in a browser: its engine, its stored values and what
// only a page in a browser can do.

import {createFeed} from "../js/feed.js";
import {createPickers} from "./add.js";
import {startAnalytics} from "./analytics.js";
import {deviceKind, isHandheld} from "./device.js";
import {createInstall} from "./install.js";
import {notify} from "./notify.js";
import {start} from "./start.js";
import {createStore} from "./store.js";

const {build, shareLink, analytics} = document.documentElement.dataset;

async function startPage() {
  // The offer to install can come before the page is ready.
  const install = {...createInstall({onChange: () => install.onChange()}), onChange() {}};
  const kind = deviceKind(navigator);
  const defaultName = JSON.parse(document.getElementById("texts").dataset.shell).devices[kind];
  const feed = createFeed({version: build, defaultName});
  let isActive = () => false;
  const host = {
    ...createPickers({root: document.getElementById("addTools"), feed, isActive: () => isActive()}),
    // For a host that is whole: every link here is an element that opens by itself.
    openLink: (address) => window.open(address, "_blank", "noopener"),
    shareLink: (code) => shareLink && shareLink + code,
    defaultName: () => defaultName,
    notify,
    newerBuild: () => location.reload(),
    phone: isHandheld(kind),
    install,
  };
  ({isActive} = await start({feed, store: createStore(), host}));
  // The address holds no code any more.
  startAnalytics(analytics);
}

// The error page loads this module too and has no trays.
if (document.getElementById("trays")) startPage();
