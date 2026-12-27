# Design

## Context

Change 1 (`v2-signaling-server`) gives this change the repository layout and house rules (its design D1), the signaling client, the server used in tests, and the capped runner. It must be implemented first. See proposal.md for the motivation.

The v1 engine (branch `develop`) proved the flow control: an 8 MiB window, a credit every 1 MiB, frames up to 256 KiB with a stream number. Its bugs came from two places: state shared between the send loop, the receive loop and the UI, and two channels with no common order.

Measured in a spike with pion v4 and Chrome on loopback under load:

- 15 to 36 MiB/s in both directions.
- pion delivers 64 KiB and 256 KiB messages intact. No SDP or candidate patching was needed.
- Chrome sends mDNS host candidates, which pion resolves by default.
- Firefox hides its host addresses behind mDNS names too, and never checks a loopback address of its peer: a native client that offers 127.0.0.1 beside a network address can choose that pair for good, and the link to a Firefox host on the same computer does not open. So a native client leaves the loopback interface out whenever another interface has an address.
- Chrome's maximum message size is 262,144 bytes, pion offers 1,073,741,823. Firefox reports about 1 GiB.
- pion's `OnBufferedAmountLow` fires reliably when the amount falls below the mark.
- pion's receive buffer is 1 MiB by default.

## Goals / Non-Goals

**Goals:**

- One owner for the engine state, so that a stop, a reconnect and a withdraw cannot race with each other.
- Every protocol rule testable with an in-memory link, without a network.
- A wire format that the JavaScript client can be checked against with shared data files.
- Events that carry everything a user interface shows, so no client reads engine state.

**Non-Goals:**

- Parallel files in one direction, compression, a content hash of the whole file.
- Keeping permissions or empty directories.
- ICE restart. A new link with a resume point does the same job with fewer states.
- An application-level ping between peers. ICE already checks the path.
- User-visible texts. Events carry codes and data; the clients choose the words.

## Decisions

### D1. Packages and files

`internal/transfer` knows nothing about WebRTC or signaling. `internal/rtc` imports `internal/transfer` and `internal/signaling`.

| File in `internal/transfer` | Content |
|---|---|
| `messages.go` | Structs for the `ctrl` messages, `Encode`, `Decode`, field validation, protocol constants |
| `frame.go` | Data frame header, frame size from the peer's maximum |
| `link.go` | The `Link` interface |
| `memlink_test.go` | In-memory link pair with control over delay and order between the two channels |
| `engine.go` | `Engine`: state, commands, message dispatch, rules for returned, restarted and new peers |
| `send.go` | Pull queue, sending, window |
| `receive.go` | Open streams, receiving, credits |
| `events.go` | Event types of the engine |
| `source.go` | `Source` interface and the file implementation, `head` hash, change check |
| `sink.go` | `Sink` interface and the file implementation, free name, final move |
| `partial.go` | Partial files: key, metadata, durable count, clean-up |
| `names.go` | Checking and cleaning of received names |
| `watch.go`, `watch_scan.go` | Folder scan and watching, settling |
| `folders.go` | Added folders in the engine: watchers, their reports as commands of the loop, received files not offered back |
| `watch_windows.go`, `watch_other.go` | Whether another program has a file open for writing |

| File in `internal/rtc` | Content |
|---|---|
| `signal.go` | Structs for the `data` of `signal` messages |
| `link.go` | One WebRTC connection as a `transfer.Link`: channels, buffer marks, candidates, connection state |
| `session.go` | Host and guest session: signaling client, pairing, reconnect timers, outcome |
| `events.go` | Event types of the session |

The lock on an open file is in `internal/filelock`, which `internal/config` uses too. `internal/transfer` began with a copy of its own (`lock_unix.go`, `lock_windows.go`); task 5.4 removes it.

### D2. Engine: one goroutine owns the state

`Engine` lives longer than a link. `Engine.Serve(ctx, link)` runs one link and returns why it ended (`bye`, version mismatch, or lost). One goroutine, the engine loop, owns the items, the pull queue and the open streams. Commands, messages, watcher results and worker results all arrive there. The loop never touches the disk and never waits for the network.

Three workers do the slow work:

- The send worker reads the current item, waits for the window and the link, and writes frames. It takes the next pulled item right after the end-of-stream frame.
- The receive worker takes frames from one queue in the order of arrival, writes them, and moves finished files.
- The lookup worker checks each offer on the disk, in order: is the file already stored, and how many bytes are held. `offersEnd` passes through it too, so it cannot overtake an offer.

Each open stream has its own `context`, and cancelling it is the only way to stop an item. Each worker result carries the number of the link and the stream. Stream numbers start at 1 again on each link, so the stream alone would not tell a late result of an old link from a new one. A result of a closed stream is dropped, with one exception: the final step.

The final step of an item runs without the `context` and cannot be cancelled. It starts when the end-of-stream frame arrives with all bytes of the item, so it covers the writes still queued (at most the window), the time and the move to the final name; small files therefore do not pile up open while their writes wait. A stop or a dismissal that arrives during the step is ignored, and the item is acknowledged. Its success always marks the item as done, whatever happened to the stream or the link in the meantime. An offer of the same item that arrives during the step waits for the result. Otherwise a link lost at this moment would make the receiver pull a file that it has just stored.

The loop counts the bytes in the receive queue over all streams. This bounds the queue at 8 MiB, and the loop always drains `data`. This matters because both channels share one SCTP receive buffer: an engine that stops reading `data` also stops receiving `ctrl`.

Alternative considered: one mutex and separate send and receive loops, as in v1. Rejected: that is where v1's stalls came from.

### D3. Interfaces

- `Link`: queue a control message without waiting, send a frame (waits while more than 4 MiB are buffered, until 1 MiB is left), the frame size, two Go channels with incoming control messages and frames, and close. Two implementations: pion and in-memory, which replaces a network.
- `Source`: open an item at an offset, and report whether it still equals its offer. One real implementation, files; tests add sources that fail or change at a chosen byte. The desktop app (change 5) adds dropped files by their real path, so it needs no second one.
- `Sink`: the durable bytes of an item, open at an offset, write, finish, discard. The in-memory one for tests is a stated exception to the house rule of change 1: the engine tests need a disk that is slow, full or failing at an exact byte, which a real file system does not give on demand.

No other interface is added.

Offers are the only control messages that can be numerous without a request from the peer. The engine therefore pauses new offers while more than 1 MiB is buffered on `ctrl`. All other control messages are queued at once, so two peers cannot block each other.

### D4. Streams chosen by the receiver

`ctrl` and `data` have no common order. The receiver assigns the stream number in `pull`, so it knows each stream before its first frame can arrive, and no message has to announce a transfer. The end of a stream is a frame on `data`, so it cannot overtake content. Everything else follows from one rule: a frame whose stream is not open is dropped.

`stop`, `decline`, `ack` and `pull` all travel from the receiver to the sender on one ordered channel, so they need no stream number. `fail` from the sender does: it can cross a `stop` and a new `pull` of the same item. Without the number the receiver would close the new stream and drop its frames, and the sender would wait for an `ack` that never comes.

**Window.** `credit {bytes}` is one growing count per link and direction: the content bytes the receiver has stored or dropped. The sender subtracts it from the bytes it has sent and keeps the difference at 8 MiB or less. Nothing else frees the window. A sender that freed it on its own `fail` or `withdraw` could overrun a slow receiver that has not read this message yet, and the innocent next item would fail with `protocol`. One count also needs no rule for each way a stream can end, because every byte that arrives is stored or dropped in the end.

**Limits against a peer that misbehaves.** Both engines hold the same four limits. A receiver accepts at most 32 streams that have content and no end; a further one fails with `protocol`. 32 and not fewer, because `ctrl` can lag behind `data`: a late `fail` must not hit an honest sender whose earlier streams the receiver has just failed. Content of a stream whose write is still running is joined up to 16 KiB, so frames of 1 byte cost one write per 16 KiB and not one each. A stream that closes leaves the sender's pull queue at once, and neighbouring closed byte ranges are merged. Control output that the peer does not read ends the link as lost at 64 MiB (8 MiB in a browser, which refuses to queue more than 16 MiB on a channel), and `credit` waits while more than 1 MiB is queued, which loses nothing because the count is cumulative.

The sender keeps a list of the byte ranges of its streams, in the order sent, and reads the progress of each item from the count. When the receiver drops frames of a stopped item while frames of an earlier item still wait for the disk, the progress of the earlier item is ahead of the truth by the dropped bytes, at most 8 MiB, until it catches up. This affects the display only: `delivered` depends on `ack`.

Alternatives considered: the sender numbers the streams and announces them with `start`, which needs rules for frames that arrive early and for a late `start`; waiting for `ack` after each item, which costs one round trip per file.

### D5. Item states

Own items: `offered` → `queued` → `sending` → `sent` → `delivered`. `stop` and a lost link lead back to `offered`, or to `delivered` when the peer had acknowledged the item before and only pulled it again. `fail` leads to `failed` and `decline` to `declined`; both keep the item. A `pull` takes a `failed` item to `queued`. When a restarted or new peer connects, every item becomes `offered`. A file whose name is longer than 1,024 bytes never becomes an item: it is reported with `AddedProblem` and reason `name`.

Received items: `available` → `pulled` → `receiving` → `done`. `stop` leads back to `available`, `fail` to `failed`; neither is pulled again automatically. A lost link leads from `pulled` and `receiving` to `interrupted`; a browser, which streams content into a download and holds none of it, leads them back to `available` instead and waits for its user (`v2-web-engine`). `dismiss` leads to `dismissed`, which hides the item. A text is `done` directly after its offer. A `done` item can be dismissed too: nothing is sent, the file stays, and the item still counts as finished, so a later offer of it gets `ack`. A sender serves another `pull` of a delivered item on the same link, which only a browser sends. So `withdraw` is sent for a delivered item too when its user removes it, and a receiver that has finished the item keeps it. An interrupted item that its sender has not offered again when `offersEnd` arrives is removed. Its partial file stays for 7 days.

**Without a link.** Offers that were not pulled stay listed until the next link opens. Pulling one in the meantime leads to `pulled`, and the engine treats it like an interrupted item: the `pull` is sent when the same peer offers it again, and the item is removed when `offersEnd` arrives without it.

**End of a session.** The engine sees only links, so the session tells it when it has ended, before it reports `SessionEnded`. The result is the same for every reason:

| Item | Link lost, session goes on | Session ended |
|---|---|---|
| own `queued`, `sending`, `sent` | `offered`; `delivered` when acknowledged before | the same |
| own `delivered`, `declined`, `failed` | unchanged | unchanged |
| received `available` | unchanged | unchanged |
| received `pulled`, `receiving` | `interrupted` | `failed` with `sessionEnded` |
| received `interrupted`, or pulled without a link | unchanged | `failed` with `sessionEnded` |

`sessionEnded` is a reason of this side only. It tells the user that nothing will happen by itself for now. Inside a native engine the item still counts as interrupted, so it continues when the same peer returns in a later session, as after a guest that gave up and joined again. A final step that is running ends as always.

There is no timeout for `ack` or `credit`. A slow disk or a save dialog in a browser is not an error, and a dead peer is detected by the link.

### D6. Returned, restarted and new peers

`sessionId` stands for the state of a client, not for a connection. This gives three cases for each new link, and nothing else decides:

| Peer | As sender to it | As receiver from it |
|---|---|---|
| returned (same `deviceId`, same `sessionId`) | offer what it has neither acknowledged nor declined | match by `id`: finished, also when dismissed later → `ack`, declined → `decline`, interrupted → `pull` (a browser: offered to its user) |
| restarted (same `deviceId`, other `sessionId`) | offer everything | match by content identity: finished and still held → `ack`, interrupted → `pull` (a browser: offered to its user); the rest is new |
| new (other `deviceId`) | offer everything | everything is new |

The receiver keeps its memory of finished, declined and interrupted items per `deviceId` for the life of the engine, so a later return works also after another device was connected in between. "Still held" means for a native client that the stored file exists with the size and time it had when it was stored. A browser cannot look at its downloads, so it remembers the content identities of the files that its tab has finished and counts them as held (`v2-web-engine`, D6).

A finished item is matched by content in memory only across a change of `sessionId`.

A native client that restarted as a receiver has no such memory, so it looks at the disk. Each finished file gets the `mtime` of its offer. An offer for which a file with the same cleaned name, size and time exists counts as held and is answered with `ack`. Two details:

- The first 64 KiB are compared with `head` as well. Archives and build tools write many files with one fixed time, so equal size and time can hide other content. The bytes are read only when size and time already match.
- The names `name (1).ext`, `name (2).ext` and so on are checked too, as far as they exist. A file that was stored as `photo (1).jpg` would otherwise arrive again as `photo (2).jpg`.

An offer can match an item that is already listed under another `id`: an interrupted one, one that was pulled without a link, or, only in a browser, a finished file that a restarted sender offers again. The new item then takes the place of the listed one (`Replaces`), so the content appears once.

On a file system that stores times less exactly than milliseconds, such as FAT, the comparison fails and the file is stored again under a free name.

`offersEnd` marks the point where a receiver can tell that an interrupted or failed item is gone: it removes those that this link did not offer, after a final step of an earlier link has ended. A sender that has just started may still be scanning a folder. If it sent `offersEnd` before the scan had ended, the receiver would drop downloads that are about to be offered. So it waits for the scan and for the 1 second in which files settle, but not for files that keep changing. The watcher reports this moment once for each added folder (D10).

### D7. Frame size and buffers

pion 4.2.30 gives the maximum message size of the other peer in `SCTP().GetCapabilities().MaxMessageSize`, taken from its session description (read in the source). It reports 65,535 when the description has no value or 0, and refuses larger messages, so the link uses min(this value, 262,144). In a browser the value is `RTCSctpTransport.maxMessageSize`.

The receive buffer of pion stays at its default of 1 MiB until it is measured. In theory it limits one direction to 1 MiB per round trip, about 10 MiB/s at 100 ms. In the spike a larger buffer was slower under load. Task 7.4 measures 1 MiB against 8 MiB with the real engine and records the result here.

### D8. Partial files

For each item, `.drop-partial/` holds `<key>.data` and `<key>.json`. `key` is the hexadecimal SHA-256 of a JSON array with `deviceId`, `name` (as received), `size`, `mtime` and `head`. The metadata holds these five values, `bytes`, the count that was flushed to disk, and during the final step `final`, the name that this step is about to create (D9).

The resume point is `bytes`, not the length of the data file. After a power loss a file can have its full length with blocks that were never written, and there is no content hash to notice it. The receive worker calls `Sync` and then replaces the metadata file every 64 MiB and at every end without completion. After a crash, at most 64 MiB are sent again.

A partial file belongs to one pulled item at a time. A second item with the same key in the same process uses the key with a number, `<key>-1`, then `<key>-2`. The choice goes through these names in order, skips those that an open item uses, and takes the first that holds durable bytes, otherwise the first free one. So two interrupted items with the same content both continue.

**Lock.** The command-line client and the desktop app share one configuration, so they can have the same download directory and the same `deviceId`. An exclusive lock on the open data file (`internal/filelock`: `flock` on Linux, `LockFileEx` on Windows) keeps a second process out. The system releases it when the process dies.

- An item with durable bytes is locked when it is pulled, because its `offset` must stay true. An item without them is locked at its first frame, so 5,000 pulled files do not mean 5,000 open files.
- After taking the lock, the client checks that the path still leads to the locked file. The other process may have finished and moved it in between.
- The lock is held until the file has its final name. On Linux a file can be renamed while it is open. On Windows this should work because `os.Root` opens files with `FILE_SHARE_DELETE` (read in the source of Go 1.27). It has not been run there; see the workflow follow-up in tasks.md.
- On a file system without locks, the client goes on without one.

Clean-up runs at start. The age of a pair is the time of its metadata file, because the data file gets the `mtime` of the offer before the final move. It looks only at names that match the key pattern and that it can lock, so a foreign file in the directory survives.

### D9. Final name

All access goes through `os.Root` of the download directory, so neither a name nor a symbolic link can lead outside it. A finished item gets the `mtime` of its offer and is then moved in two steps: create the final name with `O_EXCL`, trying `name (n).ext` while it exists, and then rename the partial file over this empty file. A plain check followed by a rename could replace a file that appears in between.

A crash between the two steps leaves the empty file. So before the first step the metadata gets the full count and the name in `final`. At the next start, or when the partial file is opened again, the client removes the file under this name if all of this holds: the data file still exists, so it was not moved; the file is regular and empty; and its time is 0 to 10 seconds after that of the metadata file. A file that the user put there later fails the last check and stays.

The first segment of a received name loses a leading dot. If the download directory is the home directory, a peer could otherwise create `.zshenv` or `.config/autostart/x.desktop`. The same rule keeps a peer out of `.drop-partial`, except under another spelling: Windows gives the directory a short name such as `DROP-P~1`, and a symbolic link can lead there. So before the sink creates directories or a final name, it compares each existing directory on the path with `.drop-partial` (`os.SameFile`) and fails with `write` when they are the same. This runs on every system, so a symbolic link tests it on Linux. Below the first segment dots stay, so a project folder arrives as it was.

This protects a home directory only on Linux. On Windows a peer could place a file under `AppData/.../Startup`, where no name begins with a dot. So the default download directory is the Downloads folder of the system and never the current directory, which is often the home directory in a terminal. A directory that the user chose is used as it is. The engine receives a directory; the default is computed in `internal/config`, which the CLI change adds.

The rules for names are implemented in `names.go`. `testdata/names.json` lists names with their cleaned form or `rejected`, so the browser client cleans names identically.

A file name on Linux can hold bytes that are not UTF-8. The sender replaces them with U+FFFD in `name`, because JSON cannot carry them.

### D10. Folder watching

`github.com/fsnotify/fsnotify` reports changes but does not descend into subfolders on every system. The watcher adds each directory itself, and scans a new directory after adding it, so files created in between are found. When the system reports lost events, the watcher scans the whole folder again and compares. When a folder cannot be watched, the watcher reports it once and scans the added folder every 2 seconds from then on.

**Windows** never uses change notifications. The watcher scans every 2 seconds and applies the same settling rule. There are two reasons: each watched directory holds an open handle, which keeps the user from renaming folders inside the watched one, and a rename that changes only the case of a name is not seen. Windows also updates size and time of an open file late, so a file can look settled while a program still writes. Before a file counts as settled, it is opened with `FILE_SHARE_READ | FILE_SHARE_DELETE`, which excludes writers. A sharing violation keeps it pending.

An event only marks a path as unsettled. A 250 ms tick compares size and modification time of the unsettled paths, and a path is settled when both stayed equal for 1 second. The clock is a parameter. A path that disappeared is reported as removed.

The watcher reports once that its first scan has settled: 1 second after the end of this scan, behind the files that settled by then. The engine sends `offersEnd` when it has this report from every folder that was added before the link opened.

A single file that failed with `changed` goes through the same settling, without a directory watch.

The sink reports each final path with its size and time, and the watcher skips a file that still has these values. This prevents two clients that watch their download directories from sending the same file back and forth.

Alternative considered: scanning on every system. Simpler and works on network drives, but constant disk load for large folders. On Windows the reasons above weigh more.

### D11. Links and pairing

Signaling stays connected for the whole session, but link and pairing are independent. Either may drop while the other works:

| Link | Pairing | Action of the guest |
|---|---|---|
| works | works | none |
| works | ended | join again with the token, keep the link |
| lost | works | new link through the pairing |
| lost | ended | join again with the token, then a new link |

In the third row the guest cannot `join`: the server would answer `state`, because it still sees the pair. It must not `leave` either, because the host would read this as the end of the session. A new offer through the existing pairing avoids both. Each negotiation message carries `link`, so messages of an old connection are recognized. The signaling server passes `data` through unchanged.

When a device changes its network, its signaling connection dies without being closed, and a write to it does not fail for a long time. A new offer sent there would be lost. The client of change 1 closes a connection on which nothing arrives within 5 seconds after its periodic `ping`. When a link is lost the session does not wait for the next `ping`: it calls `Alive` with a limit of 5 seconds and dials again when that fails. Each dial has a limit of 10 seconds.

The signaling `hello` comes from a function that the client gives to the session. The session calls it before each dial, because the device name can change and a new connection often means a new network. The function belongs to the program (CLI, desktop app): it reads the current name and asks `https://api.ipify.org` for the public IPv4 address, with a limit of 3 seconds that does not count in the 10. Without an answer `publicIpv4` stays empty. `internal/transfer` and `internal/rtc` never contact that service, so their tests need no internet.

With the host takeover and the guest return of change 1, the server accepts the new connection at once.

After a server restart the code of a lost host can belong to a stranger. A guest that had an open link therefore compares the `deviceId` in `paired` and leaves when it is another one. Otherwise it would offer its files to that host.

**Reconnect time.** The limit of 10 minutes must not end the session of a laptop that slept for an hour, at the moment it wakes up. A timer runs every 5 seconds and adds the wall-clock time since its last run, at least 0 and at most 60 seconds. Time asleep therefore counts as at most 60 seconds. The browser engine counts in the same way. The same counter limits the wait for a host that is away at the first join.

**Restored session.** A session can start with a kept role, code, token and peer `deviceId`. It begins in the state "link lost, pairing ended" of the table, with the kept peer as the peer of the last open link, so no rule of its own is needed. The browser needs this after a reload. No Go client keeps these values yet, so no event of D12 carries the token; the tests of task 8.3 pass them in.

**Host away at the first join.** The guest repeats the join every 5 seconds. `away` does not count toward the rate limit of the server. Any other answer is handled as if it had been the first one. The server releases the code 10 minutes after the host left, so the usual end is `invalid`.

The host waits 35 seconds for a link, the guest 30, so the guest normally ends first. When the host's `leave` arrives first, the guest reports `unreachable` as well. For the peer of its last open link the host counts from the latest offer, because this guest stays paired and tries several times.

`leave` means that a user ended the session. A guest that ends for another reason only closes its signaling connection. After a reload, the guest is the peer of the host's last open link, so a `leave` after a failed attempt would end the host's session.

**Host that restarted.** A native host that takes its code back without the kept peer does not know the guest of its earlier link. When the first attempt does not open within 35 seconds, it sends `leave` as for any new guest. The rule that closes this gap is on the guest alone: between two links, `left` is not the end. The guest joins again after 15 seconds. If the user of the host has really ended the session, `unhost` followed the `leave`, the join gets `invalid`, and the outcome is `ended` as before, only 15 seconds later. The pause also keeps a guest from joining in a loop when the host works with another device and answers each `paired` with `leave`.

Alternative considered: a host that ends the pairing by reconnecting instead of sending `leave`. The guest would need no rule, but each failed first attempt would cost the host its signaling connection.

**Limits against a peer.** Each refused channel and each candidate costs work and memory on this side, so both are bounded: 8 channels, 100 candidates. `ctrl` messages that arrived before the peer closed the link are still handled, because a `bye` can wait behind a burst of offers. Data frames are not: a transfer resumes.

### D12. Engine and session in use

A client creates one `Engine` with its `deviceId`, its download directory, the automatic download setting and an event function, and starts a host or guest session from `internal/rtc` with it. The session also takes the function for the signaling `hello` (D11) and, for a restored session, the kept code, token and peer `deviceId`. The engine holds the `sessionId`. A client that keeps the engine for a later session returns as the same peer; one that creates a new engine starts empty.

| Command | Effect |
|---|---|
| add file, add folder, add text | Returns an `AddedID` |
| remove | Takes an item `ID` or an `AddedID`; a folder is withdrawn and no longer watched |
| pull, stop, dismiss | Take received item `ID`s. A pull without a link waits for the peer. Dismissing a `done` item only hides it |
| set automatic download | Pulls what is available when it is switched on |
| end (session) | `bye`, `leave`, and `unhost` on a host |
| set device name | Belongs to the client program: its `hello` function returns the new name for the next signaling connection. A running pairing keeps the earlier name |

The event function is called by the engine loop only, one call at a time and in order. The session hands its events to the loop. The function must return quickly.

Events of the engine:

| Event | Fields | When |
|---|---|---|
| `OwnItem` | `ID`, `AddedID`, `Kind`, `Name`, `Size`, `Text` | An own item entered the list |
| `OwnItemRemoved` | `ID`, `AddedID` | Withdrawn by the user, or the file changed or is gone. A changed file returns as a new `OwnItem` with the same `AddedID` |
| `OwnState` | `ID`, `AddedID`, `State`, `Reason` | `State`: `offered`, `queued`, `sending`, `sent`, `delivered`, `declined`, `failed` |
| `LinkOpened` | `DeviceID` | The handshake with a peer succeeded. Comes before the session's `connected` and every item event of that link; a link that fails its handshake gives neither event. |
| `LinkEnded` | none | The link of the last `LinkOpened` ended, for any reason, also `Close`. Comes before the item states that this causes; exactly one for each `LinkOpened`, except after a panic. |
| `OffersEnded` | none | The peer's `offersEnd` arrived, every offer before it was reported or matched to an earlier item, and the removals it causes were reported. At most once per link, between `LinkOpened` and `LinkEnded`; none when the link ends earlier. |
| `AddedProblem` | `AddedID`, `Path`, `Reason` | `read`: a file cannot be read and is not offered; also sent when an added single file is gone after its offer was withdrawn, so that a client can tell "gone" from "changed and offered again". `name`: the name is longer than 1,024 bytes and the file is not offered; there is no `OwnItem` for it. `watch`: a folder cannot be watched and is scanned every 2 seconds instead. `duplicate`: the folder is already added (the same folder after symbolic links are resolved); nothing is offered for this `AddedID` |
| `OfferReceived` | `ID`, `Kind`, `Name` (cleaned), `Size`, `Held`, `Text`, `Replaces` | A new offer. `Held`: durable bytes. `Replaces`: `ID` of a listed item with the same content, whose row it takes over: one that is interrupted or was pulled without a link, or in a browser a finished one. No `OfferRemoved` follows for that item |
| `OfferRemoved` | `ID` | Withdrawn, or not offered on the new link. For an interrupted item, sent when `offersEnd` arrives |
| `ReceivedState` | `ID`, `State`, `Reason`, `SavedAs` | `State`: `available`, `pulled`, `receiving`, `interrupted`, `done`, `failed`, `dismissed`. `SavedAs`: relative path of a stored file. A text, and a file that was already in the download directory, get `OfferReceived` and at once `done` |
| `Progress` | `ID`, `Own`, `Bytes`, `Size` | At most 10 per second and item |

`Reason` is a `fail` reason. An unknown one from the peer is reported as `unknown`. `ReceivedState` has one more, `sessionEnded`, which is never sent to a peer. The states that the end of a session causes are reported before `SessionEnded`.

Texts are items, but no total counts them as files.

Events of the session:

| Event | Fields | When |
|---|---|---|
| `Server` | `State`, `ClientVersion`, `Version` | `State`: `connected` (after each `welcome`, with both versions), `disconnected` |
| `Code` | `Code` | The host got a code, also when it differs from the earlier one |
| `JoinFailed` | `Reason`, `RetryAfter` | Each `joinFailed`, also a repeated one: `invalid`, `away`, `busy`, `state`, `rateLimited` |
| `LinkState` | `State`, `DeviceID`, `PeerName`, `LAN`, `Peer`, `Reason`, `PeerVersion` | See below |
| `SessionEnded` | `Outcome`, `Reason`, `RetryAfter`, `PeerVersion` | Last event of a session |

`LinkState.State` is `connecting` (paired, no link yet; with `Reason` `away` not paired, because the host is away for a moment), `connected`, `reconnecting` (an open link was lost), or `waiting` (only on a host: the attempt ended and the host waits for the next join). `Peer` is `returned`, `restarted` or `new` and is set with `connected`. `Reason` is set with `waiting`: `unreachable`, `updateNeeded` or `left`, and with `connecting`: `away` or nothing.

`connecting` with `away` is reported once, at the first `away`, without `DeviceID` and `PeerName`. `connecting` without a reason follows when a join succeeds. A reason was chosen over a new state because it changes least: a client that does not know it shows "connecting", which is still right. A restored session begins with `reconnecting` and the kept `DeviceID`. Its first `connected` has `Peer` `new` when the engine has an empty state, because the engine knows no earlier `hello`.

`SessionEnded.Outcome` is `ended`, `lost`, `unreachable`, `updateNeeded`, `replaced`, `joinFailed`, `serverUnreachable`, `serverUnsupported` or `noCode`. `Reason` and `RetryAfter` belong to `joinFailed`; `lost` has the `Reason` `invalid` when the code is gone, so that no client offers to join it again. A first join that found the host away ends with `joinFailed` and `away` only after 10 minutes.

**Panics.** `transfer.Config` and `rtc.Config` each have `OnPanic func(value any)`. Every goroutine that the two packages start runs behind one guard: on the first panic the goroutine stops, the owner's loop ends, and the hook is called once, and `Close` and `Done` still return. The engine delivers no event after its hook. The session still shuts down as for an end where it can (`bye`, `leave`, `unhost`), so its `SessionEnded` can follow its hook. Without a hook the panic ends the process, as before. A client with a terminal in raw mode uses the hook to restore it. Goroutines inside pion cannot be guarded.

## Risks / Trade-offs

- [While the host waits for its peer, another guest with the code can connect and pull the offered files] → Same exposure as a waiting host, accepted in change 1. A device with another `deviceId` cannot disturb a working link.
- [A stranger who guessed the code and opens a link can end the host's session with `bye`] → Accepted. A failed connection or a wrong version does not end it.
- [Without a content hash, a resumed file is trusted by name, size, time, sender and first 64 KiB] → An edit changes the modification time, so a wrong resume needs an edit after the first 64 KiB with the same size and a time that was set back.
- [After a crash or a power loss up to 64 MiB are sent again] → Accepted. After a lost link the count is flushed; only frames that were still on their way or waiting to be written are sent again, at most the 8 MiB of the window.
- [A peer can offer items without limit and fill memory] → Accepted: the user paired with the peer, and names and texts have a size limit.
- [The Linux limit for watched directories can be reached in very large trees] → `AddedProblem` names the folder, and the added folder is scanned every 2 seconds instead.
- [On Windows each watched folder is scanned every 2 seconds, which costs disk load for very large trees] → Accepted, for the reasons in D10.
- [A program on Windows that keeps a file open for writing all the time, such as a log, keeps it from being offered] → Accepted: the file is not finished.
- [A guest that is reconnecting learns 15 seconds later that the user of the host ended the session] → Accepted, see D11. With a working link `bye` arrives at once.
- [Network drives may report no changes and may not support locks] → Existing content is sent; new files there may be missed. To be documented with the CLI.
- [A user who chooses the home directory on Windows as the download directory lets a peer place files in the startup folder] → Accepted: it is an explicit choice. The default is the Downloads folder.
- [A file that was edited after it was received, with its size and time kept, counts as held] → Needs a time that was set back on purpose.

## Migration Plan

Nothing is deployed by this change. The v1 service keeps running from `main`.

## Open Questions

- The size of pion's receive buffer. It changes one constant and is settled by a measurement. Not measured for 2.0 (owner's decision, 2026-12-26): it stays at pion's default of 1 MiB; `make bench` holds the measurement.
