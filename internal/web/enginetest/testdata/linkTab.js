// One of two tabs that connect through the signaling server: a session without
// any rule for a loss.
import {createLink, newLinkId} from "../js/link.js";
import {connectSignaling} from "../js/signaling.js";
import {browserFailures} from "./linkPair.js";

/** What this tab saw. Go reads it. */
export const seen = {code: "", open: false, control: [], frames: [], ends: [], frameSize: 0, endedAt: 0, browserFailures};

export let link;
let signaling;

/** Hosts a code, or joins the given one. */
export async function start(code) {
  let welcome;
  const create = (id, role) => {
    link = createLink({
      id,
      role,
      iceServers: welcome.iceServers,
      send: (data) => signaling.send({type: "signal", data}),
      onOpen() {
        link.listen({
          control: (text) => seen.control.push(text),
          frame: (frame) => seen.frames.push({size: frame.byteLength, first: new Uint8Array(frame)[0]}),
          end: () => seen.ends.push("end"),
        });
        seen.frameSize = link.frameSize;
        seen.open = true;
      },
      onEnd(reason) {
        seen.endedAt = Date.now();
        seen.ends.push(reason);
      },
    });
  };
  signaling = connectSignaling({
    url: `ws://${location.host}/ws`,
    addressUrl: `${location.origin}/address/answers`,
    hello: () => ({kind: "web", version: "test", deviceId: code ? "guest" : "host", name: ""}),
    onMessage(message) {
      switch (message.type) {
        case "code":
          seen.code = message.code;
          break;
        case "paired":
          if (message.role === "guest") create(newLinkId(), "guest");
          break;
        case "signal":
          if (!link) create(message.data.link, "host");
          link.negotiate(message.data);
          break;
      }
    },
    onEnd: (reason) => seen.ends.push(`signaling ${reason}`),
  });
  welcome = await signaling.opened;
  signaling.send(code ? {type: "join", code} : {type: "host"});
}

/** Sends numbered messages on both channels. */
export async function sendMessages(count) {
  for (let i = 0; i < count; i++) {
    link.sendControl(String(i));
    await link.ready();
    link.sendFrame(new Uint8Array(i === count - 1 ? link.frameSize : i + 1).fill(i));
  }
}
