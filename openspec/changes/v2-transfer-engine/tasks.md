# Tasks

Prerequisite: `v2-signaling-server` is implemented, with host takeover, guest return, `unhost`, `replaced` and `welcome.clientVersion`. This change uses its `go.mod`, `scripts/run.sh`, `Makefile`, `internal/signaling` client and server. Every build and test command below runs through `scripts/run.sh` (directly or with `make`), and all Go tests run with `-race`.

## 1. Messages and frames

- [ ] 1.1 Add `internal/transfer/messages.go`: structs for `hello`, `offer`, `withdraw`, `offersEnd`, `pull`, `credit`, `ack`, `stop`, `decline`, `fail` and `bye`, `Encode`, `Decode`, field validation, protocol constants, and splitting of long pull lists; verify with table tests for each message, invalid JSON, unknown type, unknown and invalid fields, a 5,000-item pull, and the 65,536-byte limit, which cover the "Control message format" and "Control message size" scenarios
- [ ] 1.2 Add `internal/transfer/frame.go`: 4-byte header, end-of-stream frame, frame size from the peer's maximum (below and above the cap); verify with tests for the "Data frames" and "Frame size" scenarios
- [ ] 1.3 Add `internal/transfer/testdata/messages.json` with one example of every `ctrl` message (both kinds of `offer`, `offersEnd`, `credit` with `bytes`, `fail` with and without `stream`) and hexadecimal examples of data frames; verify a test decodes and re-encodes each entry to the same JSON or bytes

## 2. Names

- [x] 2.1 Add `internal/transfer/names.go`: checking, cleaning, and the `name (n).ext` form; verify with tests for the "Rejected names", "Cleaned names", "Characters and device names" and "No overwriting" scenarios
- [x] 2.2 Add `internal/transfer/testdata/names.json` with received names and their cleaned form or `rejected`, covering every rule and their order; verify the Go tests read their cases from this file

## 3. Files on disk

- [ ] 3.1 Add `internal/transfer/source.go`: `Source`, file implementation, `head` hash, change check before the first and after the last byte; verify with tests for an empty file, a file name that is not UTF-8, a file under and over 64 KiB, a file that grows, shrinks, is rewritten with the same size, and is removed while it is read
- [ ] 3.2 Add `internal/transfer/partial.go`: key, metadata, flush every 64 MiB, durable count, second item with the same key, clean-up after 7 days with an injected clock; verify with tests for the scenarios of "Partial files of native clients", "Durable bytes of native clients" and "Removal of partial files", including a data file longer than its recorded count
- [ ] 3.3 Add `internal/transfer/lock_unix.go` and `lock_windows.go` with `golang.org/x/sys`, and use them in `partial.go`; verify the scenarios of "Lock on partial files" and "Partial files in use" with a second process that holds the lock, is killed, or finishes the file between open and lock, and that both files pass `go vet` for `GOOS=linux` and `GOOS=windows`
- [ ] 3.4 Add `internal/transfer/sink.go`: `Sink`, file implementation through `os.Root`, exclusive creation of the final name, move while the lock is held, modification time, files that are already stored, error reasons `write`, `space` and `inUse`; verify with tests for the scenarios of "Final file of native clients", "Modification time of received files" and "Files already in the download directory", with a chosen directory that is used as it is, and with two items of the same name that finish at the same time, and that `go vet` passes for `GOOS=windows`

## 4. Engine on an in-memory link

- [ ] 4.1 Add `internal/transfer/link.go` with `Link`, and in test files an in-memory link pair (delay per channel, chosen order between `ctrl` and `data`, sudden loss) and an in-memory `Sink` (slow, full, failing at a given byte); verify with a test that sends messages and frames both ways and one that delivers frames after a later control message
- [ ] 4.2 Add `internal/transfer/engine.go` and `events.go`: engine loop, `Serve`, peer handshake, version mismatch, offers, `offersEnd`, text items, withdraw, lookup worker, paused offers above 1 MiB on `ctrl`, the engine events of design.md D12; verify with tests for the scenarios of "Peer handshake", "Peer version mismatch", "Session identifier", "File offers", "Item identifiers", "Text items" and "End of the first offers" (without folders), and for the "Withdrawn before a pull" scenario of "Withdrawing an offer"
- [ ] 4.3 Add `internal/transfer/send.go`: pull queue, frames, end of stream, window from the cumulative `credit`, progress from byte ranges, `ack`, incoming `stop` and `fail`, own `fail`; verify against a scripted peer with tests for the scenarios of "Pull", "Order of sending", "Send window" and "Progress of a sent item", for the "Source cannot be read" scenario of "Failure of an item", and that 1,000 files of 1 KiB over a link with 50 ms round trip end in under 2 seconds
- [ ] 4.4 Add `internal/transfer/receive.go`: stream numbers, dropped frames, cumulative credits, completion, the final step that cannot be cancelled, size limit, own `stop` and `fail`, incoming `fail` and `withdraw`; verify with tests for the scenarios of "Stream numbers", "Frames of closed streams", "Credit", "Window overrun", "Completion", "Size limit of a received item", "Resume point", "Stop by the receiver", "Failure of an item" and "Stream of a failure", for the "Withdrawn during the transfer" scenario of "Withdrawing an offer", and with a 100 MiB transfer in both directions at once whose hashes match

## 5. Decline, automatic download and reconnect in the engine

- [ ] 5.1 Add `decline`, the change rule for native senders and automatic download; verify with tests for the scenarios of "Declining an offer", "File changed since its offer" and "Automatic download", and for a sender's `fail` that crosses a `stop` and a new `pull` of the same item while the window is full
- [ ] 5.2 Add the rules for returned, restarted and new peers, for `offersEnd`, and for results that arrive after their link was lost; verify with tests for the scenarios of "Recognizing a peer", "Content identity", "Offers to a returned peer", "Offers to a restarted or new peer", "Available offers", "Interrupted items", "Interrupted items that are gone", "Finishing an item", "Receiver without its earlier state", "Items already stored" and "Declined items after a reconnect"
- [ ] 5.3 Add a randomized test that runs two engines on the in-memory link with random pulls, stops, declines, withdraws, failures, link losses (also during the final move) and restarts of one engine from a printed seed, with a fast and with a slow sink; verify that after 1,000 steps and a quiet end every pulled item is complete with a matching hash or in a state both sides agree on, that no `fail` with reason `protocol` was sent, that no finished item is stored twice, and that no goroutine is left

## 6. Folder watching

- [ ] 6.1 Add `internal/transfer/watch.go`: scan, watched subfolders, settling with an injected clock, skipped entries, full scan after lost events, `AddedProblem` for a folder that cannot be watched; verify with tests in a temporary directory for the scenarios of "Folders of native clients", "Skipped folder entries" and "Settled files"
- [ ] 6.2 Connect the watcher to the engine: withdraw and new offer on change, withdraw on removal, changes made without a link, received files not offered back, removal of a folder or of one file by the user, settling of single files after `changed`, `offersEnd` after the first scan; verify with tests for the scenarios of "Changed and removed files in a folder", "Received files in a watched folder" and "Removing own items", for the "Restarted sender with a folder" scenario of "End of the first offers", and with two engines that both watch their download directory

## 7. WebRTC link

- [ ] 7.1 Add `internal/rtc/signal.go` and `internal/rtc/link.go`: channels created by the guest, negotiation messages with `link`, description before candidates, early candidates, buffer marks of 4 MiB and 1 MiB, frame size from pion's `MaxMessageSize`; verify with two links on loopback for the scenarios of "Link channels", "Negotiation messages", "Negotiation order", "Early candidates" and "Link identifier"
- [ ] 7.2 Add `internal/rtc/testdata/signals.json` with one example of each negotiation message; verify a test decodes and re-encodes each entry to the same JSON
- [ ] 7.3 Add the loss rules (`failed`, `disconnected` for 5 seconds as a parameter for tests, closed channel); verify the scenarios of "Lost link" on pion's virtual network: a transfer survives a short cut, and a long one is reported as lost on both sides
- [ ] 7.4 Measure one direction and both directions of a 1 GiB transfer between two engines on loopback with a pion receive buffer of 1 MiB and of 8 MiB, three runs each, idle and under CPU load; verify that design.md D7 holds the numbers, that the constant is set to the faster value, and that the open question is removed

## 8. Session

- [ ] 8.1 Add `internal/rtc/session.go` and `events.go`: host and guest session, ICE servers from `welcome`, time limits to open, all outcomes, `bye` with the 2-second limit, `leave` and `unhost`, the session events of design.md D12; verify with a test signaling server for the scenarios of "ICE servers", "Time limit to open a link", "Host after a failed link", "Intended end of a session", "End of a guest without its user", "Peer left the pairing", "Giving up a code" and "Failed start of a session"
- [ ] 8.2 Add the reconnect: new link through the existing pairing, joining again with the token, time limit, code taken back with its token, a stranger behind the code, other devices during a working link, `replaced`, `unsupported`. For a dead signaling connection use what the client of change 1 has: its periodic check, `Alive` with 5 seconds when a link is lost, and a `Dial` limited to 10 seconds; verify with a test signaling server that can be stopped, started and cut off without closing its sockets, for every scenario of "New link after a loss", "Joining again", "Join after a refused code", "Host replaced by a stranger", "Reconnect time limit", "Signaling loss during a working link", "Restoring signaling", "No free code after a reconnect", "Dead signaling connection", "Unsupported by the server", "Other devices during a working link", "Replaced client" and the "Join after giving up" scenario of "Recognizing a peer"

## 9. Integration

- [ ] 9.1 Add one end-to-end test: two engines with real files pair through a test signaling server over pion links on loopback, exchange a text, a folder with subfolders and a 200 MiB file in both directions, lose the link in the middle, reconnect and finish; verify that all hashes match, no file exists twice, and `.drop-partial` holds no data file
- [ ] 9.2 Verify the whole change: `make vet` and `make test` exit 0, no file is longer than 800 lines, and `openspec validate v2-transfer-engine --strict` passes

## Workflow follow-up

- "Default download directory" is implemented and tested by the CLI change in `internal/config`; the engine receives a directory.
- Before the first Windows release, run the tests of `internal/transfer` on a Windows computer: lock, move of a locked file, names.
- Archive the change after review, after `v2-signaling-server`.
