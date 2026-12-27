# Proposal

## Why

Drop v2 has a signaling server, a transfer engine and a browser engine, but nothing a user can open. This change builds the web app on the browser engine of `v2-web-engine`, and everything the server needs to deliver it, so that v2 can replace v1 in production.

## What Changes

- One page in pt-BR, with the layout of the chosen mockup "two trays" (`mockups/v2/b.html`) and the words of the shared text catalog: home with code entry, waiting screen with QR code, connection strip, and the trays `Enviando` and `Recebendo`, as tabs on a phone and side by side on a wide window.
- Sheets for settings, statistics, about, installation, donation, first run in 2 steps, text entry, leaving, and update needed.
- New for users compared with v1:
  - QR code of the share link.
  - Speed and remaining time of each item.
  - One visible "reconnecting" state while the engine restores a lost connection.
  - Text items, sent and received, shown in full.
  - Paste adds text or files.
  - A system notification when transfers finish while the page is hidden.
  - A download that is running can be cancelled in every browser and on every screen size.
- **BREAKING**: the share link is `<origin>/?c=<code>`. The address `/share/` of v1 leads to the home page.
- **BREAKING**: v1 clients cannot connect to a v2 server (change 1). Returning visitors get v2 by itself: a small worker at the address of the v1 service worker removes the v1 caches and loads open v1 pages again.
- Settings and statistics that v1 stored in the browser are not read.
- Dropped from v1: sounds, vibration, and the offline shell.
- Kept from v1: downloads that the service worker streams while a file arrives, donation reminder every 25 opens, Android share target, installation as an app, download links for the desktop app and the CLI, Google Analytics outside development, same-network badge, developer mode.
- The server gains the page, versioned static files, `/downloads/<file>`, the QR code, the web manifest, security headers and a Content Security Policy.
- One Docker image from `scratch`, built without Node.js by the existing Gitea workflow. It holds the client binaries whose source exists. v2 goes to `main` when all five changes are done, so production always has all four.
- Not in this change: the engine and its feed (`v2-web-engine`), the desktop app (change 5), other languages, TURN, more than two devices.

## Capabilities

### New Capabilities

- `web-ui`: screens, states, trays, sheets, texts and accessibility of the page, and its dependence on the session feed alone.
- `web-pwa`: web manifest, installation, service worker, Android share target, finish notification, update, and the move from v1.
- `server-static`: the page, static files, client downloads, QR code and security headers of the server.
- `deployment`: the image, its build, the client binaries in it, the rollout, and the production configuration.

### Modified Capabilities

None. `signaling` and `server-health` of change 1 stay as they are.

## Impact

- Requires `v2-signaling-server`, `v2-web-engine` and the package `internal/text` of `v2-cli`. The rest of `v2-cli` is needed only for its downloads.
- New code: `internal/web` (route tree, components, styles, interface modules, service workers), `internal/downloads`, `Dockerfile`, `.dockerignore`, `scripts/build-clients.sh`. Changed: `cmd/server` (routes), `internal/text` (texts of the web app), `Makefile`, `README.md`.
- Dependencies: `github.com/yspoof/templstack` pinned to the commit that brings structured event details, `github.com/a-h/templ`, `rsc.io/qr`. Vendored files: daisyUI and one font. Tests use the Chrome harness of `v2-web-engine`.
- Outside services used by the page: `api.ipify.org` (engine, as in v1) and Google Analytics.
- `internal/web` is written so that change 5 serves the same page from its local server, with another feed.
- Deployment: v2 is merged into `main` after the desktop change. This push replaces v1 in production. `.gitea/workflows/deploy.yml` does not change.
