# Proposal

## Why

Drop v2 needs its browser client. `v2-signaling-server` and `v2-transfer-engine` define how two devices pair and exchange files, and this change implements the same protocol a second time, in JavaScript. The v1 browser engine kept no received byte across a reload, streamed downloads through a service worker that the browser could stop at any moment, closed its signaling connection after pairing and so could not reconnect, and mixed transfer state with the interface.

## What Changes

- Browser engine as plain JavaScript modules under `internal/web/assets/js/`, without a build step and without a runtime dependency. It has no interface: change 4b (`v2-web-app`) builds the pages on it.
- It speaks the protocols of changes 1 and 2 unchanged, in both roles and both directions, with automatic reconnect.
- One way to receive on every browser: a worker writes each file into the browser's private storage for the site, and the finished file leaves as a normal download. The service worker carries no file data any more.
- An interrupted download continues from the stored bytes, also after a reload, a crash, or a tab that the system closed.
- After a reload the tab can return to its session: a host gets its code back, a guest its place. If the devices were linked before, the reload counts as a lost link and both keep trying.
- Several tabs of one browser do not touch each other's files.
- Several files received together, for example a folder, are saved as one zip that keeps the folders. The zip is put together from the stored files without reading them again.
- A saved file can be saved again for 1 hour.
- Without private storage (some private windows) files are kept in memory, up to 512 MiB together.
- One feed between engine and interface: events and commands as JSON objects that mirror the events and commands of the Go engine. The desktop change offers the same feed from the native engine, so both can use one interface. A few parts exist only in a browser and are marked.
- Tests run from Go in headless Chrome, against the real signaling server and the Go engine as the peer. Node.js is not used.
- Not in this change: pages, texts, service worker, notification permission, static file serving, deployment, `/downloads` (all in change 4b), the desktop app (change 5), folder watching in the browser, saving into a chosen folder.

## Capabilities

### New Capabilities

- `browser-transfer`: what is particular to a browser as a Drop client: identity across reloads, storage and resume of received files, saving, zip, sending chosen files, and behaviour in the background.
- `session-feed`: the events and commands between a Drop engine and its user interface, the same for the browser engine and the native one.

### Modified Capabilities

None.

## Impact

- Requires `v2-signaling-server` and `v2-transfer-engine` to be implemented first. The browser engine is tested against their server, their Go engine and their shared example files.
- New code: `internal/web/assets/js` (about 2,600 lines) and the test package `internal/web/enginetest`, whose helpers change 4b uses for its own browser tests.
- New dependency for tests only: `github.com/chromedp/chromedp`. The tests need an installed Chrome or Chromium.
- `Makefile` gains `test-web` and `bench-web`.
- The browser asks `https://api.ipify.org` for its public IPv4 address, as in v1, for the same-network badge.
- Browsers: Chrome and Edge 119, Firefox 121, Safari 17.4 or newer, and a secure context (HTTPS or the local computer).
- Change 4b depends on `session-feed` and on the module folder. Change 5 implements `session-feed` over a WebSocket.
