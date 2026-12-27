# Design

## Context

This change is number 4a. It is the second implementation of the wire protocol of change 2 (`v2-transfer-engine`), in a browser. The house rules are in change 1, `design.md` D1. Changes 1 and 2 must be implemented first. See proposal.md for the motivation.

The storage path was proven in a spike (branch `orch/v2/opfs-spike`, `spike/opfs/`), measured in headless Chrome 159 on a loaded PC:

- Writing through a sync access handle in a worker: 100 to 235 MiB/s with CRC-32.
- A zip of 100 MB is put together in 2.5 ms, because no content is read.
- A reload in the middle of a write left a record 256 KiB behind the real size. The lock was free again after 36 ms.
- `truncate` to 20 GB failed with `QuotaExceededError` at a quota of 10 GiB, so it shows the limit before any content arrives.

A second spike (branch `orch/v2/rtc-spike`) measured 15 to 36 MiB/s between pion and Chrome in both directions on the same loaded PC, with frames of up to 256 KiB intact.

Real phones, Firefox and Safari were not tested. The owner chose to go on with desk research; "Risks / Trade-offs" lists each open point with the check that settles it.

## Goals / Non-Goals

**Goals:**

- One receive path for all browsers, with one platform branch (iOS home screen) and one fallback (memory).
- Protocol rules in modules that need neither a page nor a network, checked against the shared example files.
- An interface that knows only the feed, so change 5 can put the native engine behind it.

**Non-Goals:**

- Texts, screens, permission questions, service worker, serving of the files. Change 4b.
- Saving into a chosen folder with `showDirectoryPicker`: Chromium only. Possible later.
- Data channels in a worker, parallel files in one direction, support for browsers older than Chrome 119, Firefox 121 or Safari 17.4.
- A type checker in the build. JSDoc types are for the reader and the editor.

## Decisions

### D1. Modules

All files are in `internal/web/assets/js/`. Each one is an ES module with relative imports only. Line counts are estimates.

| Module | Job | Lines | Pure |
|---|---|---|---|
| `wire.js` | Messages of `ctrl` and signaling: build, check, limits; data frames; splitting of long pulls | 200 | yes |
| `names.js` | Check, clean, free name | 70 | yes |
| `crc32.js` | CRC-32 that can be continued | 45 | yes |
| `zip.js` | Zip headers as `Blob` parts | 120 | yes |
| `rate.js` | Speed and remaining time from `progress` events, for the interface | 35 | yes |
| `batch.js` | Batches, zip name, names inside a zip | 90 | yes |
| `sender.js` | Own items, pull queue, window, progress | 230 | yes |
| `receiver.js` | Offers, streams, credit, completion | 260 | yes |
| `engine.js` | One link: handshake, returned, restarted or new peer, dispatch to sender and receiver | 150 | yes |
| `session.js` | Host and guest: pairing, reconnect, limits, outcomes | 270 | yes |
| `signaling.js` | One WebSocket: hello, public address, ping | 110 | no |
| `link.js` | One `RTCPeerConnection`: negotiation, channels, buffer marks | 170 | no |
| `store.js` | Page side of the storage worker, index of stored files, page lock | 130 | no |
| `storeWorker.js` | Files, records, owners, clean-up, memory fallback | 270 | no |
| `save.js` | Download, share sheet | 60 | no |
| `pick.js` | `File` lists and dropped folders to files with paths | 90 | no |
| `alive.js` | Visibility, online, screen lock, notification | 80 | no |
| `feed.js` | Creates and connects all of them, events, commands, state on attaching, settings | 460 | no |
| `feedFiles.js` | The feed's part for batches, stored copies and the end of all transfers | 230 | no |

"Pure" means: no DOM, no network, no storage. What such a module needs from outside (clock, timers, random values, link, store) is passed in, so a test can replace it.

Beyond the list of the research, `engine.js`, `batch.js` and `feed.js` are new: the handshake and the rules for peers belong to neither direction, batches are rules worth testing alone, and something has to own the feed.

`rate.js` averages over the last 3 seconds. It is given the time and the bytes done, for one item or as the sum of a folder, and returns `speed` in bytes per second and `remaining` in seconds. Both are `undefined` until the first progress is 1 second old, and the interface then shows neither. The bytes of the first event are the starting point and not speed, so a resumed item does not begin with a jump. After 3 seconds without new bytes `speed` is 0 and `remaining` is `undefined`.

Rules for the code: camelCase for identifiers and string keys, `Promise.withResolvers` instead of `new Promise`, no nested ternary operators, no file above 800 lines, JSDoc types on every export.

**Contract with change 4b.** All modules are served from one folder, with their file names unchanged, and the address of this folder changes whenever any module changes. Modules reach each other only by relative addresses, so a page never mixes two versions. How the address is formed is up to change 4b. `store.js` starts the worker with `new URL("./storeWorker.js", import.meta.url)`, and the worker imports `crc32.js`. The Content Security Policy must allow workers from the site and connections to the site and to `https://api.ipify.org`.

### D2. One owner of the state

The page's main thread owns all protocol state. Handlers of messages, commands and timers run to their end without waiting. Slow work (reading, hashing, storing) runs beside them, and each result carries the number of its link and its stream. A result whose stream is not open any more is dropped, except the final step of an item. This is change 2, D2, without its goroutines.

Data frames arrive on the main thread and move to the storage worker as transferred buffers, without a copy. The worker answers each write, and only this answer counts for `credit`. So at most 8 MiB are in the hands of the page and the worker together.

Alternative considered: moving the data channels into the worker (Chrome 130, Firefox 144). Only if measuring shows that the interface becomes slow.

### D3. What a reload means

Change 2 (D6) ties `sessionId` to the state of a client. A reload loses the `File` objects and the lists, so the page is a restarted peer, always. `sessionId` therefore lives in a variable and is never stored. If it were kept in `sessionStorage`, a reloaded page would claim to be a returned peer with a state it no longer has: the other side would not offer again what the page has forgotten, and a duplicated tab would share the identifier.

| Case | `sessionId` | Peer sees | Own items | Received items |
|---|---|---|---|---|
| Link lost, page alive (also hidden or frozen) | same | returned | offered again with the same `id` | continue by themselves |
| Reload, crash, tab ended by the system | new | restarted | gone, the user adds them again | offered again; finished ones are confirmed from storage, unfinished ones continue from the record when pulled |
| `clear` | new | restarted | gone | gone from the list, except finished files that were never saved |

What survives a reload:

| Where | Key | Content |
|---|---|---|
| `localStorage` | `deviceId`, `deviceName`, `autoDownload` | identity and settings |
| `sessionStorage` | `session` | `{role, code, token, peerDeviceId, ownItems, time}` |
| private storage | `received/<key>.data`, `.json` | stored files and records |

`sessionStorage` belongs to one tab and survives a reload and a restored tab. The engine does not continue the session by itself, because the address of the page can name another code. It reports `sessionSaved`, and the interface decides. The limit of 10 minutes equals the time the server reserves a code: later the code may belong to a stranger, and a tab restored the next day must not join it.

`peerDeviceId` is the kept peer. The entry is what a restored session needs (change 2, "Restored session" and D11), so `session.js` has no rule of its own for a reload. Without a kept peer there was no open link, and the session starts as at a first contact, with the kept token.

`ownItems` exists for one sentence of the interface: that files must be chosen again. `File` objects cannot be kept, so only their number is.

A duplicated tab copies `sessionStorage`. When it continues the session, the first tab gets `replaced` (change 2, "Replaced client"). Accepted.

### D4. Storage

A dedicated worker owns the folder `received` in the origin private file system. Each item has a data file and a record file with the same key: the SHA-256 of the JSON array `[deviceId, name, size, mtime, head]`, as in change 2, D8. When the files of a key are taken, the item gets a number behind the key, also as there.

```json
{"deviceId": "…", "name": "photos/a.jpg", "size": 1048576, "mtime": 1735129800123, "head": "…",
 "stored": 1048576, "crc": 305419896, "done": true, "saved": 0, "time": 1766680000000, "page": "…",
 "check": 2596996162}
```

`time` is the last write of the record, `saved` the time of the last save or 0, `page` the random name of the page that owns the file. `check`, the last member, is the CRC-32 of the other members as written. A record is replaced in one padded write, and a write that tears between two digits of `stored` would otherwise read as valid JSON with a larger count; a record without a valid `check` is unreadable. When the flush of a new record fails, the worker writes the last durable record back before it cuts the data, so earlier bytes are kept.

| Step | What the worker does |
|---|---|
| open | Sync access handles on both files, read the record, answer with `stored`, `truncate(size)` as reservation, write the record with the own `page` |
| write | Write at the end of the stored bytes, update the CRC-32, answer |
| checkpoint | `flush` data, write record, `flush` record. Every 64 MiB and when the page becomes hidden |
| suspend | Checkpoint, `truncate(stored)`, close. On stop, failure and link loss |
| finish | `truncate(size)`, `flush` data, write record with `done`, close, answer. Then `ack` |
| discard | Close, delete both |

- `write` can store fewer bytes than given without an error. The worker treats this as lack of space.
- `truncate(size)` counts against the quota at once, so an unfinished file would occupy its full size for 7 days. `suspend` gives this back. After a crash the clean-up at the next start does it.
- A record is overwritten in place, from the start, and cut afterwards, as in the spike. If a crash leaves it damaged, the file starts at 0.
- At `finish` the record is not flushed. If a power loss takes it, the file is received again. This saves one flush for each of many small files.
- A sync access handle is exclusive, so it is also the lock between tabs.

**When a file is opened.** An item whose content is in the index is opened before its `pull` is sent, any other at its first frame: 5,000 pulled files do not mean 5,000 open handles. The index is read once at start and other tabs write later, so it only decides which of the two happens. It never gives an `offset`.

| Found on opening | Before the `pull` | At the first frame |
|---|---|---|
| nothing | `offset` 0 | item starts at 0 |
| unfinished file | `offset` is `stored` of the record read now | left alone, next numbered key, item starts at 0 |
| finished file that this page owns or can take over | no `pull`, `ack` | left alone, next numbered key |
| finished file of another open page | next numbered key, `offset` 0 | next numbered key |
| file that another item of this page uses | next numbered key, `offset` from its own record or 0 | next numbered key |
| locked by another page | tried every 250 ms for 10 seconds, then `fail` `inUse` without `stream` | `fail` `inUse` with `stream`, at once |

At the first frame the `pull` with `offset` 0 is already on its way, so the bytes of a file found there cannot be used, and writing into it would damage it. A key is free when both of its files are empty after they were opened for this page alone; the check comes after the lock, so two tabs cannot take the same one. An item that waits for a locked file is pulled later than the items behind it. At the first frame nothing waits, because the frames of the next items stand behind it in the same queue.

**Lookup of offers.** At start the worker reads all records and sends them to the page. `store.js` keeps them by content identity, so an offer without stored bytes costs nothing. When there are several files of one content, a finished one comes first, then the one with most bytes. When that one is held by another page, the next one with bytes is tried, and `inUse` is reported only if none opens. Only for a hit does it ask the worker for the record as it is now. Offers and `offersEnd` pass through one queue, so the order is kept.

**Owner of a finished file.** An unfinished file is protected by its open handle. A finished one is closed, but the page that finished it still lists it, may be waiting for the rest of its batch, or holds an object URL on it. So each page takes a Web Lock with its random name when it starts, writes this name into `page`, and keeps the lock until it is gone.

To use a finished file of another page, a tab:

1. requests the lock of that page with a limit of 1 second. If it does not get it, the page is open and the file is not touched. The wait is for a reload, where the old page can be a moment behind the new one;
2. reads the record again while it holds the lock, because another tab may have been faster;
3. writes its own name into the record and gives the lock back.

This holds for listing, confirming, removing for space and removing by age. At start the names of all pages in the records are checked at the same time, so the limit of 1 second applies once and not for each file.

**Clean-up** runs at start and every 10 minutes, with the rules of the spec. It skips what it cannot open and what belongs to another open page. Only the run at start takes over unsaved files of a closed page, because only then are they listed; a later run takes over expired files alone. An error of the clean-up never decides whether the page uses memory instead of storage, and neither does a full quota at the test write: the stored files must stay listed so the user can save or remove them.

**Lost page lock.** Safari releases a page's locks when it suspends the page. The page requests its lock again when the request is rejected and when it resumes or becomes visible, then checks the owner of the files it lists and reports those it lost as removed. A data file without a readable record counts with the time of its last change.

Alternatives considered: `createWritable` on the page keeps nothing after a crash and needs Safari 26. A stream through the service worker, as in v1, cannot resume and dies with the worker. IndexedDB copies every piece.

### D5. Memory instead of storage

The page first asks for the private folder, and the worker then writes and deletes a small test file. If either fails, the worker keeps each file as a list of buffers and answers the same messages, so no other module knows the difference. `finish` answers with a `Blob`. Bytes in memory live as long as the state of the page, so they count as held durably in the sense of change 2.

A file that does not fit into 512 MiB is refused before the pull with `fail`, reason `space`, without `stream`. The sum counts finished and unfinished files with the bytes held, and pulled ones with their full size. Otherwise two files of 300 MiB would both be pulled and one of them would fail after most of its transfer.

### D6. Quota

`estimate()` is not reliable: Chrome reports at most 10 GiB of free space whatever the real limit is. So it never refuses a file. It only decides whether the engine calls `persist()`, which raises the limit in Firefox from 10 GiB to half of the disk and asks the user there. Other browsers answer silently.

With the limit of 10 GiB, a few large files in a row would fail because of the copies kept for "save again". So when the reservation fails, saved copies go first. How much is missing cannot be asked, because `estimate()` is wrong. The worker finds out with the reservation itself. `removable` is the sum of the copies that may go:

1. `truncate(size)`. If it succeeds, nothing else happens.
2. `truncate(size - removable)`, at least the bytes already stored. If this fails, all copies together would not be enough: none is removed, and the item fails. The probe uses the reservation size of `size + 1`, because browsers round reservations up (Chrome in steps, Safari once more): the probe can refuse a file that would just fit, never the other way round.
3. Otherwise remove the oldest copy and go back to 1.

A write that fails later, because the disk itself is full, ends the item without removing anything. Firefox reports a full quota as `NS_ERROR_FILE_NO_DEVICE_SPACE` and not as `QuotaExceededError`; both count as full.

The age of 10 minutes protects a copy that the browser may still be reading for its download. Whether removing a file breaks a running download is not known; see Risks.

A batch needs space for all of its files, plus the same again in the download folder of the user.

### D7. Saving

The page keeps the `File` object of each finished item, so `save` builds the download without waiting. This matters for the share sheet, which must be opened within the tap.

- One file: `new Blob([file], {type: "application/octet-stream"})`, an object URL and a click on `<a download>`. The browser copies the file by itself.
- Several files: a zip `Blob` made of headers and the stored files. CRC-32 and size are known from the records. The time is that of `mtime`, limited to the years 1980 to 2107 of the format.
- iOS home screen (`navigator.standalone === true`): `navigator.share({files})`. If `canShare` refuses, or `share` fails for any reason other than the user closing the sheet, the copy keeps its state and the feed answers with `commandFailed`, reason `share`. There is no fallback to a normal download: it leads to the preview without a way back that this branch exists to avoid. The user can still receive the file in Safari, but has to receive it again there, because a home-screen app has a storage of its own.
- The object URL stays valid until the copy is removed.

Batches are in the engine, not in the interface: the end of a batch depends on interrupted items, failures and `offersEnd`, which the receiver knows. For automatic download the quiet time of 1 second joins small files whose offers arrive one after the other. The price is that a photo pulled together with a long video is saved only after it. The interface can save it earlier with `save`, and the zip at the end then leaves it out.

The end of the session ends every batch, and so does a link with another device. An interrupted file would otherwise keep the finished ones from being saved for ever, because nothing tells whether its sender comes back.

The spike's `zip.js` gives all entries one time and has no rule for equal names. Both are added.

Alternative considered: the library `client-zip`. It reads every byte again and returns a stream, which would need the service worker.

### D8. Sending

- A frame is read as `await new Blob([header, file.slice(from, to)]).arrayBuffer()`, so the header is in place without a copy in JavaScript.
- Frame size: `Math.min(pc.sctp.maxMessageSize, 262144)`. The property is `Infinity` when the peer has no limit. If it is missing, 65,536.
- One loop sends. It waits while more than 2 MiB are buffered, until 512 KiB are left. The marks are lower than those of the Go engine (4 MiB and 1 MiB), because `ctrl` shares the connection and a `stop` waits behind the queued data. It also wakes up on `credit`, `pull`, `stop` and the end of the link.
- `head` comes from `crypto.subtle`, one file at a time.
- Names with half of a surrogate pair become valid with `toWellFormed()`. The length limit of change 2 ("Own names that are too long") applies to the result.
- `File` objects are snapshots, so their size and time cannot be compared again as change 2 asks of native clients. Chromium refuses to read a file that changed (`NotReadableError`), and this error, `NotFoundError` and a short read count as `changed`. The item stays in the list as failed: unlike a native client, a browser cannot offer the new content by itself.

### D9. Dropped and chosen files

`feed.addFiles(files)` takes `File` objects and uses `webkitRelativePath` when it is set. `feed.addDropped(dataTransfer)` takes the data of a drop or a paste. It must read the entries before it returns, because the browser empties them afterwards. Then it walks folders with `webkitGetAsEntry`. `readEntries` returns at most 100 entries for each call, so it is called until it returns none. Every callback has an error path: in v1 one unreadable file stopped the whole drop.

### D10. Session and background

`session.js` implements the table of change 2, D11 with an injected clock. A browser cannot send WebSocket ping frames, so every check uses the message `ping`.

Phones suspend a hidden page, and then no timer runs. `alive.js` reports `visibilitychange`, `resume`, `pageshow` and `online`, and `session.js` then:

1. sends `ping` and waits 5 seconds,
2. compares the time since `disconnected` with the clock, not with a timer,
3. goes on under the rules of a lost link or a lost signaling connection.

The time for reconnecting, and for a host that is away at the first join, is counted as native clients do (change 2, "Counting the reconnect time"): a timer every 5 seconds adds the time since its last run, at least 0 and at most 60 seconds. The value of 60 seconds also fits hidden tabs in Chrome, which get one timer run per minute and so count fully. The server still limits a host: its code is reserved for 10 minutes.

`session.js` tells `engine.js` when the session has ended, before the feed sends `sessionEnded`, so that the items get the states of change 2, D5. An item with the reason `sessionEnded` is still interrupted inside the engine and continues when the same peer returns, in this page. The storage worker suspends its file as for any stop.

`pagehide` closes link and socket, so the peer learns of a reload at once instead of after 5 seconds.

The public address is requested together with each connection attempt, since a new connection often means a new network. The request has a limit of 3 seconds, and `hello` waits for it.

### D11. The feed

`createFeed(config)` returns one object. `config` holds what change 4b knows: the address of the signaling server (default: `/ws` of the page), the build identifier for `hello.version`, and a default device name. The web app computes this name from the type of device, and the desktop app passes the name of the computer to its engine. It is `hello.name` while the user has stored none. `settings.name` stays empty then, and the interface shows the default as a placeholder. For change 2 the name is no engine command: the client's function for the signaling `hello` returns it. `setName` stores the name, and so changes what this function returns for the next connection. For tests it also takes the address of the public address service.

| Member | On other engines |
|---|---|
| `subscribe(listener)` returns a function that ends it | same, over the WebSocket |
| `send(command)` | same |
| `addFiles(files)`, `addDropped(dataTransfer)` | browser only; change 5 has its own way to add paths |

Events, with the fields in `session-feed`:

| Event | Origin |
|---|---|
| `ownItem`, `ownItemRemoved`, `ownState`, `addedProblem`, `offerReceived`, `offerRemoved`, `receivedState`, `progress` | engine events of change 2, D12 |
| `server`, `code`, `joinFailed`, `linkState`, `sessionEnded` | session events of change 2, D12 |
| `reset`, `resetEnd` | feed: state on attaching |
| `sessionStarted`, `settings`, `transfersEnded`, `commandFailed` | feed |
| `browserInfo`, `sessionSaved`, `copyState` | browser only |

Commands: `host`, `join`, `end`, `addText`, `remove`, `pull`, `stop`, `dismiss`, `clear`, `setAutoDownload`, `setName`, and browser only `save`. All commands for items take a list `ids`, because one row of the interface can be a folder of 5,000 files.

Why the feed has more than D12:

- **State on attaching.** In the desktop app a reload of the window must not lose the lists, and in the browser an interface can be drawn again while the engine goes on. D12 has only changes. The feed keeps the last event of each kind for each item and for the session, and repeats them. It forgets those of the session at the next `sessionStarted` and at `clear`, so an old `code` or `sessionEnded` never appears in a new session. `resetEnd` lets the interface suppress effects such as notifications for old events.
- **`sessionStarted`.** Without it, an interface that attaches later does not know the role, nor a guest its code.
- **`away` with `connecting`.** Change 2 repeats the join by itself, so the interface has nothing to repeat and only shows the words. `joinFailed` with `away` is no end of the session.
- **`commandFailed`.** In Go a command returns an error. A JSON message cannot.
- **`settings`.** The value of the switch must come from where it is stored, which is the browser here and a file in the desktop app.
- **`clear`.** The CLI creates a new engine for each session. In a page the engine lives as long as the page, because files can be added before pairing and results stay visible after the end. The interface must clear before a session with another person, or the earlier files are offered to them. The answer is `reset`, state, `resetEnd`, the same as on attaching, so 5,000 items need no 5,000 events and the interface has one way to start from nothing.
- **`transfersEnded`.** The rule for "everything is finished" needs the interrupted items and the quiet time. The interface chooses the words and shows the notification itself (`notify.js` of change 4b).

The feed waits with the first `reset` until the storage check of D5 has ended, so `browserInfo` is always complete.

`internal/web/enginetest/testdata/feed.json` holds one example of every event and command. The desktop change checks its Go structs against the same file.

### D12. Tests

Package `internal/web/enginetest`. Everything is started from Go, no Node.js.

The helpers (test server, profile, browser, page, download, unit page) are exported and lie in normal files, not in `_test.go` files, because the tests of change 4b in `internal/web/pagetest` import them. The tests of the engine are in the external package `enginetest_test` and use the same exported helpers. No program imports the package.

- **Server:** one `httptest` server on `127.0.0.1`, which counts as a secure context. It serves the module folder, the shared example files, the test pages, a stand-in for the public address service, and `/ws` of `internal/signaling`. No test needs the internet.
- **Browser:** `chromedp` with a new profile below `$GOTMPDIR` (the system `/tmp` is in memory and has a small quota), `DBUS_SESSION_BUS_ADDRESS=disabled:` (otherwise Chrome moves out of the limits of the runner), and `--disable-features=WebRtcHideLocalIpsWithMdns`, so that no test depends on multicast. `--host-resolver-rules="MAP drop.test 127.0.0.1"` gives the test server a second address, `http://drop.test:<port>/`, that is no secure context. The start-up code of `spike/opfs/check/browser.go` is reused.
- **Unit pages:** a harness of about 60 lines runs the test modules and hands the results to Go, which reports each as a subtest. The same page can be opened by hand on a phone.
- **End to end:** the page `engine.html` creates a feed and records its events. The peer is a Go engine of `internal/transfer` with a session of `internal/rtc` and a temporary download folder. Saved files are compared by SHA-256 through `Browser.setDownloadBehavior`.
- **Situations:** reload with `Page.reload`; crash with `Page.crash` in the same profile; quota with `Storage.overrideQuotaForOrigin` (not tried yet with this storage; the fallback is a store parameter with a smaller limit); missing storage, home screen and share sheet with a script that runs before the page; link loss by closing the pion connection.
- **Rules of the code:** one Go test reads the modules and checks relative imports, the 800 lines, and that `new Promise` does not occur.

The package is skipped unless `DROP_WEB_TESTS=1` is set, because `make test` has a limit of 1 GB of memory and no browser. `make test-web` sets it, fails when no browser is found, and runs with `scripts/run.sh -m 2G -t 512 -s 600`.

Measurements move many GB and would exceed this limit. They have their own target, `make bench-web`, with `DROP_WEB_BENCH=1`, `scripts/run.sh -m 2G -t 512 -s 3600` and `go test -timeout 55m`. It loads the computer for up to an hour and is started only when the owner says that the PC is free.

Alternative considered: Playwright. It needs Node.js or its Go port with an own browser download.

## Risks / Trade-offs

Not tested on real devices. The page of the spike has parts for the checks that name one; it can be served from any HTTPS host.

| Risk | Hands-on check |
|---|---|
| Saving several GB on iOS, Safari and Firefox for Android fails or fills the memory | Parts B, C and D with 3 GB: one file and one zip, on each device; compare the size and open the zip |
| A download that starts by itself, minutes after the last tap, is blocked | Part C, "save without a tap", on each browser. If blocked: `saveByTap` for that browser |
| `truncate` does not show the limit in Firefox and Safari | Part E on both. Without it the item fails later, at a write |
| A file stays locked longer than 10 seconds after a crash | Part F on each device, and end the browser from the app switcher |
| The iOS share sheet refuses `application/octet-stream` or large files, and the user cannot save at all | In a home-screen app, save a photo, a PDF, a small zip, a file of 3 GB and a zip of 3 GB, and compare the sizes. If the type is refused: a type by extension, only for the share sheet, which changes "No peer content on the site". If the size is refused: the interface names the limit |
| An iPhone keeps the lock of a page that is gone, so its unsaved files are not listed | Finish a file in a home-screen app, end the app from the app switcher, open it again |
| A suspended page loses its unflushed bytes or does not return | Transfer 1 GB, lock the phone for 20 seconds, 2 minutes and 12 minutes, and read the offset of the next pull |
| Firefox or Safari do not notice that a chosen file was edited with the same size, and send a mixed file | Add a file of 500 MB, change one byte in the middle during the transfer, compare. If unnoticed: compare `head` again before the end of the stream, which finds part of the cases |
| Removing a stored copy breaks a download that is still being copied | Save 5 GB and delete the copy at once, in each browser. Measured on 2026-12-27 in Chrome 159 on Linux with downloads of 400 MiB to 1 GiB caught in progress: revoking the address, a reload, a navigation and closing the tab are safe; removing the name of a single file is safe, but a zip is cancelled when a member not yet opened is gone; cutting a file to length 0, which the removal does first, ends the download as `completed` with a short file, or cancels a zip. The engine never removes a copy before 10 minutes after its save (`Remover`, making room) or 60 minutes (clean-up), so only a save that the browser needs longer for than that is at risk; `clear` and leaving remove nothing. Other browsers and systems: not measured |
| Android refuses a file of a cloud app after some time, which is shown as `changed` | Add a file from Google Drive, wait 10 minutes, pull |
| Two browsers with each other are much slower than a browser with the Go engine | 1 GB between two computers in one network, both directions, frames of 64 and 256 KiB |

- [Safari deletes stored data after 7 days of use without a visit to the site, and any browser does it when the disk is full] → A missing file starts at 0. The download folder of the user is not affected.
- [Chrome asks once whether a site may download several files] → One zip for each batch keeps this rare. After a refusal, `save` still works.
- [A received file needs its size twice on the disk until the copy is removed] → Accepted. It is what makes the resume possible.
- [`delivered` on the sender means stored in the browser, not saved by the user] → Accepted. A browser does not report the end of a download. An unsaved file stays for 7 days.
- [After a crash up to 64 MiB are sent again] → Same as the native clients.
- [Tabs of one browser share the `deviceId`, so a second tab that joins the same host during a working link is taken for the same peer] → Same as CLI and desktop app on one computer in change 2.
- [Chrome plans to ask for permission before a page connects to devices in the local network, date unknown] → Watch it; it would show a question at each first transfer.
- [Zips with thousands of entries use one `Blob` with thousands of parts] → A test with 5,000 files in Chrome. Other browsers belong to the first check above.

## Migration Plan

Nothing is deployed by this change. The v1 service keeps running from `main` until change 4b.

## Open Questions

- Whether one read for each frame is fast enough, or four frames should be read at once. It changes one function in `sender.js` and is settled by the measurement in tasks.md. Not measured for 2.0 (owner's decision, 2026-12-26): the sender reads one frame for each read; `make bench-web` holds the measurement.
