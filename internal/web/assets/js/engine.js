// The transfer engine: the items of both directions, and one link at a time.
// sender.js and receiver.js have the rules of each direction, this module those
// of the link: the handshake, which peer it is, and who takes a message.

import {createReceiver} from "./receiver.js";
import {createSender} from "./sender.js";
import {decodeControl, encodeControl, failReasons, idLength, protocolVersion} from "./wire.js";

// The shortest time between two progress events of an item.
const progressInterval = 100;
// How many bytes may wait on the control channel. A peer that lets more come
// together does not read it, and the link ends. It is less than the 64 MiB of the
// Go engine, because Chrome refuses to send when 16 MiB are queued.
const maxControlBuffer = 8 << 20;
// Beyond this, offers and credits, which can wait, pause.
const busyControlBuffer = 1 << 20;
const controlPause = 20;

/**
 * One connection to a peer with both channels open. link.js implements it.
 *
 * @typedef {object} Link
 * @property {number} frameSize the largest data frame, header included
 * @property {(text: string) => void} sendControl queues a control message. It
 *   never waits, and does nothing after the end
 * @property {() => number} controlBuffered the bytes of control messages that
 *   are not sent yet
 * @property {() => Promise<void>} ready resolves when the link takes a frame:
 *   at once, or when enough of a full buffer is sent. It also resolves at the
 *   end of the link
 * @property {(frame: ArrayBuffer | Uint8Array<ArrayBuffer>) => void} sendFrame
 *   queues a data frame after ready. It does nothing after the end
 * @property {(handlers: LinkHandlers) => void} listen called once. What arrived
 *   before is delivered too, and never within a call of the engine
 * @property {() => void} close ends the link as soon as the queued control
 *   messages are sent, at the latest after 2 seconds. No handler is called
 *   afterwards
 */

/**
 * @typedef {object} LinkHandlers
 * @property {(text: string) => void} control
 * @property {(frame: ArrayBuffer) => void} frame hands over the memory
 * @property {() => void} end the link ended without close, after the control
 *   messages that had arrived
 */

/**
 * What both directions get from the engine.
 *
 * @typedef {object} Context
 * @property {(event: {type: string, [field: string]: unknown}) => void} emit
 * @property {(message: {type: string, [field: string]: unknown}) => void} tell
 *   queues a control message. It does nothing without an open link
 * @property {() => boolean} isBusy whether messages that can wait have to. The
 *   engine then calls resume of both directions after a pause
 * @property {(stream: {open: boolean, own: boolean, bytes: number,
 *   item: {id: string, size: number}}) => void} progress reports the bytes of a
 *   stream with the next tick, if it is still open then
 * @property {() => string} newId
 * @property {(data: BufferSource) => Promise<string>} hash
 */

/**
 * @typedef {object} Peer
 * @property {string} deviceId
 * @property {string} sessionId
 * @property {"returned" | "restarted" | "new"} peer
 */

/**
 * Creates an engine with an empty state and a new sessionId. It outlives its
 * links and sessions.
 *
 * The events have the names and fields of the session feed. offersEnd is not
 * one of them: it says that the peer has sent the offers it had when the link
 * opened. commandFailed has only the reasons fileLimit and zipLimit of a pull, and
 * can come long after it. emit must not call the engine.
 *
 * @param {import("./receiver.js").Downloads & {
 *   deviceId: string,
 *   autoDownload: boolean,
 *   emit: (event: {type: string, [field: string]: any}) => void,
 *   hash: (data: BufferSource) => Promise<string>,
 *   random: (bytes: Uint8Array<ArrayBuffer>) => Uint8Array,
 *   timers: import("./batch.js").Timers,
 * }} config hash gives the lowercase hexadecimal SHA-256, and random fills bytes as
 *   crypto.getRandomValues does, and returns them
 */
export function createEngine({
  deviceId, autoDownload, open, now, limit, hasFinished, addFinished, emit, hash, random, timers,
}) {
  const sessionId = newId();
  const sessions = new Map(); // the last sessionId of each device
  const moved = new Set(); // the streams with progress to report
  let conn = null; // the link with its callbacks
  let isPaused = false; // the timer of isBusy runs

  const context = {emit, tell, isBusy, progress, newId, hash};
  const sender = createSender(context);
  const receiver = createReceiver({
    ...context, isOwn: sender.has, autoDownload, timers, open, now, limit, hasFinished, addFinished,
  });

  function newId() {
    const bytes = random(new Uint8Array(idLength / 2));
    return Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
  }

  function tell(message) {
    const at = conn;
    if (!at?.open || at.isFlooded) return;
    if (at.link.controlBuffered() > maxControlBuffer) {
      // The callers still use the link, so it ends after them.
      at.isFlooded = true;
      queueMicrotask(() => {
        if (at === conn) closeLink({reason: "lost"});
      });
      return;
    }
    at.link.sendControl(encodeControl(message));
  }

  function isBusy() {
    if (conn.link.controlBuffered() <= busyControlBuffer) return false;
    if (!isPaused) {
      isPaused = true;
      timers.setTimeout(() => {
        isPaused = false;
        sender.resume();
        receiver.resume();
      }, controlPause);
    }
    return true;
  }

  // There are ticks only while something moves.
  function progress(stream) {
    if (moved.size === 0) timers.setTimeout(reportProgress, progressInterval);
    moved.add(stream);
  }

  function reportProgress() {
    for (const {open, own, bytes, item} of moved) {
      if (open) emit({type: "progress", id: item.id, own, bytes, size: item.size});
    }
    moved.clear();
  }

  function openLink(hello) {
    const known = sessions.get(hello.deviceId);
    let peer = "new";
    if (known) peer = known === hello.sessionId ? "returned" : "restarted";
    sessions.set(hello.deviceId, hello.sessionId);
    conn.open = true;
    conn.onOpen({deviceId: hello.deviceId, sessionId: hello.sessionId, peer});
    receiver.open(hello.deviceId, hello.sessionId);
    sender.open(conn.link, hello.deviceId, peer === "returned");
  }

  // Leaves the items ready for the next link, which can belong to a later
  // session. Without a reason this side has ended the session.
  function closeLink(end) {
    const ended = conn;
    conn = null;
    ended?.link.close();
    sender.close();
    receiver.close(!end || end.reason === "bye");
    if (end) ended.onEnd(end);
  }

  function handle(text) {
    const message = decodeControl(text);
    const {type} = message;
    if (!conn.open) {
      if (type === "hello" && message.v === protocolVersion) {
        openLink(message);
      } else {
        closeLink({reason: "version", ...(type === "hello" && {version: message.v})});
      }
    } else if (type === "bye") {
      closeLink({reason: "bye"});
    } else if (type === "fail") {
      if (!Object.hasOwn(failReasons, message.reason)) message.reason = "unknown";
      (sender.has(message.id) ? sender : receiver).on.fail(message);
    } else {
      (sender.on[type] ?? receiver.on[type])?.(message);
    }
  }

  return {
    sessionId,

    /**
     * Runs a link until it ends, in place of an earlier one, which then counts
     * as lost.
     *
     * @param {Link} link
     * @param {object} callbacks
     * @param {(peer: Peer) => void} callbacks.onOpen the handshake is done; runs
     *   before the events that follow from it
     * @param {(end: {reason: "bye" | "lost" | "version", version?: number}) => void} callbacks.onEnd
     *   the link has ended, but not by end(). After a bye the items have the
     *   states of an ended session already. version is that of the peer, when it
     *   is known
     */
    serve(link, {onOpen, onEnd}) {
      if (conn) closeLink({reason: "lost"});
      const at = {link, onOpen, onEnd, open: false, isFlooded: false};
      conn = at;
      link.sendControl(encodeControl({type: "hello", v: protocolVersion, deviceId, sessionId}));
      link.listen({
        control: (text) => {
          if (at === conn) handle(text);
        },
        frame: (frame) => {
          if (at === conn && at.open) receiver.frame(frame);
        },
        end: () => {
          if (at === conn) closeLink({reason: "lost"});
        },
      });
    },

    /**
     * The session has ended, with or without a link.
     *
     * @param {boolean} [bye] tells the peer that the user ended it
     */
    end(bye = false) {
      if (bye) tell({type: "bye"});
      closeLink();
    },

    addFiles: sender.addFiles,
    addText: sender.addText,
    remove: sender.remove,
    pull: receiver.pull,
    stop: receiver.stop,
    dismiss: receiver.dismiss,
    setAutoDownload: receiver.setAutoDownload,
    setLimit: receiver.setLimit,
  };
}
