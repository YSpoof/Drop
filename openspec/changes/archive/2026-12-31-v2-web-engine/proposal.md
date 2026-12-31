# Proposal

## Why

Drop v2 needs its browser client. `v2-signaling-server` and `v2-transfer-engine` define how two devices pair and exchange files, and this change implements the same protocol a second time, in JavaScript. The v1 browser engine reported files as complete whose download was cancelled or never began, left valid-looking zips with a cut file after a lost link, closed its signaling connection after pairing and so could not reconnect, and mixed transfer state with the interface.

## What Changes

- Browser engine as plain JavaScript modules under `internal/web/assets/js/`, without a build step and without a runtime dependency. It has no interface: change 4b (`v2-web-app`) builds the pages on it.
- It speaks the protocols of changes 1 and 2 unchanged, in both roles and both directions, with automatic reconnect.
- One way to receive on every browser: a file is streamed into a download of the browser through the service worker while it arrives, as in v1. Nothing is stored on the site.
- A download that ends early (lost link, reload, cancelled in the browser) never looks complete in Drop, and starts again from the beginning when the user asks for it. Files that a browser sends still resume at a native receiver.
- After a reload the tab can return to its session: a host gets its code back, a guest its place. If the devices were linked before, the reload counts as a lost link and both keep trying. Files that the tab has downloaded completely are not downloaded again by themselves.
- Several files received together, for example a folder, arrive as one zip that keeps the folders and is written while they arrive. If one of them fails, the whole zip fails.
- A downloaded file can be downloaded again while the other device is connected and still offers it.
- Without a service worker (some private windows) a file is kept in memory until it is complete, up to 512 MiB for one download.
- One feed between engine and interface: events and commands as JSON objects that mirror the events and commands of the Go engine. The desktop change offers the same feed from the native engine, so both can use one interface. A few parts exist only in a browser and are marked.
- Tests run from Go in headless Chrome, against the real signaling server and the Go engine as the peer. Node.js is not used.
- Not in this change: pages, texts, the other duties of the service worker, notification permission, static file serving, deployment, `/downloads` (all in change 4b), the desktop app (change 5), folder watching in the browser, saving into a chosen folder.

## Capabilities

### New Capabilities

- `browser-transfer`: what is particular to a browser as a Drop client: identity across reloads, received files as streamed downloads, zip, sending chosen files, and behaviour in the background.
- `session-feed`: the events and commands between a Drop engine and its user interface, the same for the browser engine and the native one.

### Modified Capabilities

None.

## Impact

- Requires `v2-signaling-server` and `v2-transfer-engine` to be implemented first. The browser engine is tested against their server, their Go engine and their shared example files.
- New code: `internal/web/assets/js` (about 3,000 lines), the worker's part of a download in `internal/web/worker/downloads.js`, and the test package `internal/web/enginetest`, whose helpers change 4b uses for its own browser tests.
- New dependency for tests only: `github.com/chromedp/chromedp`. The tests need an installed Chrome or Chromium.
- `Makefile` gains `test-web` and `bench-web`.
- The browser asks `https://api.ipify.org` for its public IPv4 address, as in v1, for the same-network badge.
- Browsers: Chrome and Edge 119, Firefox 121, Safari 17.4 or newer, and a secure context (HTTPS or the local computer).
- Change 4b depends on `session-feed` and on the module folder, imports the worker's part into its service worker, and allows frames of the site itself in the Content Security Policy. Change 5 implements `session-feed` over a WebSocket.
