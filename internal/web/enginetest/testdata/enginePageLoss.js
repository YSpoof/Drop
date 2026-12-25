// The page of the tests that interrupt a transfer: that of enginePage.js, which
// also notes what goes over each connection and can cut the last one.
import {seen} from "./enginePage.js";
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

/** The names of the files that the page handed to the browser. */
export const clicks = [];
const {click} = HTMLAnchorElement.prototype;
HTMLAnchorElement.prototype.click = function () {
  clicks.push(this.download);
  click.call(this);
};

/** The offsets of all pulls of a file, under any id that it had on this page. */
export function offsets(name) {
  const isListed = ({type}) => type === "ownItem" || type === "offerReceived";
  const ids = seen.filter((event) => isListed(event) && event.name === name).map(({id}) => id);
  return links.flatMap(({pulls}) => pulls).filter(({id}) => ids.includes(id)).map(({offset}) => offset);
}

/** Ends the last connection at once, without a word of the engine. */
export const cutLink = () => links.at(-1).connection.close();

/** The record that the storage has of an unfinished or finished file, or null. */
export async function recordOf(name) {
  const root = await navigator.storage.getDirectory();
  const folder = await root.getDirectoryHandle("received", {create: true});
  for await (const [entry, handle] of folder.entries()) {
    if (!entry.endsWith(".json")) continue;
    const record = JSON.parse(await (await handle.getFile()).text());
    if (record.name === name) return record;
  }
  return null;
}
