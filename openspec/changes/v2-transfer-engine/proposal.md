# Proposal

## Why

After `v2-signaling-server` two devices can pair, but nothing moves between them yet. The CLI, the web app and the desktop app all need one peer protocol to exchange files, written down exactly enough to implement twice (Go and JavaScript). The v1 protocol needed a 5-second wait for late data, offered half-written files from watched folders, identified content for resume by name, size and time only, printed peer file names raw to the terminal, and deleted every `*.drop` file in the download directory, including the user's own.

## What Changes

- **BREAKING**: new peer wire protocol, version 2. A v1 client cannot exchange files with a v2 client.
- WebRTC link between the two paired devices:
  - The guest creates the connection and both data channels: `ctrl` (JSON) and `data` (binary).
  - Version handshake between the peers. A peer with another version gets an "update needed" outcome.
  - Automatic reconnect: a new link through the existing pairing, or after a new join with the same code. Transfers continue where they stopped.
  - A failed connection attempt does not end the session of a host. It keeps its code and waits for the next guest.
  - A lost signaling connection does not interrupt a working link.
  - Time in which a device slept does not count in the reconnect limit.
  - A client can continue a session of an earlier run, for example after a page was reloaded.
  - A guest that joins while the host is away for a moment waits for it.
  - The device name and the public address are taken anew for each signaling connection.
- File transfer:
  - The sender offers items and the receiver pulls them. Nothing is sent without a pull. Automatic download is a choice of the receiver, so `download-mode`, `pull-batch`, `batch-done`, `start` and `resume` disappear.
  - The receiver numbers the data streams, and the sender goes from one file to the next without waiting. Many small files no longer cost a round trip each.
  - The end of a file is marked in the data stream itself, so the wait for late data disappears.
  - The receiver can decline an offer, and the sender sees it.
  - One running count per direction controls the flow, over all files together.
  - Text snippets are items in the same list as files.
  - Resume from the bytes the receiver holds, identified by sender, name, size, time and a hash of the first 64 KiB.
  - A file that the receiver already has is confirmed without a transfer.
  - An offer can be pulled while there is no link. The transfer starts when the peer is back.
  - Items have a defined state when a session ends, and stay for a later session.
  - Names from a peer are checked and cleaned. An existing file is never overwritten.
- Native clients (CLI and desktop):
  - Partial files live in `.drop-partial/` inside the download directory. Files that Drop did not create are never deleted. A lock keeps two Drop programs from writing the same partial file.
  - Without another choice, files are stored in the Downloads folder of the system, not in the current directory. Received files keep their modification time.
  - Sending a folder offers its contents and then watches it. A file is offered only when it has stopped changing, and offered again when it changes later. On Windows the folder is scanned every 2 seconds, so that watching does not block the user from renaming folders.
- Not in this change: any user interface, the browser client, the CLI, saved settings.

## Capabilities

### New Capabilities

- `peer-link`: the direct connection between two paired devices: negotiation, channels, version handshake, recovery, and reconnect.
- `file-transfer`: how items are offered, pulled, sent, confirmed, resumed and stored between two linked devices.

### Modified Capabilities

None.

## Impact

- Requires `v2-signaling-server` to be implemented first. This change uses its Go client, its messages, its server (in tests), host takeover, guest return, `unhost` and `replaced`, `scripts/run.sh` and the `Makefile`.
- New code: `internal/transfer` (messages, engine, partial files, names, folder watching) and `internal/rtc` (pion link, session with pairing and reconnect).
- Uses `internal/filelock`, the lock package that `internal/config` uses too.
- New dependencies: `github.com/pion/webrtc/v4`, `github.com/fsnotify/fsnotify`, `golang.org/x/sys`.
- The programs that use the session (CLI and desktop app) ask `https://api.ipify.org` for the public IPv4 address. The code of this change does not.
- Shared test data for the browser client of change 4: `internal/transfer/testdata/messages.json`, `internal/transfer/testdata/names.json`, `internal/rtc/testdata/signals.json`.
- No new binary and no deployment.
