# Proposal

## Why

Drop v2 needs its desktop app. The v1 app loaded the public site in a browser window and gave that site read, write and delete access to every path of the user, with the secret in the command line. It lost the profile to orphaned browsers, could not take dropped files, had no protection against a second start, and deleted `*.drop` files that were not its own. The Go engine of `v2-transfer-engine` and the page of `v2-web-app` make a small app possible that has none of this.

## What Changes

- New binary `cmd/desktop` for Linux x64 and Windows x64, published as `Drop-linux_x64` and `Drop-win_x64.exe`: one file each, built on Linux without cgo.
- The transfer engine runs inside the Go process. The window is the installed Chrome, Chromium or Edge in app mode, with its own profile, controlled through a private pipe. It shows the same page as the public site, but from the app itself, served on `127.0.0.1` by the same process.
- The page talks to the Go engine through the feed of `v2-web-engine` (`session-feed`), carried by one WebSocket. After a reload or a crash of the page it gets the whole state again. Transfers do not depend on the page.
- New compared with v1:
  - Files and folders dropped into the window are added by their real path, without a copy.
  - A folder that was added is watched, and shown as watched even when it is empty.
  - `Mostrar na pasta` on finished items, and a button that opens the download folder.
  - A download continues after the app was closed and started again.
  - A second start hands its files to the running app and raises its window.
  - An entry in the applications menu on Linux, only when the user asks for it.
  - A donation reminder with a count of its own, and a notice when a newer release exists.
- Closing the window ends the session and the app within a fixed time, also when a disk does not answer. There is no tray icon.
- The local server answers only programs of the same user, checked for each connection.
- Without a usable Chrome, Chromium or Edge the page opens in the default browser. Dropped files do not work there, and Drop notices a closed tab only after a delay.
- **BREAKING**: settings of the v1 desktop app, which lived in its browser profile, are not read.
- **BREAKING**: the page of the public site no longer controls the desktop app in any way.
- Not in this change: macOS, ARM, an installer, signed executables, automatic update, a tray icon, sending dropped content that has no path, TURN.

## Capabilities

### New Capabilities

- `desktop-window`: finding and starting the browser, the life of the window, crashes, closing, one running app per user, and the page in the default browser as a fallback.
- `desktop-local-server`: the server on `127.0.0.1`, who may talk to it, and the feed between the page and the native engine with its full state on every connection.
- `desktop-files`: choosing and dropping files, watched folders as the user sees them, the download folder, showing files in the file manager, statistics.
- `desktop-packaging`: the executables, their resources, the entry in the applications menu, fatal errors, the update notice and the donation reminder.

### Modified Capabilities

None. `openspec/specs` is empty: no v2 change is archived yet. `session-feed` allows this extension, because interfaces ignore unknown events.

## Impact

- Requires `v2-signaling-server`, `v2-transfer-engine`, `v2-cli` (its `internal/config` and `internal/text`), `v2-web-engine` and `v2-web-app` to be implemented first. The window, the single instance, the dialogs, the server checks and the native feed can be built before `v2-web-app` exists. tasks.md marks them.
- New code: `cmd/desktop`, `internal/desktop` with `window`, `dialog` and `instance`. About 2,500 lines without tests.
- Changed code: `internal/config` (typed values under the key `desktop`, download links of the desktop app), `internal/text` (texts of the desktop app, in the wording that all clients share), `Makefile` (`build-desktop`), `README.md`. `internal/filelock` is used as it is.
- Some code starts as a copy of files that the owner wrote for SoundSync. design.md D1 lists them and the rule for them.
- Changed code in `internal/web`: the entry script, the feed module and the few controls of the desktop variant.
- design.md D14 lists what this change expects from the changes before it.
- Dependencies: `github.com/ncruces/zenity`, `github.com/godbus/dbus/v5`, and `github.com/tc-hib/go-winres` as a build tool. The tests need an installed Chrome or Chromium.
- v2 goes live only when all five changes are done, so the desktop app is published together with the web app and the CLI.
- `welcome.clientVersion` now also announces releases of the desktop app. CLI and desktop app share the number, as decided in change 1.
- Outside service: the Go process asks `https://api.ipify.org` for its public IPv4 address, as the web engine does.
