# Design

## Context

This change is number 4a. It is the second implementation of the wire protocol of change 2 (`v2-transfer-engine`), in a browser. The house rules are in change 1, `design.md` D1. Changes 1 and 2 must be implemented first. See proposal.md for the motivation.

A received file is streamed into a download of the browser through the service worker while it arrives, as in version 1 (decided by the owner on 2026-12-27; the first plan stored files first, see D4). The way was measured in a spike (branch `spike-stream`, tests `internal/web/enginetest/spike_*_test.go`) in Chrome 159 and Firefox 162 on Linux:

| Question | Chrome 159 | Firefox 162 |
|---|---|---|
| A hidden iframe opens the address without a tap, 4 at once and 2 later | all complete | all complete |
| `<a download>` clicked by a script | goes past the worker to the server | works |
| The worker closes early or sends too much, with `Content-Length` | reported as completed, wrong size | reported as succeeded, wrong size |
| The worker errors the stream | canceled, no file left | failed; a file of 0 bytes and a `.part` stay. Before the first byte it also shows an alert |
| The worker stops | canceled, no file left | reported as succeeded, cut |
| No keepalive | complete up to 370 s | cut at 30 s and reported as succeeded, also while chunks flow through the port |
| Keepalive to the worker every 10 s | not needed | complete through a pause of 370 s |
| The page closes or reloads | its web lock is released within 0.1 s; no `close` event on the port | the same, lock within 0.4 s; cut at 30 s and reported as succeeded when nobody errors the stream |
| The user cancels the download | `cancel()` of the stream runs at once | at once while bytes move, else at the next chunk |
| 1 GiB with a frozen disk | the pull stops, at most 1 MiB ahead of the disk | the same, the tab peaks at about 210 MiB more |
| `skipWaiting` of a new worker during a stream | the stream finishes | reported as succeeded, cut |

A second spike (branch `orch/v2/rtc-spike`) measured 15 to 36 MiB/s between pion and Chrome in both directions on a loaded PC, with frames of up to 256 KiB intact.

Real phones and Safari were not tested. The owner chose to go on with desk research; "Risks / Trade-offs" lists each open point with the check that settles it.

## Goals / Non-Goals

**Goals:**

- One receive path for all browsers, without a branch for a platform, and one fallback (memory) where no service worker runs.
- Drop never shows a file as received that is not whole, whatever the browser's own list says.
- Protocol rules in modules that need neither a page nor a network, checked against the shared example files.
- An interface that knows only the feed, so change 5 can put the native engine behind it.

**Non-Goals:**

- Texts, screens, permission questions, the other duties of the service worker, serving of the files. Change 4b.
- Resuming a received file in a browser. A download that ended early starts again from 0. A browser still serves the resume of a native receiver.
- Saving into a chosen folder with `showDirectoryPicker`: Chromium only. Possible later.
- Data channels in a worker, parallel files in one direction, support for browsers older than Chrome 119, Firefox 121 or Safari 17.4.
- A type checker in the build. JSDoc types are for the reader and the editor.

## Decisions

### D1. Modules

All files are in `internal/web/assets/js/`. Each one is an ES module with relative imports only. Line counts are estimates.

| Module | Job | Lines | Pure |
|---|---|---|---|
| `wire.js` | Messages of `ctrl` and signaling: build, check, limits; data frames; splitting of long pulls | 200 | yes |
| `names.js` | Check and clean a name | 36 | yes |
| `crc32.js` | CRC-32 that can be continued | 45 | yes |
| `zipStream.js` | A zip as a stream while its files arrive, and its exact length before | 330 | yes |
| `rate.js` | Speed and remaining time from `progress` events, for the interface | 35 | yes |
| `batch.js` | The files of one pull as one download: names, zip, what fails the whole; gathering for automatic download | 230 | yes |
| `sender.js` | Own items, pull queue, window, progress | 230 | yes |
| `receiver.js` | Offers, streams, credit, completion, what was finished before | 560 | yes |
| `engine.js` | One link: handshake, returned, restarted or new peer, dispatch to sender and receiver | 150 | yes |
| `session.js` | Host and guest: pairing, reconnect, limits, outcomes | 270 | yes |
| `kept.js` | The entry that a tab keeps of its session, with the keys of finished content | 110 | yes |
| `signaling.js` | One WebSocket: hello, public address, ping | 110 | no |
| `link.js` | One `RTCPeerConnection`: negotiation, channels, buffer marks | 170 | no |
| `download.js` | The page's side of a download: through the service worker, or in memory (D4, D5) | 400 | no |
| `pick.js` | `File` lists and dropped folders to files with paths | 90 | no |
| `alive.js` | Visibility, online, screen lock, notification | 80 | no |
| `feed.js` | Creates and connects all of them, events, commands, state on attaching, settings | 460 | no |
| `feedFiles.js` | The feed's part for the end of all transfers and the own files that are not delivered | 140 | no |

The worker's side is `internal/web/worker/downloads.js` (about 190 lines), which `serviceWorker.js` of change 4b imports. The modules `store.js`, `storeFiles.js`, `storeMemory.js`, `storeWorker.js`, `save.js` and `zip.js` of the first plan are removed.

"Pure" means: no DOM, no network, no storage. What such a module needs from outside (clock, timers, random values, link, downloads) is passed in, so a test can replace it.

Beyond the list of the research, `engine.js`, `batch.js` and `feed.js` are new: the handshake and the rules for peers belong to neither direction, batches are rules worth testing alone, and something has to own the feed.

`rate.js` averages over the last 3 seconds. It is given the time and the bytes done, for one item or as the sum of a folder, and returns `speed` in bytes per second and `remaining` in seconds. Both are `undefined` until the first progress is 1 second old, and the interface then shows neither. The bytes of the first event are the starting point and not speed, so a resumed item does not begin with a jump. After 3 seconds without new bytes `speed` is 0 and `remaining` is `undefined`.

Rules for the code: camelCase for identifiers and string keys, `Promise.withResolvers` instead of `new Promise`, no nested ternary operators, no file above 800 lines, JSDoc types on every export.

**Contract with change 4b.** All modules are served from one folder, with their file names unchanged, and the address of this folder changes whenever any module changes. Modules reach each other only by relative addresses, so a page never mixes two versions. How the address is formed is up to change 4b. The Content Security Policy must allow workers and frames from the site (`worker-src`, `frame-src 'self'`: the hidden iframe of D4), and connections to the site and to `https://api.ipify.org`. The page and the worker can be of different builds. So when the messages of D4 change one day, the first one gets another `type`: a worker that does not know it does not answer, and the page keeps the file in memory.

### D2. One owner of the state

The page's main thread owns all protocol state. Handlers of messages, commands and timers run to their end without waiting. Slow work (reading, hashing, writing into a download) runs beside them, and each result carries the number of its link and its stream. A result whose stream is not open any more is dropped, except the final step of an item. This is change 2, D2, without its goroutines.

Data frames arrive on the main thread, and their content is posted to the service worker in parts of at most 256 KiB. The page also writes the zip and computes its CRC-32.

**Credit follows the acknowledgements of the download.** The worker acknowledges a part when the browser has read it. A `write` of the page is fulfilled while fewer than 4 MiB are not acknowledged, and only then does its content count for `credit`. So a slow disk slows the sender down: at most the 8 MiB of the window wait in the page and 4 MiB more in the worker, over all downloads. The bytes that a zip adds (headers, directory) count for nothing. When a download ends early, its content that was not counted yet counts as dropped at once, and so does what still arrives for it. Every byte must be counted once in one of these ways, or the sender stops for good.

**Content before its turn.** `ctrl` and `data` are not ordered to each other: when the sender fails or withdraws a file, content of the next one can arrive before that message. So the page takes the pulled items strictly in the order of the pull. Content of a later item is held, without `credit`, until the item before it has ended, failed or been withdrawn, inside one zip and between two downloads that follow each other. The window of 8 MiB bounds it. Then the held content goes on, or counts as dropped when its download has failed. Content that waits is held as few buffers: a small frame is joined to the last waiting buffer of its file while that is below 256 KiB, so a peer that sends frames of one byte cannot make the page hold millions of them; credit still counts the bytes of each frame.

Alternative considered: moving the data channels into a worker (Chrome 130, Firefox 144). Only if measuring shows that the interface becomes slow.

### D3. What a reload means

Change 2 (D6) ties `sessionId` to the state of a client. A reload loses the `File` objects and the lists, so the page is a restarted peer, always. `sessionId` therefore lives in a variable and is never stored. If it were kept in `sessionStorage`, a reloaded page would claim to be a returned peer with a state it no longer has: the other side would not offer again what the page has forgotten, and a duplicated tab would share the identifier.

| Case | `sessionId` | Peer sees | Own items | Received items |
|---|---|---|---|---|
| Link lost, page alive (also hidden or frozen) | same | returned | offered again with the same `id` | a running download is lost and waits for a tap; finished ones stay |
| Reload, crash, tab ended by the system | new | restarted | gone, the user adds them again | a running download is lost; all items are offered again, and those that the tab remembers as finished are confirmed without a transfer (D6) |
| `clear` | new | restarted | gone | gone, also from the memory of finished files |

What survives a reload:

| Where | Key | Content |
|---|---|---|
| `localStorage` | `deviceId`, `deviceName`, `autoDownload` | identity and settings |
| `sessionStorage` | `session` | `{role, code, token, peerDeviceId, hostDeviceId, ownItems, finished, time}` |

`sessionStorage` belongs to one tab and survives a reload and a restored tab. The engine does not continue the session by itself, because the address of the page can name another code. It reports `sessionSaved`, and the interface decides. The limit of 10 minutes equals the time the server reserves a code: later the code may belong to a stranger, and a tab restored the next day must not join it.

`peerDeviceId` is the kept peer. The entry is what a restored session needs (change 2, "Restored session" and D11), so `session.js` has no rule of its own for a reload. Without a kept peer there was no open link, and the session starts as at a first contact, with the kept token. `hostDeviceId` is the host of a guest from the first pairing on, also without a link so far (change 2, "Host of a guest across a restart").

`ownItems` exists for one sentence of the interface: that files must be chosen again. `File` objects cannot be kept, so only their number is. `finished` holds the content keys of the files that this tab downloaded completely (D6).

A duplicated tab copies `sessionStorage`. When it continues the session, the first tab gets `replaced` (change 2, "Replaced client"). Accepted.

### D4. The streamed download

A received file goes into a download of the browser while it arrives. The page makes the bytes, and the service worker answers an address with them. Nothing is stored for it on the site.

**Page.** `createDownloads(env)` of `download.js` is called once for a page; `env` holds what a test replaces. `open({name, size})` begins a download and gives a sink. The answer always has the type `application/octet-stream` and a policy that allows nothing, whatever the sender says the file is: it is shown in a frame of the site itself. `size` is the exact length, which is always known: that of the file, or `zipLength` of a zip. The engine always gives `application/octet-stream` as `mime`.

| Sink | Meaning |
|---|---|
| `write(chunk)` | Copies the chunk and posts it in parts of at most 256 KiB, because larger ones were reported to get lost in Safari. Fulfilled when there is room for more: fewer than 4 MiB are not acknowledged |
| `end()` | Everything was written. Fulfilled when the browser has taken the whole file |
| `abort()` | Ends the download as failed |
| `closed` | A promise that is fulfilled once and never rejects: with nothing when the download is complete, with the reason when it ended early, also while nothing is being written. `batch.js` watches it, so that a download which the user cancels in the browser while the sender is silent ends at once |

After a failure every pending and later call rejects with an error that has one of the reasons below.

**Order between page and worker:**

1. The page takes two web locks and holds them until the download is over: one of its own for this download, and `dropDownloads`, shared by all downloads of all tabs.
2. Page to worker: `{type: "download", name, size, lock}` with a `MessagePort`. All that follows for this download goes over the port, except the keepalive. Worker: `{address: "/__download__/<random>"}`, and it asks for the lock `lock`. Without an answer in 10 seconds this download uses no worker; after two such silences in a row the page uses none any more (D5). One silence alone can be a computer that slept.
3. Page: the parts of the file as `ArrayBuffer`. It opens the address in a hidden iframe with the first part that is not the last one, or with `"end"` when the file has one part or none: the worker holds the last part back until `"end"` (see "Last part"), and a stream that fails before its first byte makes Firefox show an alert.
4. The browser fetches the address, and the worker answers with the stream, once for each address. Worker: `{ack: <bytes>}` for each part that the browser has read. The stream itself keeps nothing ahead (`highWaterMark` 0).
5. Page: `"end"`. Worker, when the address was fetched and all parts are read: closes the stream, then `"done"`. An empty file has no part, so the fetch decides there. Or page: `"abort"`, and the worker errors the stream. The worker can send `{failed: <reason>}` at any moment. `"done"` and `{failed}` are the last message.

Every 10 seconds: page to worker `{type: "keepalive"}`, worker `"alive"` on every port.

The answer has `Content-Type`, `Content-Disposition: attachment` with the name in ASCII and in UTF-8 (`filename*`), `Content-Length` equal to `size`, `X-Content-Type-Options: nosniff` and `Cache-Control: no-store`. An address below `/__download__/` that is not pending gets 404 from the worker.

**The worker counts.** `Content-Length` only gives the browser its progress bar: neither browser compares it with what arrives. So the worker adds up the bytes. More than `size`, or an `"end"` with fewer, errors the stream with the reason `size`. It never closes a stream in any other case, because closing is the one way to make a cut file look whole.

**Hidden iframe.** Chrome lets the request of `<a download>` go past the worker, and rapid clicks on a plain link cancel each other. The iframe waits for the first part, because Firefox shows an alert when a stream fails before its first byte. After a failure it is removed at once. After `"done"` it stays for 10 minutes: removed at `"done"`, a small file was lost without a sign in Chrome and in Firefox, because the browser had read the bytes but not yet written the file (measured). A kept iframe costs about 0.4 MiB in Chrome.

**Keepalive.** Firefox stops a worker 30 seconds after its last event, and messages on a port are none. So the keepalive goes to the worker itself for as long as a download is open. The answer tells a dead worker from a download that stands still. Time alone says nothing: a paused download, or one whose link was lost after the last byte, is silent, and the timers of a hidden tab can run once a minute. So only keepalives that were sent and not answered count. When the timer runs and the last two have no answer, the download has failed with the reason `worker`; otherwise the page sends the next one. A late timer thus asks again before it judges. That is 20 to 30 seconds after the end of the worker when the timers are on time. The page sends `"abort"` in any case. A living worker always answers, so a download that the user has paused, that waits for a slow disk or for a "save as" dialog goes on for as long as it takes, and what was pulled after it waits. A worker that was restarted between the announcement and the request of the frame knows no such address and answers 404; the page takes that for a lost worker, not for a download that went past it, because neither browser lets `checkFrame` see such a frame (measured: Firefox 162 with its shipped settings replaces the empty 404 by an error page that fires no `load`, Chrome loads an empty document that is ignored). Both end with the reason `worker` after 19 to 30 s, when the keepalive stays unanswered, and the next file is streamed.

**A page that goes away.** On `pagehide` the page sends `"abort"` for each open download. When it had no time for that (a crash, a tab ended by the system), its lock is released, the worker gets it and errors the stream. The port gives no signal.

**The user cancels in the browser.** `cancel()` of the stream runs, and the worker sends `{failed: "canceled"}`. Firefox runs it only at the next part when the download stands still. A full disk and any other end by the browser look the same.

**Last part.** The worker gives the last part of a file to the browser only after `"end"` has arrived. Firefox reports a cancel of the user only when the next part is enqueued: without this rule a cancel after the last part was read, and before `"end"`, ended as `"done"` (measured, 5 of 5). A file without content has no part to hold, and a cancel of it cannot be seen.

**A download that never begins.** An address that nobody fetches within 60 seconds after the page opened the iframe is dropped, with the reason `refused`. The worker takes as this moment the first part that is not the last one, or `"end"`. This is how a refusal of several downloads shows (Chrome asks once for a site, see D7).

| Reason of the sink | When | What the feed says (D11) |
|---|---|---|
| `canceled` | the browser or its user ended the download | `interrupted` |
| `refused` | the browser never began it | `refused` |
| `worker` | the worker is gone or was replaced | `interrupted` |
| `size` | the worker counted other bytes than announced | `interrupted` |
| `aborted` | the page ended it: lost link, failed or withdrawn file, stop, end of the session | what the cause demands; `interrupted` for a lost link |
| `memory` | the size is above the limit and there is no worker (D5) | refused before the `pull`; when the worker did not answer only at `open`, `commandFailed` afterwards |

**What Drop says about the file.** In Firefox a dead worker leaves a cut file that the browser's list shows as finished, and a failed download leaves pieces with the name of the file. The page cannot always tell which of the two happened: a phone can stop page, link and worker together. So one reason and one sentence cover all cases: a file that is left in the downloads folder is incomplete, whatever the browser shows.

**Update of the worker.** `skipWaiting` during a stream cuts it in Firefox. So a new worker calls it only while it holds `dropDownloads` alone, which no tab with an open download allows, and keeps the lock until its `activate` has ended. A page takes its own lock first and only then picks the worker that controls it, so it never begins a download with a worker that is about to go. Until the new worker gets the lock, it stays in its installation and asks again every second. A browser ends an installation that takes some minutes, and begins it again at a later load of the page.

**What is said to the sender.** A file is acknowledged when `end()` is fulfilled: the last byte was handed to the browser. When a download ends early for a reason that is not the file's, the receiver sends `stop` for every open stream of it, and nothing without a link. The sender then shows the file as offered. `fail` would show it as failed there, and the quick mode of the command-line client counts a failed file as done and could exit.

**Finishing.** The last step of a download begins when the end-of-stream frame of its last file arrived with all content. From then on a `withdraw` or a lost link does not cancel it (change 2, "Finishing an item"): the page has everything it needs. A stop, a dismissal and the end of the session do cancel it until `end()` is fulfilled, other than at a native client, whose last step is short: here it can wait for a dialog of the browser or a paused download, and nothing behind it would move. The sender waits for `ack` then, so the receiver sends `stop` (after a dismissal of a file that was not finished before, `decline`), and the sender shows the file as offered, or as delivered when it was acknowledged before. If the link was lost meanwhile, the file is done, and the `ack` follows when the peer offers it again.

Alternatives considered:

- Storing the file on the site first and handing out the finished copy, which could resume. Built and rejected: the copy must be removed some time, no browser tells when it has read it, and cutting it earlier makes Chrome report a short file as completed or cancel a zip (measured), so every save that takes longer than the chosen time is at risk.
- A `ReadableStream` transferred from the page to the worker. It works in both browsers, but then the worker neither counts the bytes nor has a way to error the stream.
- Asking the user for a file with `showSaveFilePicker`: Chromium only.

### D5. Memory without a service worker

Some private windows and other settings of a browser refuse service workers, and so does a page without a secure context, where no session runs anyway. Then the sink keeps the content as a list of `Blob` parts and hands it over at `end()` with an object URL and a click on `<a download>`; that address is dropped after 60 seconds. `write` is fulfilled at once.

One download may have at most 536,870,912 bytes (512 MiB), a zip with everything it adds. The size is known before the `pull`, so a command that asks for more is refused as a whole with `commandFailed` and the reason `fileLimit` for one file or `zipLimit` for several, nothing is sent to the peer, and the files stay offers. Downloads run one after the other, so the page does not hold two unfinished ones.

What was handed over stays in memory until its address is dropped. So a download opens only when its size and the bytes behind all addresses not yet dropped are at most 512 MiB together; otherwise `open` waits, about a minute at most (measured: three files of 200 MiB one after the other, the third began after 16 s in Chrome and 20 s in Firefox). A cancel, a lost link or the end of the page ends the wait.

Chrome takes ten clicks on `<a download>` within a second and drops the rest silently (measured: 13 files handed over at once, 10 arrived, all reported complete). So the page hands files over from memory at most one every 200 ms, and `end()` is fulfilled at the click of its own file. The iframes of streamed downloads do not count against that limit (13 opened in one task: all arrive, in Chrome and in Firefox). The memory sink keeps small chunks in buffers of 256 KiB, and the streamed sink also waits while more than 1,024 parts are not acknowledged, so that a peer which sends tiny frames cannot make the page or the worker hold millions of pieces.

**Finding out.** The worker of a first visit is installed only after the page has loaded, so its absence is known late. The engine does not hold up the interface for this. At its start it asks `download.js` for the limit, which waits at most 10 seconds for a worker that controls the page, and asks the active one to take over a page that was loaded past it (`{type: "claim"}`). A pull within this time waits for the result. While there is no worker, `browserInfo` carries `fileLimit`; it is sent again when this changes (`controllerchange`). The leaving worker of v1 does not know downloads and does not answer; then the download uses memory, and the limit holds from then on.

**A worker that is silent only at `open`.** Then the files are pulled already. A download within the limit goes on in memory. For one above it `open` fails with `memory`: the receiver sends `stop` for its files, they are offers again without a reason (or finished as before), `commandFailed` for the `pull` follows, and then the new `browserInfo`. The pulls that wait behind it are checked in the same way at once. A group of the automatic download had no command, so it gets no `commandFailed`; its files stay for the user.

### D6. What the tab remembers as finished

The tab remembers which content it has downloaded completely, so that a reload or a restarted sender does not cause a second download. It never holds content. The key is the hexadecimal SHA-256 of the JSON array `[deviceId, name, size, mtime, head]`, the same as for the partial files of change 2, D8, so the storage of the tab shows no names. The keys are in memory and in `finished` of the kept entry (D3), at most 10,000, the oldest leave first. The entry is written when a download ends, not for each file of a zip. When the browser refuses an entry of that size, it is written without the keys.

An offer with a remembered key is shown as `done`, is answered with `ack`, and automatic download does not pull it. When the list has an earlier item of this content that was not dismissed, the new one takes its place (`replaces`), because the action to download again needs the `id` of the present offer. `clear` forgets everything. The end of the session deletes the entry of the tab, and the page itself remembers until `clear`.

A user can have deleted the file, and the browser does not tell. For that the row offers to download it again.

### D7. One pull, one download

**One file** is one download under the last segment of its cleaned name.

**Several files** of one `pull` are one zip, written by `zipStream.js` while they arrive:

- Its entries are fixed when the `pull` is sent: names, sizes, times and order are those of the pulled items, in the order of the pull. `zipLength` gives the exact length. A file that a watched folder adds later is another offer.
- It is opened with the first content, or the first end, of any of its files.
- The sender sends the files in the order of the pull (change 2, "Order of sending"). Content of a file that arrives before the end of the one before it means that this one failed or was withdrawn and that the message is still on its way. It is held (D2) until the message comes, and then the whole zip fails.
- The CRC-32 of each file follows its content in a data descriptor. The entries are deflate streams of stored blocks, which readers that do not seek accept too (Java, Android). The headers say that the zip was made on Unix, because the old `unzip` of Linux ignores the UTF-8 mark otherwise, with the mode 0600: `unzip` gives a file exactly the mode of its entry, whatever the umask is, so only the owner can read what was received.
- No file of it is acknowledged before the whole zip is closed. An acknowledged file is not offered again after a lost link, so an early `ack` would leave the user with a cut zip and no way to repeat it. Until then its files are `receiving` with all their bytes, and `sent` at the sender.

**Waiting for room.** Without a worker, a download can wait for room (D5) after its `pull`: its files are `receiving` with 0 bytes, and the sender stops at the window.

**What fails a zip:** a file of it fails at either side, is withdrawn, stopped or dismissed, the link is lost, or the download itself ends. The whole download is then aborted, also when it had not begun. The file that caused it gets its own state and reason, and all others are offered again with the note `interrupted`. Files that the user stopped or dismissed get no note. Files that were finished before stay finished, with the note `interrupted`. A zip without the missing file would look whole, and version 1 made just that.

A file that is in a running download is left out of a new pull. Each pull given without a link is sent when the link is back and `offersEnd` has arrived, as one download of those of its files that were offered again; the others are gone.

**Automatic download.** A zip needs its list at the beginning. So files are not pulled one by one, but together when `offersEnd` has arrived and no new offer came for 1 second. A folder arrives as one zip, and one more second passes before a single file. What is offered while this download runs is the next one. Without a worker, a group that is larger than the limit of D5 is not pulled and stays offered.

**The question of Chrome.** Chrome asks once for a site whether it may download several files, after the first download that no action of the user preceded. One zip for each group keeps this rare. A refusal ends as `refused` when the browser has not taken the whole file before (see "Risks / Trade-offs"), and so does a question that is open for longer than 60 seconds when the browser fetches nothing before the answer. A tap on the action to download works again after the user has allowed it.

**Downloading again.** `pull` also takes a finished item while the present link offers it: both senders serve a second pull after `delivered`. It is an ordinary download from 0. When it does not complete, the row stays `done`, because the file of the first download is in the downloads folder. When it ends without an `ack` (a stop, a lost link), the sender shows the item as delivered again, counts it once in its totals, and does not offer it to the returned peer (change 2, "Delivered item pulled again"). So the item must not wait for its peer: `offersEnd` would remove it from the list. When its user stopped it, the feed says `interrupted` too, so that nobody takes it for a complete download. A `withdraw` takes the action away and ends a second pull that runs.

Alternatives considered: a zip that leaves out a failed file (looks whole and is not); one download for each file of a folder (Chrome drops downloads that start too fast, and the folders are lost); the library `client-zip`, a dependency for what `zipStream.js` already does.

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

`session.js` tells `engine.js` when the session has ended, before the feed sends `sessionEnded`, so that the items get the states of change 2, D5. The downloads that run then are aborted. An item with the reason `sessionEnded` does not continue by itself when the same peer returns in a later session: it is offered again and waits for a tap.

`pagehide` aborts the open downloads (D4) and closes link and socket, so the peer learns of a reload at once instead of after 5 seconds.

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
| `browserInfo`, `sessionSaved` | browser only |

Commands: `host`, `join`, `end`, `addText`, `remove`, `pull`, `stop`, `dismiss`, `clear`, `setAutoDownload`, `setName`. All commands for items take a list `ids`, because one row of the interface can be a folder of 5,000 files.

Why the feed has more than D12:

- **State on attaching.** In the desktop app a reload of the window must not lose the lists, and in the browser an interface can be drawn again while the engine goes on. D12 has only changes. The feed keeps the last event of each kind for each item and for the session, and repeats them. It forgets those of the session at the next `sessionStarted` and at `clear`, so an old `code` or `sessionEnded` never appears in a new session. `resetEnd` lets the interface suppress effects such as notifications for old events.
- **`sessionStarted`.** Without it, an interface that attaches later does not know the role, nor a guest its code.
- **`away` with `connecting`.** Change 2 repeats the join by itself, so the interface has nothing to repeat and only shows the words. `joinFailed` with `away` is no end of the session.
- **`commandFailed`.** In Go a command returns an error. A JSON message cannot.
- **`settings`.** The value of the switch must come from where it is stored, which is the browser here and a file in the desktop app.
- **`clear`.** The CLI creates a new engine for each session. In a page the engine lives as long as the page, because files can be added before pairing and results stay visible after the end. The interface must clear before a session with another person, or the earlier files are offered to them. The answer is `reset`, state, `resetEnd`, the same as on attaching, so 5,000 items need no 5,000 events and the interface has one way to start from nothing.
- **`transfersEnded`.** The rule for "everything is finished" needs the interrupted items and the quiet time. The interface chooses the words and shows the notification itself (`notify.js` of change 4b).

**What the streamed download changes.** The smallest set that says the truth about a file:

| Goes | Comes |
|---|---|
| event `copyState` (`ready`, `saved`, `gone`, `name`) | `receivedState.again`: `true` with `done` while the present link still offers the file, so that it can be pulled again. When this ends, the same state comes without it |
| command `save` | `pull` also takes a `done` item that has `again` |
| `browserInfo.storage` and `browserInfo.saveByTap` | `browserInfo.fileLimit` alone says that there is no service worker, and `browserInfo` is sent again when it comes or goes |
| the value `storage` in `browserInfo.missing` | |
| the reason `share` of `commandFailed` | the reasons `fileLimit` (one file) and `zipLimit` (several together) of `commandFailed`, for a `pull` above the limit; two, because the advice differs |
| | `receivedState.reason` also with `available` and `done`: `interrupted` or `refused` |

- An interrupted download is `available` with a reason and not `failed`: nothing is wrong with the file, the sender shows it as offered, and the action is the ordinary one. `interrupted` stays a state of native engines, whose downloads continue by themselves; the browser engine never sends it.
- Such an item does not leave the list when the next link opens, as other offers do. It stays until `offersEnd`, like a failed one, and keeps its reason when it is offered again under the same `id`, or in its place under a new one (`replaces`).
- For automatic download, the content of every interrupted file counts as refused (change 2, "Refused content"), also of one whose download had not begun: after an interruption nothing is pulled again by itself, and one tap pulls it.
- The reason stays until the state changes. A repeat that only takes `again` away keeps it, or the warning about a cut file would vanish with the link. A second download that the user stopped carries `interrupted`, a first one no reason.
- With `done`, the reason belongs to a second download: the file of the first one is whole. A failure that the peer reports for a second download is `interrupted` there too.
- One reason stands for a lost link, a cancelled download and a dead worker. The page cannot always tell them apart, and what the user has to know and do is the same (D4).
- `transfersEnded` counts an interrupted download as `failed`, because nothing goes on by itself. A native engine still counts its interrupted files as running.
- `held` is always 0 in the browser engine.

The first `reset` waits for nothing any more.

`internal/web/enginetest/testdata/feed.json` holds one example of every event and command. Changes there: the two examples of `browserInfo` with `storage` and the one of a page whose storage cannot start are replaced by one without and one with `fileLimit`; the four of `copyState` and the one of `save` are removed; new are `receivedState` `done` with `again`, `available` with `interrupted`, `available` with `refused`, `done` with `interrupted` and without `again`, and `commandFailed` for `pull` with `fileLimit` and with `zipLimit`. All new ones are marked `browserOnly`. Their types exist in the desktop app too, so its test may no longer refuse every such example: it skips them, and refuses only a type that Go knows and that has no example for all engines. The desktop change checks its Go structs against the same file. The messages of the desktop app do not change: it sent none of what goes and sends none of what comes, keeps `held`, `replaces`, `savedAs` and the state `interrupted`, and still answers `save` as an unknown command with `invalid`.

### D12. Tests

Package `internal/web/enginetest`. Everything is started from Go, no Node.js.

The helpers (test server, profile, browser, page, download, unit page) are exported and lie in normal files, not in `_test.go` files, because the tests of change 4b in `internal/web/pagetest` import them. The tests of the engine are in the external package `enginetest_test` and use the same exported helpers. No program imports the package.

- **Server:** one `httptest` server on `127.0.0.1`, which counts as a secure context. It serves the module folder, the shared example files, the test pages, a stand-in for the public address service, and `/ws` of `internal/signaling`. No test needs the internet.
- **Browser:** `chromedp` with a new profile below `$GOTMPDIR` (the system `/tmp` is in memory and has a small quota), `DBUS_SESSION_BUS_ADDRESS=disabled:` (otherwise Chrome moves out of the limits of the runner), and `--disable-features=WebRtcHideLocalIpsWithMdns`, so that no test depends on multicast. `--host-resolver-rules="MAP drop.test 127.0.0.1"` gives the test server a second address, `http://drop.test:<port>/`, that is no secure context. The start-up code of `spike/opfs/check/browser.go` is reused.
- **Unit pages:** a harness of about 60 lines runs the test modules and hands the results to Go, which reports each as a subtest. The same page can be opened by hand on a phone.
- **Downloads:** pages of the test server register the real worker file and use `download.js` against it, in Chrome and in Firefox, because the two differ in what they report. Go reads the state of each download from the browser, and compares size and SHA-256 of the file. Cases: whole file, empty file, names, several at once, wrong sum, abort, cancel in the browser, stopped worker, page closed, reloaded and crashed, a pause of the user of more than 60 seconds, a sender that is silent for as long, an address that nobody fetches, an update of the worker during a stream, a page loaded with a forced reload, no worker.
- **Rules of the receiver:** `receiver.js`, `batch.js`, `engine.js` and `feed.js` run on the in-memory link with a double of `createDownloads` that can be slow, stand still, refuse, fail with each reason, and record what was written. This is where credit, the end of a zip, lost links and `again` are tested.
- **End to end:** the page `engine.html` creates a feed and records its events. The peer is a Go engine of `internal/transfer` with a session of `internal/rtc` and a temporary download folder. Downloaded files are compared by SHA-256 through `Browser.setDownloadBehavior`, zips are unpacked by Go's `archive/zip` and by the readers of the tests of `zipStream.js`.
- **Situations:** reload with `Page.reload`; crash with `Page.crash` in the same profile; no worker with a server that does not serve one; link loss by closing the pion connection.
- **Rules of the code:** one Go test reads the modules and checks relative imports, the 800 lines, and that `new Promise` does not occur.

The package is skipped unless `DROP_WEB_TESTS=1` is set, because `make test` has a limit of 1 GB of memory and no browser. `make test-web` sets it, fails when no browser is found, and runs with `scripts/run.sh -m 2G -t 512 -s 600`.

Measurements move many GB and would exceed this limit. They have their own target, `make bench-web`, with `DROP_WEB_BENCH=1`, `scripts/run.sh -m 2G -t 512 -s 3600` and `go test -timeout 55m`. It loads the computer for up to an hour and is started only when the owner says that the PC is free.

Alternative considered: Playwright. It needs Node.js or its Go port with an own browser download.

## Risks / Trade-offs

Not tested on real devices. The page of the spike has parts for the checks that name one; it can be served from any HTTPS host.

| Risk | Check that settles it |
|---|---|
| Firefox reports a cancel of the user only with the next part. While the sender is silent the row stays as downloading (measured: `closed` still open after 45 seconds; the keepalive does not help, because the worker lives; an empty part does not either). Accepted: the next content, the end of the file, a lost link or the end of the session end it | Cancel a download in Firefox while the sender is paused; go on; the row must then say the truth |
| After a forced reload (Shift) in Firefox, the request of the iframe goes past the worker although the page is claimed: every download asks the server, gets 404, and ends as `refused` after 60 seconds, until an ordinary reload (measured) | Force a reload in Firefox, download a file. Built: the page sees that its iframe loaded an answer (a download loads none), ends that download as `refused` within half a second and takes the way without a worker until the controller changes or the page is loaded again. Chrome hands the request to the worker also after a forced reload. An extension that blocks the frame would look the same |
| Chrome's real limit of 5 minutes for an installation that waits behind a download was not reached in a test (Firefox's, shortened to 21 seconds by a preference, was: the new worker took over after the next ordinary reload) | Keep a download of 6 minutes running during an update of the site, then reload |
| Safari does not stream such an answer to the end, or stops the worker. Reported: it works since iOS 15.4, was broken in 18.2 to 18.3 and repaired in 18.5; a worker was ended after 41 to 58 minutes | One file of 3 GB and one zip of 3 GB on an iPhone and on macOS; compare the sizes. A transfer of more than an hour |
| An app on the iOS home screen treats the download in another way: nothing documents it | The same two downloads from the home-screen app, and what the user sees after each. If it does not work: the page says there to use Safari |
| Safari releases the locks of a page that it suspends, so a short look at another app ends the download | Start 1 GB on an iPhone, look at another app for 3 seconds, return. If it ends: the worker asks `clients.get` for the page before it errors the stream |
| A suspended page or worker on Android cuts a download that would have gone on | Transfer 1 GB, lock the phone for 20 seconds, 2 minutes and 12 minutes; the same with a tab of Firefox that is hidden for 10 minutes, where late timers mean late keepalives. Whatever happens, the row must say the truth |
| Chrome's question about several downloads appears at a bad moment, or its refusal does not end as `refused`: when the browser has fetched the address and then neither reads nor cancels, the download would wait for ever | On Chrome for Android and on a computer: two automatic downloads in a new profile, the second once with 100 MiB and once with 10 KiB; answer after 2 minutes, refuse, close the question. The source (`download_request_limiter.cc`) was read, and the test harness does not show the question |
| Chrome drops downloads that start too fast, silently: measured for object URLs after the tenth within a second. Paced in the way without a worker (D5); streamed downloads were measured as not affected (13 at once) | 13 single files of 1 KiB, each pulled by its own command within a second, with and without a service worker: all must arrive |
| The unpacking programs of Android and Windows refuse the zip or show wrong names: deflate with stored blocks, data descriptors, more than 4 GiB | Open one zip with accents, folders and an empty file, and one of 5 GB, in the file apps of Google and Samsung, the Windows Explorer and 7-Zip |
| Small files, each its own chunk, are slower than the link | 1,000 files of 1 KiB as one zip and one file of 1 GiB, with the Go engine as peer |
| Firefox or Safari do not notice that a chosen file was edited with the same size, and send a mixed file | Add a file of 500 MB, change one byte in the middle during the transfer, compare. If unnoticed: compare `head` again before the end of the stream, which finds part of the cases |
| Android refuses a file of a cloud app after some time, which is shown as `changed` | Add a file from Google Drive, wait 10 minutes, pull |
| Two browsers with each other are much slower than a browser with the Go engine | 1 GB between two computers in one network, both directions, frames of 64 and 256 KiB |

- [In Firefox a worker that crashes or is stopped leaves a cut file that the browser's own list shows as finished] → Keepalive, lock, `"abort"` and the rule for updates leave only the crash itself and the end of the whole browser. The page notices a dead worker and says in the row that a file which is left is incomplete. The rest is accepted (owner's decision, 2026-12-27).
- [A download that ends early starts again from 0, also after 90 percent of a large file or of a zip with thousands of files] → Accepted (owner's decision). For large files over a bad network there is the desktop app, which resumes.
- [One unreadable file ends a zip of thousands] → Accepted (owner's decision). The file is shown as failed, and the next `Baixar` on the folder or `Baixar todos` leaves it out.
- [A download that the user pauses in the browser, or whose "save as" dialog stays open, holds up everything that was pulled after it, without a limit of time] → Accepted: it waits for the user, and ending it would throw away what has arrived. The row shows no speed meanwhile, and `Cancelar` ends it at any time.
- [A file is `delivered` on the sender when its last byte was handed to the browser, which can still fail to write it] → Accepted: at most 1 MiB is not on the disk then, and a browser reports nothing about it.
- [A small file, up to about 1 MiB, can be read ahead and be `done` before the user answers Chrome's question about several downloads or a "save as" dialog; after a refusal the row says finished and there is no file] → Cannot be prevented: the browser took every byte and reports nothing later. `Baixar de novo` brings the file. Check: a file of 10 KiB as the second download in the check of Chrome's question, and one in a browser that asks where to save.
- [The user deleted a downloaded file and the tab still shows it as finished] → `Baixar de novo`.
- [While new files keep being offered with less than 1 second between them, automatic download does not begin] → Accepted: it begins with the first pause. A folder that a program fills without a pause is the only known case.
- [Without a worker the whole file is in memory] → The limit of 512 MiB, as in version 1. Versions of Firefox without module service workers fall under it too, because our worker is a module.
- [Chrome shows the first bytes of an aborted download as canceled, Firefox leaves a file of 0 bytes and a `.part`] → Accepted: both look failed.
- [Tabs of one browser share the `deviceId`, so a second tab that joins the same host during a working link is taken for the same peer] → Same as CLI and desktop app on one computer in change 2.
- [Chrome plans to ask for permission before a page connects to devices in the local network, date unknown] → Watch it; it would show a question at each first transfer.

## Migration Plan

Nothing is deployed by this change. The v1 service keeps running from `main` until change 4b.

## Open Questions

- Whether one read for each frame is fast enough, or four frames should be read at once. It changes one function in `sender.js` and is settled by the measurement in tasks.md. Not measured for 2.0 (owner's decision, 2026-12-26): the sender reads one frame for each read; `make bench-web` holds the measurement.
- Whether Chrome fetches the address before its question about several downloads is answered. It decides whether a slow answer ends as `refused` after 60 seconds or simply waits. The check in "Risks / Trade-offs" settles it; it changes one limit of time in `downloads.js`.
