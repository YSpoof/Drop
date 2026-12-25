// What a page of v1 leaves in the browser: its worker and some stored values.
localStorage.setItem("drop:settings", '{"displayName":"Ana","version":1}');
localStorage.setItem("drop:stats", "not JSON");
indexedDB.open("localforage", 2).onupgradeneeded = ({ target }) => target.result.createObjectStore("keyvaluepairs");

addEventListener("load", () => navigator.serviceWorker.register("/service-worker.js", { type: "module" }));
