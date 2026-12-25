// The entry of the tests of the shell: the real start.js with a feed, a host and
// a clock that the test drives through window.feed. The query of this module
// names the folder of the interface scripts, whose address holds a hash.

import {createClock} from "./clock.js";

const ui = new URL(import.meta.url).searchParams.get("ui");
const [{start}, {createStore}, {deviceKind, isHandheld}, {createInstall}] = await Promise.all([
  import(`${ui}start.js`),
  import(`${ui}store.js`),
  import(`${ui}device.js`),
  import(`${ui}install.js`),
]);
const root = document.documentElement;

const clock = createClock();
let listener;
let commands = [];
/** What the host and the feed were asked for, beside the commands. */
let calls = [];
let lastAdded = 0;
let list;
const query = new URLSearchParams(location.search);
// Whether the browser is in the middle of a click.
let inClick = false;
addEventListener("click", () => { inClick = true; }, {capture: true});
addEventListener("click", () => { inClick = false; });

const call = (name) => (...values) => { calls.push([name, ...values].join(" ")); };

const source = {
  subscribe(receive) {
    listener = receive;
  },
  send: (command) => commands.push({...command, during: inClick ? "click" : ""}),
  // The engine of the browser lists them a moment later. With ?listLate the test
  // says when.
  addFiles(files) {
    call("addFiles")(...Array.from(files, ({name}) => name));
    list = () => {
      for (const {name, size} of files) {
        const id = `added${++lastAdded}`;
        listener({type: "ownItem", id, addedId: `added-${id}`, kind: "file", name, size});
      }
    };
    if (!query.has("listLate")) list();
  },
  addDropped: call("addDropped"),
};

// With ?lateName the host knows the name of the device only after the first state.
const knowsName = {now: !query.has("lateName")};

const store = createStore();
// With ?stored the values stay as the test left them. Otherwise no sheet is due,
// and no notification is offered.
if (!query.has("stored")) {
  store.save({setupDone: true, notifyOffered: true});
  store.closeDonation();
}

const install = {...createInstall({onChange: () => install.onChange()}), onChange() {}};

const host = {
  pickFiles: () => call(inClick ? "pickFiles" : "pickFilesLate")(),
  pickFolder: call("pickFolder"),
  openLink: call("openLink"),
  shareLink: (code) => root.dataset.shareLink + code,
  defaultName: () => (knowsName.now ? "Celular Android" : ""),
  notify: (title, {body, ...others}) => call("notify")([title, body, ...Object.keys(others)].join("|")),
  newerBuild: call("newerBuild"),
  phone: isHandheld(deviceKind(navigator)),
  install,
};

const nextFrame = () => {
  const {promise, resolve} = Promise.withResolvers();
  requestAnimationFrame(resolve);
  return promise;
};

window.feed = {
  store,
  begin: () => start({feed: source, store: window.feed.store, host, clock}),
  listens: () => listener !== undefined,
  push(events) {
    for (const event of events) {
      if (event.type === "resetEnd") knowsName.now = true;
      listener(event);
    }
  },
  pass: (millis) => clock.pass(millis),
  jump: (millis) => clock.jump(millis),
  async drawn() {
    for (let frame = 0; frame < 4; frame++) await nextFrame();
  },
  hasFiles: () => list !== undefined,
  listFiles: () => list(),
  hasCommands: () => commands.length > 0,
  takeCommands() {
    const taken = commands;
    commands = [];
    return taken;
  },
  takeCalls() {
    const taken = calls;
    calls = [];
    return taken;
  },
};

// With ?hold, the test starts the interface.
if (query.has("hold")) root.dataset.held = "";
else await window.feed.begin();
