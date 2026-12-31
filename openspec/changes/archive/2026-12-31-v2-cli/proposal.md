# Proposal

## Why

Drop v2 needs its command-line client: the signaling server (change 1) and the transfer engine (change 2) have no user interface yet, and the CLI is the first program that uses both end to end. The v1 CLI also has defects that belong to its structure: an active download could not be cancelled, nothing could be added after the session started, `q` closed a session with running transfers without asking, waiting transfers were not shown, and quick mode exited while a download was still running.

## What Changes

- New binary `cmd/drop` for Linux x64 and Windows x64, published as `Drop-cli-linux_x64` and `Drop-cli-win_x64.exe`, as in v1.
- Two modes, as in v1: the interactive terminal UI and the line mode `--quick`.
- Flags `--host`, `--code`, `--quick`, `--out` and `--help` stay. `--version` is new.
- New in a session:
  - Files and folders can be added by typing a path.
  - A running or waiting transfer can be cancelled.
  - Three lists show every item in exactly one place: offers to download, downloads (waiting, running, finished), and sent items with their state.
  - A received text can be read and copied. The CLI does not send text.
  - Reconnection is automatic and visible. The CLI never exits because a connection was lost after it was established.
  - Leaving a session returns to the menu.
- A folder argument sends the existing contents, then watches the folder. v1 only watched.
- Quick mode exits only when its files are delivered and no download is running or waiting. Its exit code tells whether the files were delivered.
- Update notice when the server announces a newer release of the native clients. A client the server no longer supports says so and exits.
- **BREAKING**: the share link is `<origin>/?c=<code>`. The web change must accept this format. v1 used `/share/?hostid=<id>&code=<code>`.
- **BREAKING**: settings move from `~/.dropConfig` to `Drop/config.json` in the configuration directory of the operating system, shared with the desktop app. The v1 file is not read.
- The donation reminder counts only interactive starts of the CLI. v1 also counted quick mode.
- An item the peer declined is shown as declined, and quick mode does not wait for it.
- **BREAKING**: without `--out` and without a configured folder, received files go into the Downloads folder of the system. v1 used the current folder.
- User-visible text says "código" everywhere. v1 mixed "PIN" and "código".

## Capabilities

### New Capabilities

- `cli-session`: flags, modes, pairing, reconnection as the user sees it, leaving, exit codes, quick mode, update notice.
- `cli-inbox`: the interactive transfer screen: lists, keys, selection, search, adding, cancelling, progress, received text.
- `cli-settings`: the configuration file, the settings screen, download folder, device name, transfer statistics.
- `cli-donation-reminder`: the PIX contribution reminder every 25 interactive starts.

### Modified Capabilities

None. v2 starts with no specs.

## Impact

- New code: `cmd/drop`, `internal/tui`, `internal/config`, `internal/text`. The last two are used by the desktop app later; `internal/text` also by the web app.
- Depends on `v2-signaling-server` and `v2-transfer-engine`. The CLI holds no protocol logic. `design.md` lists what it needs from the engine.
- Dependencies: `charm.land/bubbletea/v2`, `charm.land/bubbles/v2`, `charm.land/lipgloss/v2`, `golang.org/x/term`, `golang.org/x/sys`.
- `Makefile` gains `build-cli`.
- The web change serves the two binaries under `/downloads/` and accepts the new share link.
- Not in this change: sending text, remembered devices, a language other than pt-BR, macOS.
