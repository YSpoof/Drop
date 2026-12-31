# Design

## Context

Change 1 fixes the repository layout and the house rules (its `design.md`, D1). Change 2 delivers `internal/transfer` and `internal/rtc`: pairing, reconnection, offers, pulls, partial files, folder watching. This change puts a user interface on them. When this document was written, change 2 was being revised and had no code, so D3 names its commands as its design does and states what the CLI requires from it.

The first Go version of Drop broke because three components fought over the raw mode of the terminal. The Rust v1 solved that with one owner. This design keeps one owner.

Library versions at the time of writing: Bubble Tea v2.4.1, Bubbles v2.2.2, Lip Gloss v2.1.1, `golang.org/x/term` v0.49.0.

## Goals / Non-Goals

**Goals:**

- One owner of the terminal for the whole run, in each mode.
- Every screen testable by sending messages to a model and reading the rendered text, without a terminal, a network or real time.
- Configuration, texts and display helpers in packages the desktop app can use unchanged.

**Non-Goals:**

- Protocol logic. If a rule about offers, resume or reconnection is missing, it belongs in change 2.
- Mouse support, themes, a help overlay, progress bars in quick mode.

## Decisions

### D1. Packages

| Package | Content |
|---|---|
| `cmd/drop` | `main.go` (start, exit codes), `args.go` (arguments), `quick.go` (quick mode) |
| `internal/tui` | The interactive screens, see D2 |
| `internal/config` | `store.go` (configuration file), `downloads.go` (default download folder), `server.go` (server address, share link, download link, update check) |
| `internal/text` | `pt.go` (every user-visible string), `format.go` (sizes, remaining time), `clean.go` (peer text made safe to show) |
| `internal/clipboard` | `Copy(ctx, text)` with one file per operating system |

`internal/text` imports no other package of the module. Strings with values are functions, for example `text.WaitSeconds(60)`, so a wrong number of values is a compile error. Failure reasons come from the engine as codes, and `internal/text` maps each code to a sentence.

Only Linux and Windows have clipboard files, so a build for another system fails. There is no stub.

Alternative considered: quick mode inside `internal/tui`. Rejected: it shares only formatting, clipboard and texts, which have their own packages.

### D2. One Bubble Tea program, one root model

The program starts once and runs until the CLI exits. The root model holds the current screen, the current session and the confirmation:

| Screen | File | Leads to |
|---|---|---|
| Donation reminder | `donation.go` | menu |
| Menu | `menu.go` | waiting, code entry, settings |
| Code entry | `code.go` | transfer, menu |
| Settings | `settings.go` | menu |
| Waiting (host) | `waiting.go` | transfer, menu |
| Transfer | `transfer.go`, `offers.go`, `downloads.go`, `sent.go`, `tree.go`, `reader.go` | menu |

- `app.go` holds the root model. It routes messages: the confirmation first, then the current screen. It is the only place that starts and ends a session or returns `tea.Quit`.
- `pathinput.go` is the path field with completion, used by the transfer screen and the settings.
- Full screen is a field of the view in Bubble Tea v2 (`View.AltScreen`), always set, so no code switches it.
- Screens never print. Errors that end the program are returned to `main`, which prints them after the program has restored the terminal.

`main` closes the session after the program returned, whatever the reason: it tells the peer, waits at most 2 seconds, and saves the totals.

Alternative considered: one Bubble Tea program per screen, as the Go v1 did with forms. Rejected: each start and stop changes the terminal mode and loses keys in between.

### D3. Engine contract

One `transfer.Engine` and one host or guest session from `internal/rtc` exist per CLI session (change 2, D11). `internal/tui` and `cmd/drop` use them through one interface, declared in `internal/tui` and with two implementations: the real pair, and a test double that replaces the network, as the house rules allow.

| Command of the engine | Used by |
|---|---|
| add file, add folder | command line, `e` |
| pull | `d` |
| stop | `x` in `Downloads` |
| dismiss | `r` in `Para baixar` |
| remove, for an item or an added folder | `x`, `r` in `Envios` |
| automatic download on | quick mode, set before the session starts |
| end | leaving |

The event list in the design of change 2 is authoritative. The CLI uses it as follows:

| Event of change 2 | Use in the CLI |
|---|---|
| `Server` | `ClientVersion` for the update notice; `disconnected` on the waiting screen |
| `Code` | waiting screen, header, quick mode line |
| `LinkState` | `connecting`, `connected`, `reconnecting`; `waiting` with a reason brings a host back to waiting with a text for `unreachable`, `updateNeeded` (with `PeerVersion`) or `left` |
| `SessionEnded` | one text for each outcome, see below |
| `OwnItem`, `OwnItemRemoved`, `OwnState` | `Envios`, with `AddedID` for the added file or folder |
| `OfferReceived`, `OfferRemoved`, `ReceivedState` | `Para baixar` and `Downloads`; an offer with `Replaces` takes over the row of the earlier item |
| `Progress` | rows of running transfers |
| `AddedProblem` | status line, quick mode line; an unreadable command-line file counts as not delivered |

| State of change 2 | Shown as |
|---|---|
| own: `offered`; `queued`; `sending` and `sent`; `delivered`; `declined`; `failed` | waits for the peer; waiting; running; delivered; declined; failed with the reason |
| received: `available`; `dismissed` | in `Para baixar`; nowhere |
| received: `pulled`; `receiving`; `interrupted`; `done` | waiting; running; waits for the sender to come back; done |
| received: `failed` | failed with the reason; with reason `inUse`, in use by another Drop |

`OfferRemoved` for an item in `Para baixar` removes the row. For a download that did not end, the row becomes failed with the CLI's own reason "no longer offered". This covers `interrupted` items that a returned peer did not offer again before its `offersEnd`.

| Outcome | Interactive | Quick mode |
|---|---|---|
| `ended` | transfer screen stays open | exit code by the results |
| `lost` | transfer screen stays open | 1 |
| `joinFailed`, `unreachable` | code entry with the reason | 1 |
| `replaced` | transfer screen stays open with the reason when a link was open, menu with the reason otherwise | 1 |
| `updateNeeded`, `noCode`, `serverUnreachable` | menu with the reason | 1 |
| `serverUnsupported` | program ends | 1 |

What the CLI relies on:

- A lost link is replaced by a new one inside `internal/rtc`, with the tokens of change 1. The CLI knows one state for all of it, reconnecting, and never sees a token.
- A host never gets the outcomes `unreachable` and `updateNeeded`. It keeps its code and gets `LinkState` `waiting`. A host that was connected before stays on the transfer screen and shows the reason in the status line, so that finished items and texts are not lost.
- `remove` accepts an added folder: its offers are withdrawn and watching stops.
- A dismissed offer is reported to the peer with `decline`, and stays hidden when it is offered again after a reconnection.
- `end` of a host session gives up the code, from the waiting screen and from a running session.

A new engine is created for each session, so a later session starts with empty lists.

### D4. Events into the model

The engine calls the event function from its own loop, and the function must return quickly. The CLI's function appends the event to a queue under a mutex and signals; a progress event replaces an earlier one of the same item that is still in the queue. So the engine never waits for the screen, and the queue holds at most one progress event per item.

A Bubble Tea command waits for the signal, takes the whole queue and returns it as one message. The root model applies it and issues the command again. One batch causes one redraw. Quick mode reads the same queue.

Each queue belongs to one session, and its batches carry the session number. The root model ignores batches of a session it already left, so a late event cannot change the next session.

The lists are plain Go data in the transfer model. Rows of the visible folder level are rebuilt only when an item was added or removed or the level changed, not on progress. Only the visible window of rows is rendered. This keeps a key press within 100 milliseconds with 10,000 items.

### D5. Tree component

`tree.go` turns items with relative paths into the rows of one folder level and knows nothing about the kind of list. `Para baixar` adds selection marks and search. `Envios` adds states and the count `12/340` of a folder. `Downloads` is a flat list, because its order is by state.

Alternative considered: one list with one row per file for sent items. Rejected: a folder of 5,000 files would hide everything else, and removing a watched folder would need 5,000 key presses.

### D6. Keys

| Context | Keys |
|---|---|
| All lists | arrow up and down, Tab, Shift+Tab, `e` add, `c` code, `C` link, `q` leave, Ctrl+C exit |
| `Para baixar` | Enter, Esc, Space, `a`, `d`, `r`, `f` |
| `Downloads` | `x` cancel, `d` try a failed download again, Enter opens a text |
| `Envios` | Enter, Esc, `x`, `r` |
| Text view | arrow keys, Page Up, Page Down, `c` copy, Esc |

As in v1, `j` and `k` do nothing, because letters are actions.

v1 used `x` as a second key for removing an offer. In v2 `x` cancels a transfer, so in `Para baixar` it does nothing.

### D7. Path completion

Bubbles `textinput` has suggestions, accepted with Tab. The path field reads the folder part of the typed path in a command, not in the update function, because a network folder can block. It passes at most 1,000 entries as suggestions, folders with a trailing separator.

`textinput` appends the rest of a suggestion to what was typed and compares without regard to case. On Linux that would complete `doc` to `documentos` when the folder is `Documentos`, so there the field passes only entries that match the typed case.

In the settings, the arrow keys move between fields, so the suggestion keys for arrow up and down are switched off there.

### D8. Quick mode

Quick mode reads the same events and prints lines. It does not start Bubble Tea.

- stdin is a terminal: `term.MakeRaw`, one goroutine reads bytes, and the previous mode is restored on every way out. A read that holds only byte 3 is Ctrl+C.
- In raw mode the terminal does not return to column 0 at a line break, so the one line writer ends lines with `\r\n`. Everything quick mode prints goes through it, including received texts.
- stdin is not a terminal: no raw mode; SIGINT and SIGTERM end the session.
- The end condition is one function over the counts of command-line files without a result (delivered, declined or failed), running, waiting and interrupted downloads, and watched folders. It is checked after each batch of events.
- When another device takes the place of the peer, the engine offers all items again. An item that returns to `offered` has no result any more, so quick mode delivers every file to the peer it ends with.
- `interrupted` downloads keep quick mode running while the session is reconnecting. When the session ends they count as failed.

The confirmation is a printed line instead of the v1 full-screen overlay. The overlay was the only reason for quick mode to draw screens.

### D9. Arguments by hand

The Go `flag` package accepts `-host` for `--host` and stops at the first path. Both contradict the specification. Six flags are parsed by one function of its own.

### D10. Configuration

Location, shared by CLI and desktop app: `Drop/config.json` in `os.UserConfigDir()` on Linux, and in `%LocalAppData%` on Windows. `os.UserConfigDir()` is the roaming directory on Windows, which managed networks copy between computers; two computers would then have the same `deviceId`. The Windows path comes from `os.UserCacheDir()`, which returns `%LocalAppData%`. One function with one file per operating system returns the directory.

```json
{
  "deviceId": "6f0c…",
  "deviceName": "",
  "downloadDir": "",
  "transferStats": {"uploadBytes": 0, "downloadBytes": 0, "uploadFiles": 0, "downloadFiles": 0},
  "cli": {"visitCount": 0, "donationReminderAnchor": 0}
}
```

- Values of one program live under its key. The desktop app will use `desktop` with the same two fields, so each program has its own reminder.
- `Store.Update(func(*Config))` is the only way to change the file: read again, change, write `config.json.<pid>.tmp`, rename. Unknown fields are kept in a field of type `jsontext.Value` with the `embed` option of `encoding/json/v2`, at the top level and inside `cli`. This also keeps `desktop`.
- Each update reads, changes and writes the file while it holds `config.lock` beside it (`internal/filelock`), so the command-line client and the desktop app, which share the file, do not lose each other's changes.
- Totals are added in memory and written 1 second after the first change and when the session ends, so 10,000 small files do not cause 10,000 writes.
- When the directory cannot be found or the file cannot be written, the store works in memory for this run.

The default download folder comes from one function in `internal/config`, `downloads.go` with one file per operating system, used by the desktop app too:

- Linux: `XDG_DOWNLOAD_DIR` from the environment, then from `user-dirs.dirs`, then `~/Downloads`. The file holds shell-like lines; only `XDG_DOWNLOAD_DIR="..."` with an absolute path or a leading `$HOME` is read, and nothing is executed. A value equal to the home folder is how a user switches the folder off, so it is skipped.
- Windows: `windows.KnownFolderPath` with `FOLDERID_Downloads` from `golang.org/x/sys`.

v1 used the current folder. With `drop --host .` that folder was watched and received files at the same time.

The PIX key is the one of v1 (`develop:crates/cli/src/config.rs`) and lives in `internal/text`, because the web app shows it too.

### D11. Server address and links

`internal/config/server.go` parses the address once at start and derives the share link `<origin>/?c=<code>` and the download link. The update check compares `welcome.clientVersion` with `internal/build.ClientVersion` (change 1, D8) and is true only when the server's number is greater. The build identifier is only shown by `--version` and reported in `hello`. The scheme follows the address: `ws` gives `http`, `wss` gives `https`. v1 used `https` for every host that is not the local machine, which gave a wrong link for a test server in the local network.

The web change must open the join screen for `/?c=<code>` and serve `/downloads/Drop-cli-linux_x64` and `/downloads/Drop-cli-win_x64.exe`.

### D12. Peer text

`text.Clean` removes control characters (C0, C1, DEL) and the direction controls U+202A to U+202E and U+2066 to U+2069, the set that `file-transfer` removes from names. `text.CleanBlock` does the same but keeps line breaks and turns tabs into spaces. The engine already cleans item names, but not the peer's device name or the file names of this computer. The interface cleans every such string where it enters the model or the quick printer, because Bubble Tea interprets escape sequences inside a view. Copying a received text uses the text as the engine delivers it.

### D13. Clipboard

The tool runs with the text on stdin, its output discarded, and a limit of 5 seconds. On Linux the text is UTF-8. `clip.exe` reads plain bytes in the legacy code page of the system, so accented letters would break; the text is converted to UTF-16LE. Reports differ on whether `clip.exe` keeps a leading byte order mark in the clipboard, so task 2.3 checks both forms on Windows.

Alternative considered: the clipboard escape sequence of the terminal (OSC 52), which also works over SSH. Rejected for now: the program cannot learn whether it worked, and the specification asks to say so.

### D14. Tests

- Screens: messages into the root model with the engine double, then checks on the rendered text without styles. Sizes 40x12, 80x24 and 200x60.
- Speed and remaining time take the time as a parameter.
- Arguments, exit codes and quick mode: `run(ctx, args, stdin, stdout, stderr) int` is the whole program behind `main`, called by the tests in process.
- End to end: two `run` calls in quick mode, each with its own configuration directory and download folder, against a signaling server on `httptest`.
- No test writes to the real clipboard or the real configuration directory.
- Every test command goes through `scripts/run.sh`.

## Risks / Trade-offs

- [`ClientVersion` is raised by hand, so a release can be published without a notice] → `README.md` names the step in the release instructions.
- [CLI and desktop on one computer have the same `deviceId` and may share the download folder at the same time] → The engine does not start a download whose partial file another program uses, and reports it; the CLI shows it as in use by another Drop.
- [A receiver whose other Drop program holds the partial file answers `fail` with reason `inUse`, and a sender in quick mode exits with code 1 although the file may arrive through the other program] → The sender cannot know this. The printed reason names the cause, and the command can be repeated.
- [Quick mode started in the background of a shell is stopped by the system when it reads the terminal] → As in v1. The usage text names `< /dev/null`.
- [Bubble Tea v2 releases often] → Versions are pinned in `go.mod`, and all use is inside `internal/tui`.

## Migration Plan

The binaries are built but not published by this change. The web change publishes them together with the new image. Until then the v1 CLI and server stay in production.

## Open Questions

None.
