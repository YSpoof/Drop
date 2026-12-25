// The entry of the tests of ui/add.js: the trays with the tools for adding, a
// feed that reads with the engine's pick.js, and records for the test. The test
// plays events and time through window.feed. The query of this module names the
// folder of the interface scripts, whose address holds a hash.

import {createClock} from "./clock.js";

const ui = new URL(import.meta.url).searchParams.get("ui");
const load = (path) => fetch(path).then((answer) => answer.text());
const [{createAdd, createPickers}, {createTrayView}, {createToasts}, {filesOf, filesOfDrop}, tools, trayTexts, texts] =
  await Promise.all([
    import(`${ui}add.js`),
    import(`${ui}trayView.js`),
    import(`${ui}toasts.js`),
    import(`${ui}../js/pick.js`),
    load("/add/tools.html"),
    load("/add/trayTexts.json").then(JSON.parse),
    load("/add/texts.json").then(JSON.parse),
  ]);
if (document.documentElement.dataset.templstack !== "ready") {
  const {promise, resolve} = Promise.withResolvers();
  document.addEventListener("templstack:ready", resolve, {once: true});
  await promise;
}
document.body.insertAdjacentHTML("beforeend", tools);
const root = document.getElementById("addTools");

const clock = createClock();
let visible = [];
/** What the feed was given: the method, the event at that moment and the files. */
let calls = [];
/** The calls of openText. */
let sheets = [];
let lastId = 0;

function push(events) {
  for (const event of events) {
    view.apply(event);
    adder.apply(event);
  }
}

function receive(call, picked) {
  for (const {files, problems} of picked) {
    const addedId = `added${++lastId}`;
    call.files.push(...files.map(({name}) => name));
    push(files.map(({file, name}) => (
      {type: "ownItem", id: `${addedId}/${name}`, addedId, kind: "file", name, size: file.size}
    )));
    push(problems.map((path) => ({type: "addedProblem", addedId, path, reason: "read"})));
  }
}

function record(method) {
  const call = {method, during: window.event?.type ?? "", files: []};
  calls.push(call);
  return call;
}

const source = {
  addFiles(list) {
    if (state.fails) throw new Error("addFiles");
    receive(record("addFiles"), filesOf(list));
  },
  async addDropped(dataTransfer) {
    if (state.fails) throw new Error("addDropped");
    const call = record("addDropped");
    receive(call, await filesOfDrop(dataTransfer));
  },
};

const toasts = createToasts({timers: clock.timers, onChange: (shown) => { visible = shown; }});

const view = createTrayView({
  trays: document.getElementById("trays"),
  texts: trayTexts,
  timers: clock.timers,
  now: clock.now,
  send: () => {},
  toasts,
  add: (kind) => adder.add(kind),
  onFinished: () => {},
});

const state = {active: true, peer: "Notebook", fails: false};
const isActive = () => state.active;

function create() {
  const controller = new AbortController();
  const {signal} = controller;
  const adder = createAdd({
    root,
    texts,
    feed: source,
    host: createPickers({root, feed: source, isActive, signal}),
    toasts,
    isActive,
    peerName: () => state.peer,
    openText: (text, pasteThere) => sheets.push({text, pasteThere: !!pasteThere}),
    signal,
  });
  return {adder, controller};
}

let {adder, controller} = create();

// What the last drag over the window may do, after the page has seen it.
let lastOver;
addEventListener("dragover", ({defaultPrevented, dataTransfer}) => {
  lastOver = {defaultPrevented, dropEffect: dataTransfer.dropEffect};
});

const nextFrame = () => {
  const {promise, resolve} = Promise.withResolvers();
  requestAnimationFrame(resolve);
  return promise;
};

window.feed = {
  push,
  pass: (millis) => clock.pass(millis),
  async drawn() {
    for (let frame = 0; frame < 4; frame++) await nextFrame();
  },
};

window.added = {
  state,
  /** Ends the first one and creates another. */
  createAgain() {
    controller.abort();
    ({adder, controller} = create());
  },
  lastOver: () => lastOver,
  takeCalls() {
    const taken = calls;
    calls = [];
    return taken;
  },
  takeSheets() {
    const taken = sheets;
    sheets = [];
    return taken;
  },
  /** The visible messages. */
  messages: () => visible.map(({kind, text}) => ({kind, text})),
};

document.getElementById("home").hidden = true;
document.getElementById("transfer").hidden = false;
document.documentElement.dataset.drop = "started";
