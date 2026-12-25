// The entry of the page tests: the trays with a feed, a clock and messages that
// the test drives through window.feed. The query of this module names the
// folder of the interface scripts, whose address holds a hash.

import {createClock} from "./clock.js";

const ui = new URL(import.meta.url).searchParams.get("ui");
const [{createTrayView}, {createToasts}, texts] = await Promise.all([
  import(`${ui}trayView.js`),
  import(`${ui}toasts.js`),
  fetch("/scripted/texts.json").then((answer) => answer.json()),
]);
if (document.documentElement.dataset.templstack !== "ready") {
  const {promise, resolve} = Promise.withResolvers();
  document.addEventListener("templstack:ready", resolve, {once: true});
  await promise;
}

const clock = createClock();
let commands = [];
let messages = [];
let visible = [];
const added = [];
const finished = [];

const toasts = createToasts({timers: clock.timers, onChange: (shown) => { visible = shown; }});

const view = createTrayView({
  trays: document.getElementById("trays"),
  texts,
  timers: clock.timers,
  now: clock.now,
  // The event tells whether a command was sent within the click.
  send: (command) => commands.push({...command, during: window.event?.type ?? ""}),
  toasts: {
    add(message) {
      messages.push(message);
      return toasts.add(message);
    },
    dismiss: toasts.dismiss,
  },
  add: (kind) => added.push(kind),
  onFinished: (side, bytes) => finished.push({side, bytes}),
});

const nextFrame = () => {
  const {promise, resolve} = Promise.withResolvers();
  requestAnimationFrame(resolve);
  return promise;
};

window.feed = {
  view,
  added,
  finished,
  /** Hands events to the interface, as the feed does. */
  push(events) {
    for (const event of events) view.apply(event);
  },
  pass: (millis) => clock.pass(millis),
  /** New rows are measured in the frame after they were drawn. */
  async drawn() {
    for (let frame = 0; frame < 4; frame++) await nextFrame();
  },
  takeCommands() {
    const taken = commands;
    commands = [];
    return taken;
  },
  takeMessages() {
    const taken = messages;
    messages = [];
    return taken.map(({kind = "info", text, label = ""}) => ({kind, text, label}));
  },
  /** How many messages are visible. */
  visible: () => visible.length,
  /** Presses the button of the newest visible message. */
  runAction: () => toasts.act(visible.at(-1).id),
};

document.getElementById("home").hidden = true;
document.getElementById("transfer").hidden = false;
document.documentElement.dataset.drop = "started";
