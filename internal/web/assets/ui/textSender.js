// The texts that the user sends. One that the feed refuses comes back.

/**
 * @param {object} config
 * @param {(command: import("./sessionState.js").FeedCommand) => void} config.send
 * @param {() => void} config.onRefused says that the text was not sent
 * @param {(text: string) => void} config.openText opens the text sheet with this text
 */
export function createTextSender({send, onRefused, openText}) {
  /** The texts without an answer, in their order. */
  let sent = [];

  function giveBack(text) {
    const open = document.querySelector("dialog:modal");
    // Another sheet stays, and this one follows it.
    if (open && open.id !== "textSheet") open.addEventListener("close", () => giveBack(text), {once: true});
    else openText(text);
  }

  return {
    /** @param {string} text */
    send(text) {
      sent.push(text);
      send({type: "addText", text});
    },

    /** @param {import("./sessionState.js").FeedEvent} event */
    apply({type, command, text}) {
      if (type === "ownItem" && sent.includes(text)) sent = sent.toSpliced(sent.indexOf(text), 1);
      if (type !== "commandFailed" || command !== "addText") return;
      onRefused();
      const [refused, ...others] = sent;
      sent = others;
      if (refused !== undefined) giveBack(refused);
    },
  };
}
