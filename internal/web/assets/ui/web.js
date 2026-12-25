// The entry of the web app in a browser.

const root = document.documentElement;

/** Starts the interface. The error page loads this module too and has no trays. */
const start = () => {
  if (document.getElementById("trays") === null) return;
  root.dataset.drop = "started";
};

// templstack fires this event once, perhaps before this module has loaded.
if (root.dataset.templstack === "ready") start();
else document.addEventListener("templstack:ready", start, { once: true });
