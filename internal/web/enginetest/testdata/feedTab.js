// A tab of the Go tests with a feed of the real modules.
import {createFeed} from "../js/feed.js";

/** The events since the start. Go reads them. */
export const seen = [];

/** @type {import("../js/feed.js").Feed} */
export let feed;

/** @param {Partial<import("../js/feed.js").FeedConfig>} config */
export function start(config) {
  feed = createFeed({
    version: "build-1",
    defaultName: "Default name",
    addressUrl: `${location.origin}/address/answers`,
    ...config,
  });
  feed.subscribe((event) => seen.push(event));
  addEventListener("dragover", (event) => event.preventDefault());
  addEventListener("drop", (event) => {
    event.preventDefault();
    feed.addDropped(event.dataTransfer);
  });
}

export const send = (type, fields) => feed.send({type, ...fields});

/** The last event of a type with these fields. */
export const last = (type, fields = {}) => (
  seen.findLast((event) => event.type === type && Object.entries(fields).every(([key, value]) => event[key] === value))
);

/** The files that the peer offers, by their names. */
export const offers = (...names) => {
  const listed = seen.filter(({type, name}) => type === "offerReceived" && names.includes(name));
  return names.map((name) => listed.findLast((event) => event.name === name)?.id);
};

/** Fails when an event is not equal after JSON. */
export const allPlain = () => seen.every((event) => {
  const parsed = JSON.parse(JSON.stringify(event));
  return Object.keys(parsed).length === Object.keys(event).length;
});
