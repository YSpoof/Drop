# Tasks

Requires `v2-signaling-server` and `v2-transfer-engine` to be implemented. Groups 1 and 2 need only the repository skeleton of `v2-signaling-server` (its group 1, with `internal/build.ClientVersion`). Every command that builds or tests goes through `scripts/run.sh`.

## 1. Configuration and texts

- [x] 1.1 Add `internal/config/store.go`: directory per operating system (`%LocalAppData%` on Windows), load, defaults, `Update` with read, change, write to a temporary file and rename, unknown fields and the key `desktop` kept, `.bak` for a damaged file, in-memory mode when the directory cannot be written, `deviceId` creation and repair; verify with unit tests in temporary directories for each scenario of "Configuration file", "Safe writes", "Damaged file", "Configuration cannot be written" and "Device identifier"
- [x] 1.2 Add device name with the computer's name as default, the order of download folders, the default download folder in `downloads.go`, transfer totals with delayed writing, and the start count and reminder rule under the key `cli`; verify with unit tests, with an injected clock, for "Device name", "Download folder", "Default download folder" (Linux with temporary home folders and `user-dirs.dirs` files; for Windows `GOOS=windows go vet` here and the check in 6.6), "Transfer totals", "Count of starts" and "Reminder due every 25 starts"
- [x] 1.3 Add `internal/config/server.go`: server address from `DROP_WS_URL`, share link, download link per platform, update check against `internal/build.ClientVersion`; verify with table tests for "Signaling server address", "Share link" and "Update notice"
- [x] 1.4 Add `internal/text`: `pt.go` with the strings of tasks 1 and 2 (later tasks add theirs), `format.go` for sizes and remaining time, `clean.go` with `Clean` and `CleanBlock`; verify with table tests for formatting, and for "Foreign text is never interpreted" with escape sequences, C1 characters, direction controls, line breaks and tabs

## 2. Clipboard and arguments

- [x] 2.1 Add `internal/clipboard` with the Linux tools in order, output discarded, 5-second limit; verify "Clipboard" with fake tools in a closed `PATH`: first works, first fails and second works, none present, tool that hangs
- [x] 2.2 Add the Windows file with `clip.exe` and UTF-16LE; verify the conversion with a unit test and that `GOOS=windows go vet ./internal/clipboard` passes
- [x] 2.4 Add `cmd/drop/args.go` and the usage text; verify with table tests for each scenario of "Launch arguments" and "Argument validation"
- [x] 2.5 Add `cmd/drop/main.go` with `run(ctx, args, stdin, stdout, stderr) int`, `--help`, `--version`, the terminal check and the `erro:` line; verify "Help and version" and "Mode selection" with tests that call `run`, including that `--help` leaves no configuration file

## 3. Screens before a session

- [x] 3.1 Add `internal/tui/app.go`: root model, routing, size, session start and end, event queue with session numbers and merged progress, `tea.Quit` in one place, and the engine interface with its test double; verify with tests that an event of an old session is ignored and that every way out ends the session once
- [x] 3.2 Add the confirmation; verify with tests for each scenario of "Confirmation" and "Leaving a session"
- [x] 3.3 Add the menu, the donation reminder and the code entry; verify with model and view tests for "Menu", "Code entry", "Failed join", "Shown only at the menu", "Reminder content" and "Copying the PIX key"
- [x] 3.4 Add `pathinput.go` with completion, `~` and quotes; verify with tests on a temporary folder tree: single match, several matches, wrong case on Linux, missing folder, more than 1,000 entries
- [x] 3.5 Add the settings screen; verify with model and view tests for "Settings screen", "Folder field validation" and "Reset totals"
- [x] 3.6 Add the waiting screen with copy keys, connection state, code replacement and update notice; verify with tests for "Waiting screen", "Failed first connection", "Server not reachable", "Unsupported client", "Peer with another version" and "Session taken over or without a code"

## 4. Transfer screen

- [x] 4.1 Add `tree.go`: rows of one level from relative paths, folders first, `..`, descendants, counts; verify with unit tests, including a file and a folder of the same name and 10,000 items
- [x] 4.2 Add the offers list with selection, `d`, `r` and search; verify with tests for "Offers as a folder tree", "Selection", "Download and remove offers" and "Search"
- [x] 4.3 Add the downloads list with order, speed, remaining time and `x`; verify with tests for "Downloads list", "Progress of a running transfer", "Cancel a download", "Interrupted downloads", "Download no longer offered" and "Download in use by another Drop"
- [x] 4.4 Add the sent items list with states, folder counts, `x` and `r`; verify with tests for "Sent items list", "Declined items" and "Remove sent items"
- [x] 4.5 Add `e` with the path field; verify with tests for "Add files and folders"
- [x] 4.6 Add the text view with wrapping, scrolling and copy of the original; verify with tests for "Received text"
- [x] 4.7 Add the three lists with Tab, header, status line, copy keys, key hints, empty lists and the distribution of rows; verify with view tests at 30x10, 40x12, 80x24 and 200x60 that no line is wider and no view taller than the terminal, and with tests for "Three lists", "Header", "Copy keys on the transfer screen", "Layout fits the terminal", "Key hints" and "Empty lists"
- [x] 4.8 Connect reconnection and end of session to the screen; verify with tests for "Reconnection as the user sees it", "Reconnection given up", "Peer ends the session" and "Command-line paths"
- [x] 4.9 Add a benchmark of one key press plus view with 10,000 offers and a running download; verify "Stays responsive" with it

## 5. Quick mode

- [x] 5.1 Add `cmd/drop/quick.go`: line writer, events to lines, received texts, update notice, stdout and stderr; verify with the engine double by comparing the complete output for "Quick mode output" and "Quick mode downloads"
- [x] 5.2 Add raw keys, the Ctrl+C line, SIGINT and SIGTERM without a terminal; verify "Quick mode keys" with tests that feed bytes to the key reader and that send SIGINT to a run without a terminal
- [x] 5.3 Add the end condition and exit codes; verify with tests for each scenario of "Quick mode completion", "Quick mode and interrupted downloads", "Exit codes" and "Reconnection given up", and for the exit code of every outcome in `design.md` D3

## 6. Binary and integration

- [x] 6.1 Connect `run` to the real engine in both modes, with the `hello` function of the session (device name from the configuration; public IPv4 fetched from `https://api.ipify.org` with a 3-second limit before each connection attempt, left out without an answer; the address of that service is a parameter so tests use a stand-in), with totals counted from finished files and interactive starts counted; verify that every event and command of `design.md` D3 is connected, and that `go vet ./...` passes for `GOOS=linux` and `GOOS=windows`
- [x] 6.2 Add `make build-cli` for `bin/Drop-cli-linux_x64` and `bin/Drop-cli-win_x64.exe` with the build identifier; verify both files exist and the Linux one prints the identifier with `--version`
- [x] 6.3 Add `cmd/drop/e2e_test.go`: two quick mode runs against a test signaling server, one with a file (both exit 0, same content), one with a folder (existing files arrive, a file created later arrives, both exit 0 after the sender leaves), one where the receiver leaves early (sender exits 1), and one where a guest without a working link fails first and a second guest then receives the file; verify it passes 20 times in a row with `-race`
- [x] 6.4 Document installation, flags, keys, exit codes, `DROP_WS_URL`, the configuration file, and that new files on network drives may be missed in `README.md`, and in the release instructions the step that raises `internal/build.ClientVersion`; verify every command shown runs as written
- [x] 6.5 Verify the whole change: `make vet` and `make test` (with `-race`) exit 0 and `openspec validate v2-cli --strict` passes
- [x] 6.6 Check by hand in a real terminal on Linux: host and join with the interactive screens, download a folder, cancel, add a file, read a text, leave to the menu, exit; verify "Terminal restored" and "Language" on every screen and note the result in this file

## Workflow follow-up

- Tell the web change about the share link `/?c=<code>` and the two download paths.
- Archive the change after review.

## Notes

- 2026-12-25, toward 6.6, hands-free between this PC and an Alpine 3.25 computer on another network (build `712b306`, signaling through the development tunnel, the path between the two over Tailscale, direct): quick mode both ways with 1, 200 and 512 MiB (12.7 to 15.1 MiB/s, hashes equal), both directions at once, a folder of 305 files with files created later, sender and receiver frozen for 20 seconds (resumed without resending), the receiver ended with SIGINT and run again (resumed from the kept bytes), an unknown and a busy code (exit 1 with the catalog's sentences), and the menu, settings and code screen in tmux with the terminal restored. Not covered: a path without Tailscale, the double Ctrl+C at a real terminal, Windows.
- 2026-12-25, same two computers, build `1aa81e7`: a receiver frozen for 20 seconds now reports the lost link at the moment it runs again and is connected 0.1 seconds later, in both directions (before: 11 seconds on one side); an 8-second freeze either keeps the link or costs one reconnect of 0.1 to 0.3 seconds; the address of an interface without carrier (`docker0` there) no longer appears in the path. Plain 200 MiB: 16.4 and 18.4 MiB/s.

## Left out of 2.0

Decided by the owner on 2026-12-26: checks by hand stay at the bare minimum (the app runs mainly in Chrome on Android and on desktop computers; some users have iOS), and the speed is not measured for 2.0.

- 2.3 Check on a Windows machine that `Olá, João 🎁` copied through `internal/clipboard` pastes unchanged and without an extra leading character, with and without a byte order mark; keep the form that works and note the result in `design.md` D13 Left out: no Windows computer at hand.
- 2026-12-26: task 6.6 was cut to Linux. Its parts on Windows (the same steps, a file with no folder set after moving the Downloads folder) are left out for 2.0: no Windows computer at hand. Losing and regaining the network is covered by the notes above, the forced internal failure by the tests of the panic screens.
- 2026-12-27, task 6.6, by the owner in a real terminal on Linux (KDE, Wayland), build `29511c7`, with a phone as the other device through the development tunnel: menu, `Gerar um código`, join from the phone, a file downloaded, a file sent, Ctrl+C: all worked, every screen in Portuguese, the terminal was normal afterwards.
