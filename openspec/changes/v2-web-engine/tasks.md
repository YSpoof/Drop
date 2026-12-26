# Tasks

Prerequisite: `v2-signaling-server` and `v2-transfer-engine` are implemented. Groups 1 to 5 need from them only the example files `internal/signaling/testdata/messages.json`, `internal/transfer/testdata/messages.json`, `internal/transfer/testdata/names.json` and `internal/rtc/testdata/signals.json`. Groups 6 and 7 need the signaling server, group 8 also the Go engine. 
Every command that builds or tests goes through `scripts/run.sh`, directly or with `make`. Chrome is always started with `DBUS_SESSION_BUS_ADDRESS=disabled:`. "Unit page" means a test module that runs in headless Chrome through the harness of task 1.2.

The branch `orch/v2/opfs-spike` holds working code to start from: `spike/opfs/site/worker.js`, `crc32.js`, `zip.js`, `save.js`, and `spike/opfs/check/browser.go`. Read them with `git show orch/v2/opfs-spike:<path>`.

## 1. Test harness

- [x] 1.1 Add `internal/web/enginetest` with the test server and the start of Chrome from `spike/opfs/check/browser.go`, as exported helpers in files without `_test` in their name, because `internal/web/pagetest` of change 4b imports them (new profile and download folder below `$GOTMPDIR`, page errors fail the test), skipped without `DROP_WEB_TESTS=1`; add `github.com/chromedp/chromedp` in its latest version and `make test-web` with `scripts/run.sh -m 2G -t 512 -s 600`; verify that a page served by the test reports `isSecureContext` true, that a test in another package can use the helpers, that no Chrome process is left after the test, that `make test` passes without a browser, and that `make test-web` fails with a clear message when no browser is found
- [x] 1.2 Add the unit page and its harness (at most 80 lines): runs test modules, reports each test to Go as a subtest, shows the results on the page; verify with one passing, one failing and one hanging test that Go reports exactly these results
- [x] 1.3 Add the Go test for the rules of the code: relative imports only, no file above 800 lines, no `new Promise`; verify that it fails for a temporary file that breaks each rule

## 2. Pure modules

- [x] 2.1 Add `wire.js`: messages of `ctrl` and signaling, negotiation messages, field checks, 65,536-byte limit, splitting of pulls, frames, frame size; verify with a unit page that every entry of the three message files is decoded and encoded to the same JSON or bytes, and that the scenarios of "Control message format", "Control message size", "Data frames" and "Frame size" of change 2 hold, including a maximum of `Infinity`
- [x] 2.2 Add `names.js`; verify with a unit page that reads all cases of `names.json`, and with cases for the free name
- [x] 2.3 Add `crc32.js` from the spike; verify the known value of `123456789` (`cbf43926`) and that a sum continued at any split equals the sum in one piece
- [x] 2.4 Add `zip.js` from the spike, with one time for each entry; verify that Go's `archive/zip` reads zips made in the page: empty file, names with accents, times, lowered limits that force 64-bit records for size, position and count, and 5,000 entries
- [x] 2.5 Add `batch.js`: batches of a command and of automatic download with an injected clock, zip name, names inside a zip; verify with a unit page for the scenarios of "Batches", "End of a batch", "Names inside a zip" and "Name of a zip"
- [x] 2.6 Add `rate.js` with a window of 3 seconds (design.md D1); verify with a unit page and given times: steady speed, a change of speed that is complete after 3 seconds, a pause of more than 3 seconds, a resumed item that starts above 0, and `undefined` for both values before 1 second has passed

## 3. Storage

- [x] 3.1 Add `storeWorker.js` from the spike's worker, and `store.js`: open, write, checkpoint, suspend, finish, discard, key, record, list at start; verify with a unit page for the scenarios of "Unreadable record" and "Space of unfinished files", for a second item with the same key, and that a file written in random pieces with suspends in between has the right bytes and CRC-32
- [x] 3.2 Add opening before the `pull` and at the first frame with the table of design.md D4: `offset` from the opened record, numbered keys, the 10-second retry only before the `pull`; verify the scenarios of "Resume point of a stored file" and "File in use by another tab" with two tabs of one profile, and that after every case both tabs' files equal their sources
- [x] 3.3 Add reservation, `persist()`, removal of saved copies and the reason `space`; verify the scenarios of "Space for a received file", "Question for persistent storage" and "Making room" with a quota set through `Storage.overrideQuotaForOrigin` and an injected clock, and that a short write counts as lack of space
- [x] 3.4 Add the page lock, the take-over of finished files, the clean-up and the list of files that were never saved; verify the scenarios of "Owner of a finished file", "Removal of stored files" and "Finished files that were never saved" with changed record times, two and three tabs, a crashed tab, and a page whose lock is released 500 ms after the new page started
- [x] 3.5 Add the memory fallback; verify the scenarios of "Browser without private storage" and "Limit of files in memory" on the level of the store, with a private folder that is made to fail before the page starts, and run the tests of 3.1 against it except those about reloads

## 4. Transfer rules on an in-memory link

- [x] 4.1 Add an in-memory link pair and an in-memory store for tests (delay for each channel, chosen order between `ctrl` and `data`, sudden loss, a store that is slow, full or failing); verify with a test that delivers frames after a later control message
- [x] 4.2 Add `sender.js`: offers in order, `head`, pull queue, window, end of stream, progress, `stop`, `decline`, `fail`, `withdraw`, changed files; verify with unit pages against a scripted peer for the scenarios of "Pull", "Order of sending", "Send window", "Progress of a sent item", "Text items", "Withdrawing an offer", "Failure of an item", "Stream of a failure" and "Own names that are too long" of change 2 (the side of the sender), and of "Offers of chosen files", "Memory while sending" and "Chosen file changed"
- [x] 4.3 Add `receiver.js`: lookup of offers, streams, credit, completion, final step, size limit, `stop`, `decline`, automatic download; verify with unit pages for the scenarios of "Stream numbers", "Frames of closed streams", "Credit", "Window overrun", "Completion", "Finishing an item", "Size limit of a received item", "Stop by the receiver", "Declining an offer", "Automatic download", "Resume point", "Rejected names" (the reply `fail` with reason `name`, and nothing shown), "Text items", "State of a text item", "Dismissing a finished item", "Withdrawing an offer" and "Failure of an item" of change 2 (the side of the receiver), and of "Files the browser already holds"
- [x] 4.4 Add `engine.js`: handshake, version mismatch, `offersEnd`, returned, restarted and new peers, interrupted items; verify with unit pages for the scenarios of "Peer handshake", "Peer version mismatch", "Recognizing a peer", "Offers to a returned peer", "Offers to a restarted or new peer", "End of the first offers", "Available offers", "Interrupted items", "Interrupted items that are gone", "Items already stored", "Declined items after a reconnect", "Receiver without its earlier state", "Pull without a link", "Item in the place of an earlier one", "Own items at the end of a session" and "Received items at the end of a session" of change 2
- [x] 4.5 Add a randomized test of two engines with pulls, stops, declines, removals, failures, link losses and a restart of one side, from a printed seed; verify that after 1,000 steps and a quiet end every pulled item is complete with the right bytes or in a state both sides agree on, that no `fail` with reason `protocol` was sent, and that no finished item was stored twice

## 5. Session rules

- [x] 5.1 Add `session.js` with an injected clock, signaling and link: both roles, limits, outcomes, joining again, new link through the pairing; verify with unit pages for every scenario of `peer-link` from "Time limit to open a link" to "Unsupported by the server" that does not need a network, except those of "Public address of a native client"
- [x] 5.2 Add the kept session of the tab, its age limit, the number of own files, and the start of a restored session from it; verify the scenarios of "Session kept in the tab", "End of the kept session" and "Continuing after a reload" with an injected storage, and those of "Restored session" of change 2
- [x] 5.3 Add the return to the page and the counted time; verify the scenarios of "Return to the page", and of "Reconnect time limit" and "Counting the reconnect time" of change 2, with a clock that jumps by 3 seconds, 2 minutes, 12 minutes and 1 hour back

## 6. Network

- [x] 6.1 Add `signaling.js`: connection with a 10-second limit, public address with a 3-second limit, `hello`, `ping` every 15 seconds and on demand, `unsupported`; verify against the real server of change 1 for the scenarios of "Public address in the hello" with a stand-in that answers, refuses and stays silent, and that a server that stops answering is noticed within 5 seconds after a `ping`
- [x] 6.2 Add `link.js`: channels, negotiation with `link`, candidates in order, buffer marks, frame size, loss rules, close; verify with two links in one page for the scenarios of "Link channels", "Refused channels", "Limit of candidates", "Messages before the end of a link", "Negotiation order", "Early candidates", "Link identifier" and "Lost link" of change 2, and that 200 MiB pass with at most 2.25 MiB buffered

## 7. Feed and browser edges

- [x] 7.1 Add `feed.js`: events, commands, checks, state on attaching, settings, `clear`, `transfersEnded`, `browserInfo`; add `internal/web/enginetest/testdata/feed.json` with one example of every event and command; verify with unit pages that each example is produced or accepted in this form, and for all scenarios of `session-feed` except those of adding, copies and saving; run "Page without a secure context" on `http://drop.test:<port>/` through `--host-resolver-rules`, and check there that no module fails while it is loaded
- [x] 7.2 Add `deviceId` and the settings in `localStorage`; verify the scenarios of "Device identifier of a browser", "Session identifier of a page", "Settings" and "Default device name" with reloads, a duplicated tab and a storage that throws
- [x] 7.3 Add `pick.js` with `addFiles` and `addDropped`; verify the scenarios of "Adding files in a browser", "Folders are read once" and "Problems with added files" with real files and folders dropped through `Input.dispatchDragEvent`, a folder of 250 files, and an entry that cannot be read
- [x] 7.4 Add `save.js`, connect the batches, `copyState` and `save`; verify the scenarios of "Saving one file", "No peer content on the site", "Saving several files as a zip", "Saving again", "Stored copies in a browser" and "Save command" with downloads that Go compares, and those of "Saving in an iOS home-screen app" and "Share sheet refused" with a replaced `navigator.standalone`, `navigator.canShare` and `navigator.share`
- [x] 7.5 Add `alive.js`: visibility, `online`, screen lock, closing on `pagehide` (the notification is shown by the interface of change 4b); verify the scenarios of "Screen stays on during transfers", "Notification at the end of transfers" and "Page closed" with replaced browser functions and a small service worker of the test

## 8. End to end with the Go engine

- [x] 8.1 Add the page `engine.html` and a Go peer (`internal/transfer`, `internal/rtc`, temporary folder) on the real signaling server; verify with the browser as guest and as host: one text and one file of 100 MiB in both directions at the same time, equal hashes, equal states on both sides, and the scenarios of "Received files on disk" with the number of bytes that the page and the worker report as not stored yet
- [x] 8.2 Verify a folder of the Go peer that arrives as one zip, a folder of the browser that arrives in the download directory, automatic download of 100 small files as one zip, a file refused for lack of space followed by one that fits, a declined file, a changed file, and the scenarios of "Confirmation before saving" (with downloads denied) and "Differences from native clients"
- [x] 8.3 Verify link loss in both directions in the middle of a file, a restart of the signaling server during a transfer, a restarted Go peer, and the scenario "Phone unlocked" of "Session identifier of a page" with a frozen page (`Page.setWebLifecycleState`); every file ends complete, exists once, and its second pull has an `offset` above 0
- [x] 8.4 Verify reload and tab crash in the middle of a 300 MiB download, for the browser as guest and as host: the session continues, "Durable bytes in a browser" holds, finished files are confirmed without data frames, and the file equals its source; verify "Own items after a reload" with a sending page
- [x] 8.6 Verify the whole change: `make vet`, `make test` and `make test-web` exit 0, and `openspec validate v2-web-engine --strict` passes

## Workflow follow-up

- Hands-on checks of design.md, "Risks / Trade-offs", on an iPhone (Safari and home screen), an Android phone (Chrome and Firefox), Safari on macOS and Firefox on a computer, before change 4b goes into production. On the iPhone this includes a file and a zip of 3 GB from the home-screen app. The unit page of task 1.2 can be opened there too.
- Change 4b provides the service worker registration, the texts and the serving of the module folder.
- Change 5 checks its messages against `internal/web/enginetest/testdata/feed.json`.
- Archive the change after review, after `v2-transfer-engine`.

## Left out of 2.0

Decided by the owner on 2026-12-26: checks by hand stay at the bare minimum (the app runs mainly in Chrome on Android and on desktop computers; some users have iOS), and the speed is not measured for 2.0.

- 3.6 Add `make bench-web` (`DROP_WEB_BENCH=1`, `scripts/run.sh -m 2G -t 512 -s 3600`, `go test -timeout 55m`) and in it measure 1,000 files of 1 KiB and one file of 1 GiB written through `store.js`; run it only when the owner says that the PC is free; verify that `make test-web` skips it, that design.md D4 holds the numbers and that the 1,000 files take less than 30 seconds Left out: not measured for 2.0. `make bench-web` exists with this measurement (written, only its short check was run).
- 8.5 Add to `make bench-web` a 1 GiB transfer between browser and Go engine, three runs each: receiving, sending with one frame for each read, and sending with four; run it only when the owner says that the PC is free; verify that design.md D8 holds the numbers and the choice, and that the open question is removed Left out: not measured for 2.0; the sender reads one frame for each read. `make bench-web` holds the three variants.
