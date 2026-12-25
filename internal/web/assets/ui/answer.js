// Tells worker/leaveV1.js that this page is v2, so that it is not loaded again.
// A classic script without imports and the first one in the head: it answers
// while everything else is still loading. onmessage also starts the delivery of
// messages, which would otherwise wait for the whole document.
try {
  navigator.serviceWorker.onmessage = ({ data, ports }) => {
    if (data === "isV2") ports[0].postMessage(true);
  };
} catch {
  // This browser has no service workers, or refuses them in a private window.
}
