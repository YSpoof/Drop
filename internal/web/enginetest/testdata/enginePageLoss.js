// The page of the tests that interrupt a transfer: that of enginePage.js, which
// also notes what goes over each connection, can cut the last one, and can hold the
// last step of a download.
import {createDownloads} from "../js/download.js";
import {seen, startEngine as startPage} from "./enginePage.js";
import {frameHeaderSize} from "../js/wire.js";

export * from "./enginePage.js";

/**
 * The WebRTC connections of this page, in order.
 *
 * @type {{connection: RTCPeerConnection, channels: RTCDataChannel[],
 *   pulls: {id: string, offset: number}[], received: number, sent: number}[]}
 *   pulls are those of both sides, received and sent count bytes of content
 */
export const links = [];

function notePulls(link, text) {
  const {type, items} = JSON.parse(text);
  if (type === "pull") link.pulls.push(...items.map(({id, offset}) => ({id, offset})));
}

function watch(link, channel) {
  link.channels.push(channel);
  // Before the handler of link.js, whose engine hands over the memory.
  channel.addEventListener("message", ({data}) => {
    if (typeof data === "string") notePulls(link, data);
    else link.received += data.byteLength - frameHeaderSize;
  });
  const send = channel.send.bind(channel);
  channel.send = (data) => {
    send(data);
    if (typeof data === "string") notePulls(link, data);
    else link.sent += data.byteLength - frameHeaderSize;
  };
}

globalThis.RTCPeerConnection = class extends RTCPeerConnection {
  constructor(config) {
    super(config);
    this.link = {connection: this, channels: [], pulls: [], received: 0, sent: 0};
    links.push(this.link);
    this.addEventListener("datachannel", ({channel}) => watch(this.link, channel));
  }

  createDataChannel(label, options) {
    const channel = super.createDataChannel(label, options);
    watch(this.link, channel);
    return channel;
  }
};

/** The offsets of all pulls of a file, under any id that it had on this page. */
export function offsets(name) {
  const isListed = ({type}) => type === "ownItem" || type === "offerReceived";
  const ids = seen.filter((event) => isListed(event) && event.name === name).map(({id}) => id);
  return links.flatMap(({pulls}) => pulls).filter(({id}) => ids.includes(id)).map(({offset}) => offset);
}

/** Ends the last connection at once, without a word of the engine. */
export const cutLink = () => links.at(-1).connection.close();

/** For a failed test. */
export const describeLinks = () => links.map(({connection, pulls, received, sent}) => (
  {state: connection.connectionState, pulls, received, sent}
));

let gate = Promise.resolve();
let openGate = () => {};

/** The names of the downloads whose content has all arrived while they are held. */
export const held = [];

/** From now on no download ends: the browser does not get the last part of its file. */
export function holdEnds() {
  ({promise: gate, resolve: openGate} = Promise.withResolvers());
}

export const releaseEnds = () => openGate();

function holdingDownloads(config) {
  const downloads = createDownloads(config);
  async function open(file) {
    const sink = await downloads.open(file);
    return {
      ...sink,
      async end() {
        held.push(file.name);
        await gate;
        await sink.end();
      },
    };
  }
  return Object.create(downloads, {open: {value: open}});
}

/** Starts the feed of this page. */
export const startEngine = () => startPage({createDownloads: holdingDownloads});

/** How often another service worker took over this page. */
export let takeovers = 0;
navigator.serviceWorker.addEventListener("controllerchange", () => takeovers++);

/** Looks for a new version of the service worker. */
export async function updateWorker() {
  const registration = await navigator.serviceWorker.getRegistration("/");
  // Firefox fulfills it only after the installation.
  void registration.update();
}

/** Whether a new service worker is there that does not control the page yet. */
export async function hasNextWorker() {
  const {installing, waiting} = await navigator.serviceWorker.getRegistration("/");
  return (installing ?? waiting) !== null;
}
