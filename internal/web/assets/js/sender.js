// The own items: their offers, and the content that the peer pulls.

import {
  cleanText,
  endFrame,
  failReasons,
  frameHeaderSize,
  headSize,
  itemKinds,
  maxTextSize,
  putFrameHeader,
  windowSize,
} from "./wire.js";

const maxNameBytes = 1024;

const utf8Length = (text) => new TextEncoder().encode(text).length;

// A File is a snapshot. Browsers refuse to read it when the file has changed or
// is gone.
const isChanged = (error) => ["NotReadableError", "NotFoundError"].includes(error?.name);

// Reads the content from `from` to `to` in one read, as frames of `size` content
// bytes, the last one shorter. The headers are part of the Blob, so nothing is
// copied here.
async function readFrames(number, file, from, to, size) {
  const header = new Uint8Array(frameHeaderSize);
  putFrameHeader(header, number);
  const parts = [];
  for (let at = from; at < to; at += size) parts.push(header, file.slice(at, Math.min(at + size, to)));
  const data = await new Blob(parts).arrayBuffer();
  const length = (parts.length / 2) * frameHeaderSize + to - from;
  if (data.byteLength !== length) throw new DOMException("the file ends early", "NotReadableError");
  const whole = frameHeaderSize + size;
  const frame = (_, i) => new Uint8Array(data, i * whole, Math.min(whole, length - i * whole));
  return Array.from({length: parts.length / 2}, frame);
}

/**
 * Creates the sending side of an engine. The keys of `on` are the control
 * messages it takes while a link is open.
 *
 * @param {import("./engine.js").Context & {
 *   hash: (data: ArrayBuffer) => Promise<string>,
 * }} context
 */
export function createSender({emit, tell, isBusy, progress, newId, hash}) {
  const items = new Map(); // by id, in list order
  const adding = new Set(); // the addedIds with files that are still to be read
  let added = Promise.resolve(); // reads one added file after the other
  let conn = null; // the state of the open link

  function enqueue(job) {
    added = added.then(job);
  }

  // The item, when it is offered on the open link.
  function offered(id) {
    const item = items.get(id);
    return conn && item?.conn === conn ? item : undefined;
  }

  function setState(item, state, reason) {
    item.state = state;
    item.reason = reason;
    emit({type: "ownState", id: item.id, addedId: item.addedId, state, ...(reason && {reason})});
  }

  function add(addedId, content, file) {
    const id = newId();
    const {kind, name, size, text} = content;
    const item = {
      id,
      addedId,
      file,
      size,
      offer: {type: "offer", id, ...content},
      state: "offered",
      reason: undefined, // of "failed"
      conn: null, // the link it was last offered on
      stream: null, // from a pull until the item ends
      gone: false, // the file changed, so it is never offered again
      answers: new Map(), // deviceId -> "delivered" or "declined"
    };
    items.set(id, item);
    emit({type: "ownItem", id, addedId, kind, ...(file ? {name, size} : {text})});
    conn?.offers.push(item);
    sendOffers();
  }

  async function addFile(addedId, file, path) {
    if (!adding.has(addedId)) return; // removed in the meantime
    const name = path.toWellFormed();
    const bytes = utf8Length(name);
    if (bytes === 0 || bytes > maxNameBytes) {
      emit({type: "addedProblem", addedId, path, reason: failReasons.name});
      return;
    }
    let head;
    try {
      head = await hash(await file.slice(0, headSize).arrayBuffer());
    } catch {
      emit({type: "addedProblem", addedId, path, reason: failReasons.read});
      return;
    }
    if (!adding.has(addedId)) return;
    add(addedId, {kind: itemKinds.file, name, size: file.size, mtime: file.lastModified, head}, file);
  }

  // Sends the waiting offers. null stands for offersEnd. They pause while the
  // control channel is busy: they can be many without a request of the peer.
  function sendOffers() {
    while (conn?.offers.length > 0 && !isBusy()) {
      const item = conn.offers.shift();
      if (item === null) {
        tell({type: "offersEnd"});
      } else if (items.has(item.id)) {
        item.conn = conn;
        tell(item.offer);
      }
    }
  }

  // Ends the stream of an item. The bytes that were sent stay in the window
  // until the peer credits them.
  function closeStream(item) {
    if (!item.stream) return;
    item.stream.open = false;
    conn.queue.delete(item.stream);
    item.stream = null;
    conn.wake?.resolve();
  }

  // Ends the transfer of an item, if one runs, with a new state. An item that
  // the peer has acknowledged stays delivered, however a later pull of it ends.
  function end(item, state, reason) {
    closeStream(item);
    if (item.answers.get(conn.deviceId) !== "delivered") setState(item, state, reason);
    else if (item.state !== "delivered") setState(item, "delivered");
  }

  function fail(item, stream, reason) {
    closeStream(item);
    tell({type: "fail", id: item.id, reason, stream});
    if (reason !== failReasons.changed) {
      end(item, "failed", reason);
      return;
    }
    tell({type: "withdraw", id: item.id});
    item.gone = true;
    item.conn = null;
    setState(item, "failed", reason);
  }

  // Sends the pulled items one after the other. The end of the link closes their
  // streams, which empties the queue.
  async function sendPulled() {
    const at = conn;
    if (at.sending) return;
    at.sending = true;
    while (at.queue.size > 0) {
      const [stream] = at.queue;
      at.queue.delete(stream);
      setState(stream.item, "sending");
      await send(at, stream);
    }
    at.sending = false;
  }

  // Sends the content of a stream and its end. One read is ahead of what the
  // window and the link take. After every wait the stream can be closed.
  // A link can ask for more than one frame for each read: a benchmark does.
  async function send(at, stream) {
    const {item, number} = stream;
    const {link} = at;
    const framesPerRead = link.framesPerRead ?? 1;
    let from = stream.bytes;
    for (;;) {
      const size = link.frameSize - frameHeaderSize;
      const to = Math.min(item.size, from + framesPerRead * size);
      let frames;
      try {
        frames = to > from ? await readFrames(number, item.file, from, to, size) : [endFrame(number)];
      } catch (error) {
        if (stream.open) fail(item, number, isChanged(error) ? failReasons.changed : failReasons.read);
        return;
      }
      for (const frame of frames) {
        const bytes = frame.byteLength - frameHeaderSize;
        while (stream.open && at.sent + bytes - at.credited > windowSize) {
          at.wake = Promise.withResolvers();
          await at.wake.promise;
        }
        await link.ready();
        if (!stream.open) return;
        link.sendFrame(frame);
        if (bytes === 0) {
          setState(item, "sent");
          return;
        }
        countSent(at, stream, bytes);
        from += bytes;
      }
    }
  }

  function countSent(at, stream, bytes) {
    const {ranges} = at;
    at.sent += bytes;
    if (ranges.at(-1)?.stream === stream) {
      ranges.at(-1).bytes += bytes;
      return;
    }
    // Nobody reads the progress of closed streams. Joined, their ranges do not
    // grow in number when a peer pulls and stops without a credit.
    while (ranges.length > 1 && !ranges.at(-1).stream.open && !ranges.at(-2).stream.open) {
      ranges.at(-2).bytes += ranges.pop().bytes;
    }
    ranges.push({stream, bytes});
  }

  function answer(id, state) {
    const item = offered(id);
    if (!item) return;
    // A decline does not take back an ack.
    if (item.answers.get(conn.deviceId) !== "delivered") item.answers.set(conn.deviceId, state);
    end(item, state);
  }

  function removeItem(item) {
    closeStream(item);
    items.delete(item.id);
    // Also when the peer has it: it could pull the item again.
    if (conn && item.conn === conn) tell({type: "withdraw", id: item.id});
    emit({type: "ownItemRemoved", id: item.id, addedId: item.addedId});
  }

  return {
    /** @param {string} id */
    has: (id) => items.has(id),

    /**
     * Offers files, in this order.
     *
     * @param {{file: File, name: string}[]} files with the names to offer:
     *   relative paths with "/" separators
     * @returns {string} the addedId that their events share
     */
    addFiles(files) {
      const addedId = newId();
      adding.add(addedId);
      for (const {file, name} of files) enqueue(() => addFile(addedId, file, name));
      enqueue(() => adding.delete(addedId));
      return addedId;
    },

    /**
     * Offers a text without the characters that cleanText removes.
     *
     * @param {string} text
     * @returns {string | null} its addedId, or null when it is empty or too long
     */
    addText(text) {
      const clean = cleanText(text.toWellFormed());
      if (clean === "" || utf8Length(clean) > maxTextSize) return null;
      const addedId = newId();
      adding.add(addedId);
      enqueue(() => {
        if (adding.delete(addedId)) add(addedId, {kind: itemKinds.text, text: clean}, null);
      });
      return addedId;
    },

    /** @param {string[]} ids of items, or addedIds for all items of each */
    remove(ids) {
      for (const id of ids) {
        const item = items.get(id);
        if (item) {
          removeItem(item);
          continue;
        }
        adding.delete(id);
        for (const other of items.values()) {
          if (other.addedId === id) removeItem(other);
        }
      }
    },

    /**
     * A link has opened. A returned peer gets only what it has not answered,
     * any other one everything.
     *
     * @param {import("./engine.js").Link & {framesPerRead?: number}} link
     * @param {string} deviceId of the peer
     * @param {boolean} returned
     */
    open(link, deviceId, returned) {
      const at = {
        link,
        deviceId,
        offers: [],
        queue: new Set(), // the open streams that are not sent yet, in order
        sending: false,
        lastStream: 0,
        sent: 0, // content bytes
        credited: 0, // content bytes, by the last credit
        ranges: [], // what was sent and is not credited, in order
        wake: null, // ends a wait for the window
      };
      conn = at;
      for (const item of items.values()) {
        if (item.gone) continue;
        if (!returned) item.answers.delete(deviceId);
        const answered = item.answers.get(deviceId);
        if (!answered) at.offers.push(item);
        if (returned && !answered && item.state === "failed") continue;
        if (item.state !== (answered ?? "offered")) setState(item, answered ?? "offered");
      }
      sendOffers();
      // The files that were added before are offered first.
      enqueue(() => {
        if (at !== conn) return;
        at.offers.push(null);
        sendOffers();
      });
    },

    /** Goes on after a pause of isBusy. */
    resume: sendOffers,

    /** The link has ended. */
    close() {
      for (const item of items.values()) {
        if (item.stream) end(item, "offered");
      }
      conn = null;
    },

    on: {
      pull(message) {
        for (const {id, offset, stream: number} of message.items) {
          const higher = number > conn.lastStream;
          conn.lastStream = Math.max(conn.lastStream, number);
          const item = offered(id);
          if (!item?.file) continue;
          if (!higher || offset > item.size || item.stream) {
            fail(item, number, failReasons.protocol);
            continue;
          }
          // bytes is the progress: the offset and what the peer has credited.
          item.stream = {item, number, own: true, open: true, bytes: offset};
          conn.queue.add(item.stream);
          setState(item, "queued");
        }
        sendPulled();
      },

      credit({bytes}) {
        if (bytes <= conn.credited || bytes > conn.sent) return;
        let left = bytes - conn.credited;
        conn.credited = bytes;
        while (left > 0) {
          const [range] = conn.ranges;
          const part = Math.min(left, range.bytes);
          left -= part;
          range.bytes -= part;
          range.stream.bytes += part;
          progress(range.stream);
          if (range.bytes === 0) conn.ranges.shift();
        }
        conn.wake?.resolve();
      },

      ack: ({id}) => answer(id, "delivered"),
      decline: ({id}) => answer(id, "declined"),

      stop({id}) {
        const item = offered(id);
        if (item?.stream) end(item, "offered");
      },

      // It has a stream only when it ends one. A returned peer repeats it, because
      // it can be lost with the link.
      fail({id, reason, stream}) {
        const item = offered(id);
        if (!item || (stream !== undefined && item.stream?.number !== stream)) return;
        if (item.state === "failed" && item.reason === reason) return;
        end(item, "failed", reason);
      },
    },
  };
}
