// One WebSocket to the signaling server, from the hello to its end. Nothing
// here connects again: session.js decides that.

import {decodeSignaling, encodeSignaling, pingInterval, protocolVersion} from "./wire.js";

// How long the server may take to accept the connection and answer the hello.
const connectLimit = 10_000;
// How long the server may stay silent after a ping.
const pongLimit = 5_000;
// How long the hello waits for the public address.
const addressLimit = 3_000;

// Anything else, such as the page of a captive portal, is no answer.
const ipv4 = /^\d{1,3}(\.\d{1,3}){3}$/;

/**
 * Why a connection ended: by close(), without a word, because this client is
 * not supported, or because another connection took its place.
 *
 * @typedef {"closed" | "lost" | "unsupported" | "replaced"} SignalingEnd
 */

/**
 * @typedef {object} Welcome
 * @property {string} version the build of the server
 * @property {number} clientVersion the newest release of the native clients
 * @property {RTCIceServer[]} iceServers
 */

/**
 * @typedef {object} Signaling
 * @property {Promise<Welcome | null>} opened resolves with the welcome of the
 *   server, before the first onMessage, or with null when the connection ends
 *   without one. It never rejects
 * @property {(message: {type: string, [field: string]: unknown}) => void} send
 *   sends a message once the connection is open. It does nothing after the end
 * @property {() => void} ping checks the connection at once: it ends as lost
 *   when nothing arrives within 5 seconds
 * @property {() => void} close ends the connection after what was sent
 */

/**
 * Connects to the signaling server, once. The attempt ends as lost after 10
 * seconds.
 *
 * @param {object} config
 * @param {string} config.url the WebSocket address of the server
 * @param {() => {kind: string, version: string, deviceId: string, name: string}} config.hello
 *   returns the values of the hello, right before it is sent
 * @param {(message: {type: string, [field: string]: any}) => void} config.onMessage
 *   takes each message after the welcome, but no pong
 * @param {(reason: SignalingEnd) => void} config.onEnd called once, also from
 *   within close()
 * @param {string} [config.addressUrl] the service that answers with the public
 *   IPv4 address
 * @returns {Signaling}
 */
export function connectSignaling({url, hello, onMessage, onEnd, addressUrl = "https://api.ipify.org"}) {
  const opened = Promise.withResolvers();
  const address = publicIpv4(addressUrl);
  const socket = new WebSocket(url);
  let open = false;
  let ended = false;
  // While an answer is due, the timer ends the connection. Otherwise it sends
  // the next ping. It is always set by the answer and never by itself, because
  // browsers slow down such timers in a hidden page to one run in a minute, and
  // the server gives up after 45 seconds.
  let due = true;
  let timer = setTimeout(end, connectLimit, "lost");

  function end(reason) {
    if (ended) return;
    ended = true;
    clearTimeout(timer);
    socket.close();
    opened.resolve(null);
    onEnd(reason);
  }

  function send(message) {
    if (!ended) socket.send(encodeSignaling(message));
  }

  function ping() {
    if (due || ended) return;
    due = true;
    clearTimeout(timer);
    timer = setTimeout(end, pongLimit, "lost");
    send({type: "ping"});
  }

  function answered() {
    if (!due) return;
    due = false;
    clearTimeout(timer);
    timer = setTimeout(ping, pingInterval);
  }

  socket.onopen = async () => {
    const publicIpv4 = await address;
    send({...hello(), type: "hello", v: protocolVersion, publicIpv4});
  };
  socket.onclose = () => end("lost");
  socket.onmessage = ({data}) => {
    if (ended) return;
    const message = decodeSignaling(data);
    if (open) answered();
    switch (message.type) {
      case "welcome":
        if (open) return;
        open = true;
        answered();
        opened.resolve({
          version: message.version,
          clientVersion: message.clientVersion,
          iceServers: message.iceServers,
        });
        return;
      case "unsupported":
      case "replaced":
        end(message.type);
        return;
      case "pong":
      case undefined: // not a message this client knows
        return;
      default:
        if (open) onMessage(message);
    }
  };

  return {opened: opened.promise, send, ping, close: () => end("closed")};
}

async function publicIpv4(url) {
  try {
    const response = await fetch(url, {cache: "no-store", signal: AbortSignal.timeout(addressLimit)});
    const address = (await response.text()).trim();
    return ipv4.test(address) ? address : undefined;
  } catch {
    return undefined;
  }
}
