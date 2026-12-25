# Design

## Context

Change 1 (`v2-signaling-server`) gives this change the repository layout and house rules (its design D1), the signaling client, the server used in tests, and the capped runner. It must be implemented first. See proposal.md for the motivation.

The v1 engine (branch `develop`) proved the flow control: an 8 MiB window, a credit every 1 MiB, frames up to 256 KiB with a stream number. Its bugs came from two places: state shared between the send loop, the receive loop and the UI, and two channels with no common order.

Measured in a spike with pion v4 and Chrome on loopback under load:

- 15 to 36 MiB/s in both directions.
- pion delivers 64 KiB and 256 KiB messages intact. No SDP or candidate patching was needed.
- Chrome sends mDNS host candidates, which pion resolves by default.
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
| `lock_unix.go`, `lock_windows.go` | Lock on an open file |
| `names.go` | Checking and cleaning of received names |
| `watch.go` | Folder scan and watching |

| File in `internal/rtc` | Content |
|---|---|
| `signal.go` | Structs for the `data` of `signal` messages |
| `link.go` | One WebRTC connection as a `transfer.Link`: channels, buffer marks, candidates, connection state |
| `session.go` | Host and guest session: signaling client, pairing, reconnect timers, outcome |
| `events.go` | Event types of the session |

### D2. Engine: one goroutine owns the state

`Engine` lives longer than a link. `Engine.Serve(ctx, link)` runs one link and returns why it ended (`bye`, version mismatch, or lost). One goroutine, the engine loop, owns the items, the pull queue and the open streams. Commands, messages, watcher results and worker results all arrive there. The loop never touches the disk and never waits for the network.

Three workers do the slow work:

- The send worker reads the current item, waits for the window and the link, and writes frames. It takes the next pulled item right after the end-of-stream frame.
- The receive worker takes frames from one queue in the order of arrival, writes them, and moves finished files.
- The lookup worker checks each offer on the disk, in order: is the file already stored, and how many bytes are held. `offersEnd` passes through it too, so it cannot overtake an offer.

Each open stream has its own `context`, and cancelling it is the only way to stop an item. Each worker result carries the number of the link and the stream. Stream numbers start at 1 again on each link, so the stream alone would not tell a late result of an old link from a new one. A result of a closed stream is dropped, with one exception: the final step.

The final step of an item (time, move to the final name) runs without the `context` and cannot be cancelled. Its success always marks the item as done, whatever happened to the stream or the link in the meantime. An offer of the same item that arrives during the step waits for the result. Otherwise a link lost at this moment would make the receiver pull a file that it has just stored.

The loop counts the bytes in the receive queue over all streams. This bounds the queue at 8 MiB, and the loop always drains `data`. This matters because both channels share one SCTP receive buffer: an engine that stops reading `data` also stops receiving `ctrl`.

Alternative considered: one mutex and separate send and receive loops, as in v1. Rejected: that is where v1's stalls came from.

### D3. Interfaces

- `Link`: queue a control message without waiting, send a frame (waits while more than 4 MiB are buffered, until 1 MiB is left), the frame size, two Go channels with incoming control messages and frames, and close. Two implementations: pion and in-memory, which replaces a network.
- `Source`: open an item at an offset, and report whether it still equals its offer. Two real implementations: files here, and in change 5 the files that a user drops into the desktop window. Those have no path and are streamed from the browser window.
- `Sink`: the durable bytes of an item, open at an offset, write, finish, discard. The in-memory one for tests is a stated exception to the house rule of change 1: the engine tests need a disk that is slow, full or failing at an exact byte, which a real file system does not give on demand.

No other interface is added.

Offers are the only control messages that can be numerous without a request from the peer. The engine therefore pauses new offers while more than 1 MiB is buffered on `ctrl`. All other control messages are queued at once, so two peers cannot block each other.

### D4. Streams chosen by the receiver

`ctrl` and `data` have no common order. The receiver assigns the stream number in `pull`, so it knows each stream before its first frame can arrive, and no message has to announce a transfer. The end of a stream is a frame on `data`, so it cannot overtake content. Everything else follows from one rule: a frame whose stream is not open is dropped.

`stop`, `decline`, `ack` and `pull` all travel from the receiver to the sender on one ordered channel, so they need no stream number. `fail` from the sender does: it can cross a `stop` and a new `pull` of the same item. Without the number the receiver would close the new stream and drop its frames, and the sender would wait for an `ack` that never comes.

**Window.** `credit {bytes}` is one growing count per link and direction: the content bytes the receiver has stored or dropped. The sender subtracts it from the bytes it has sent and keeps the difference at 8 MiB or less. Nothing else frees the window. A sender that freed it on its own `fail` or `withdraw` could overrun a slow receiver that has not read this message yet, and the innocent next item would fail with `protocol`. One count also needs no rule for each way a stream can end, because every byte that arrives is stored or dropped in the end.

The sender keeps a list of the byte ranges of its streams, in the order sent, and reads the progress of each item from the count. When the receiver drops frames of a stopped item while frames of an earlier item still wait for the disk, the progress of the earlier item is ahead of the truth by the dropped bytes, at most 8 MiB, until it catches up. This affects the display only: `delivered` depends on `ack`.

Alternatives considered: the sender numbers the streams and announces them with `start`, which needs rules for frames that arrive early and for a late `start`; waiting for `ack` after each item, which costs one round trip per file.

### D5. Item states

Own items: `offered` → `queued` → `sending` → `sent` → `delivered`. `stop` and a lost link lead back to `offered`. `fail` leads to `failed` and `decline` to `declined`; both keep the item. A `pull` takes a `failed` item to `queued`. When a restarted or new peer connects, every item becomes `offered`.

Received items: `available` → `pulled` → `receiving` → `done`. `stop` leads back to `available`, `fail` to `failed`; neither is pulled again automatically. A lost link leads from `pulled` and `receiving` to `interrupted`. `dismiss` leads to `dismissed`, which hides the item. An interrupted item that its sender has not offered again when `offersEnd` arrives is removed. Its partial file stays for 7 days.

There is no timeout for `ack` or `credit`. A slow disk or a save dialog in a browser is not an error, and a dead peer is detected by the link.

### D6. Returned, restarted and new peers

`sessionId` stands for the state of a client, not for a connection. This gives three cases for each new link, and nothing else decides:

| Peer | As sender to it | As receiver from it |
|---|---|---|
| returned (same `deviceId`, same `sessionId`) | offer what it has neither acknowledged nor declined | match by `id`: finished → `ack`, dismissed → `decline`, interrupted → `pull` |
| restarted (same `deviceId`, other `sessionId`) | offer everything | match by content identity: finished and still held → `ack`, interrupted → `pull`; the rest is new |
| new (other `deviceId`) | offer everything | everything is new |

The receiver keeps its memory of finished, dismissed and interrupted items per `deviceId` for the life of the engine, so a later return works also after another device was connected in between. "Still held" means for a native client that the stored file exists with the size and time it had when it was stored.

A finished item is matched by content in memory only across a change of `sessionId`.

A native client that restarted as a receiver has no such memory, so it looks at the disk. Each finished file gets the `mtime` of its offer. An offer for which a file with the same cleaned name, size and time exists counts as held and is answered with `ack`. Two details:

- The first 64 KiB are compared with `head` as well. Archives and build tools write many files with one fixed time, so equal size and time can hide other content. The bytes are read only when size and time already match.
- The names `name (1).ext`, `name (2).ext` and so on are checked too, as far as they exist. A file that was stored as `photo (1).jpg` would otherwise arrive again as `photo (2).jpg`.

On a file system that stores times less exactly than milliseconds, such as FAT, the comparison fails and the file is stored again under a free name.

`offersEnd` marks the point where a receiver can tell that an interrupted item is gone. A sender that has just started may still be scanning a folder. If it sent `offersEnd` before the scan had ended, the receiver would drop downloads that are about to be offered. So it waits for the scan and for the 1 second in which files settle, but not for files that keep changing.

### D7. Frame size and buffers

pion 4.2.30 gives the maximum message size of the other peer in `SCTP().GetCapabilities().MaxMessageSize`, taken from its session description (read in the source). It reports 65,535 when the description has no value or 0, and refuses larger messages, so the link uses min(this value, 262,144). In a browser the value is `RTCSctpTransport.maxMessageSize`.

The receive buffer of pion stays at its default of 1 MiB until it is measured. In theory it limits one direction to 1 MiB per round trip, about 10 MiB/s at 100 ms. In the spike a larger buffer was slower under load. Task 7.4 measures 1 MiB against 8 MiB with the real engine and records the result here.

### D8. Partial files

For each item, `.drop-partial/` holds `<key>.data` and `<key>.json`. `key` is the hexadecimal SHA-256 of a JSON array with `deviceId`, `name` (as received), `size`, `mtime` and `head`. The metadata holds these five values and `bytes`, the count that was flushed to disk.

The resume point is `bytes`, not the length of the data file. After a power loss a file can have its full length with blocks that were never written, and there is no content hash to notice it. The receive worker calls `Sync` and then replaces the metadata file every 64 MiB and at every end without completion. After a crash, at most 64 MiB are sent again.

A partial file belongs to one pulled item at a time. A second item with the same key in the same process starts at 0 in its own data file, with a number added to the key.

**Lock.** The command-line client and the desktop app share one configuration, so they can have the same download directory and the same `deviceId`. An exclusive lock on the open data file (`flock` on Linux, `LockFileEx` on Windows, through `golang.org/x/sys`) keeps a second process out. The system releases it when the process dies.

- An item with durable bytes is locked when it is pulled, because its `offset` must stay true. An item without them is locked at its first frame, so 5,000 pulled files do not mean 5,000 open files.
- After taking the lock, the client checks that the path still leads to the locked file. The other process may have finished and moved it in between.
- The lock is held until the file has its final name. On Linux a file can be renamed while it is open. On Windows this should work because `os.Root` opens files with `FILE_SHARE_DELETE` (read in the source of Go 1.27). It has not been run there; see the workflow follow-up in tasks.md.
- On a file system without locks, the client goes on without one.

Clean-up runs at start. The age of a pair is the time of its metadata file, because the data file gets the `mtime` of the offer before the final move. It looks only at names that match the key pattern and that it can lock, so a foreign file in the directory survives.

### D9. Final name

All access goes through `os.Root` of the download directory, so neither a name nor a symbolic link can lead outside it. A finished item gets the `mtime` of its offer and is then moved in two steps: create the final name with `O_EXCL`, trying `name (n).ext` while it exists, and then rename the partial file over this empty file. A plain check followed by a rename could replace a file that appears in between.

The first segment of a received name loses a leading dot. If the download directory is the home directory, a peer could otherwise create `.zshenv` or `.config/autostart/x.desktop`. The same rule keeps a peer out of `.drop-partial`. Below the first segment dots stay, so a project folder arrives as it was.

This protects a home directory only on Linux. On Windows a peer could place a file under `AppData/.../Startup`, where no name begins with a dot. So the default download directory is the Downloads folder of the system and never the current directory, which is often the home directory in a terminal. A directory that the user chose is used as it is. The engine receives a directory; the default is computed in `internal/config`, which the CLI change adds.

The rules for names are implemented in `names.go`. `testdata/names.json` lists names with their cleaned form or `rejected`, so the browser client cleans names identically.

A file name on Linux can hold bytes that are not UTF-8. The sender replaces them with U+FFFD in `name`, because JSON cannot carry them.

### D10. Folder watching

`github.com/fsnotify/fsnotify` reports changes but does not descend into subfolders on every system. The watcher adds each directory itself, and scans a new directory after adding it, so files created in between are found. When the system reports lost events, the watcher scans the whole folder again and compares.

An event only marks a path as unsettled. A 250 ms tick compares size and modification time of the unsettled paths, and a path is settled when both stayed equal for 1 second. The clock is a parameter. A path that disappeared is reported as removed.

A single file that failed with `changed` goes through the same settling, without a directory watch.

The sink reports each final path with its size and time, and the watcher skips a file that still has these values. This prevents two clients that watch their download directories from sending the same file back and forth.

Alternative considered: scanning the folder every second. Simpler and works on network drives, but constant disk load for large folders.

### D11. Links and pairing

Signaling stays connected for the whole session, but link and pairing are independent. Either may drop while the other works:

| Link | Pairing | Action of the guest |
|---|---|---|
| works | works | none |
| works | ended | join again with the token, keep the link |
| lost | works | new link through the pairing |
| lost | ended | join again with the token, then a new link |

In the third row the guest cannot `join`: the server would answer `state`, because it still sees the pair. It must not `leave` either, because the host would read this as the end of the session. A new offer through the existing pairing avoids both. Each negotiation message carries `link`, so messages of an old connection are recognized. The signaling server passes `data` through unchanged.

When a device changes its network, its signaling connection dies without being closed, and a write to it does not fail for a long time. A new offer sent there would be lost. The client of change 1 closes a connection on which nothing arrives within 5 seconds after its periodic `ping`. When a link is lost the session does not wait for the next `ping`: it calls `Alive` with a limit of 5 seconds and dials again when that fails. Each dial has a limit of 10 seconds. With the host takeover and the guest return of change 1, the server accepts the new connection at once.

After a server restart the code of a lost host can belong to a stranger. A guest that had an open link therefore compares the `deviceId` in `paired` and leaves when it is another one. Otherwise it would offer its files to that host.

The host waits 35 seconds for a link, the guest 30, so the guest normally ends first. When the host's `leave` arrives first, the guest reports `unreachable` as well. For the peer of its last open link the host counts from the latest offer, because this guest stays paired and tries several times.

`leave` means that a user ended the session. A guest that ends for another reason only closes its signaling connection. After a reload, the guest is the peer of the host's last open link, so a `leave` after a failed attempt would end the host's session.

### D12. Engine and session in use

A client creates one `Engine` with its `deviceId`, its download directory, the automatic download setting and an event function, and starts a host or guest session from `internal/rtc` with it. The engine holds the `sessionId`. A client that keeps the engine for a later session returns as the same peer; one that creates a new engine starts empty.

| Command | Effect |
|---|---|
| add file, add folder, add text | Returns an `AddedID` |
| remove | Takes an item `ID` or an `AddedID`; a folder is withdrawn and no longer watched |
| pull, stop, dismiss | Take received item `ID`s |
| set automatic download | Pulls what is available when it is switched on |
| end (session) | `bye`, `leave`, and `unhost` on a host |

The event function is called by the engine loop only, one call at a time and in order. The session hands its events to the loop. The function must return quickly.

Events of the engine:

| Event | Fields | When |
|---|---|---|
| `OwnItem` | `ID`, `AddedID`, `Kind`, `Name`, `Size`, `Text` | An own item entered the list |
| `OwnItemRemoved` | `ID`, `AddedID` | Withdrawn by the user, or the file changed or is gone. A changed file returns as a new `OwnItem` with the same `AddedID` |
| `OwnState` | `ID`, `AddedID`, `State`, `Reason` | `State`: `offered`, `queued`, `sending`, `sent`, `delivered`, `declined`, `failed` |
| `AddedProblem` | `AddedID`, `Path`, `Reason` | `read`: a file cannot be read and is not offered. `watch`: a folder is not watched |
| `OfferReceived` | `ID`, `Kind`, `Name` (cleaned), `Size`, `Held`, `Text`, `Replaces` | A new offer. `Held`: durable bytes. `Replaces`: `ID` of an interrupted item with the same content, whose row it takes over |
| `OfferRemoved` | `ID` | Withdrawn, or not offered on the new link. For an interrupted item, sent when `offersEnd` arrives |
| `ReceivedState` | `ID`, `State`, `Reason`, `SavedAs` | `State`: `available`, `pulled`, `receiving`, `interrupted`, `done`, `failed`, `dismissed`. `SavedAs`: relative path of a stored file. A file that was already in the download directory gets `OfferReceived` and at once `done` |
| `Progress` | `ID`, `Own`, `Bytes`, `Size` | At most 10 per second and item |

`Reason` is a `fail` reason. An unknown one from the peer is reported as `unknown`.

Events of the session:

| Event | Fields | When |
|---|---|---|
| `Server` | `State`, `ClientVersion`, `Version` | `State`: `connected` (after each `welcome`, with both versions), `disconnected` |
| `Code` | `Code` | The host got a code, also when it differs from the earlier one |
| `JoinFailed` | `Reason`, `RetryAfter` | Each `joinFailed`: `invalid`, `away`, `busy`, `state`, `rateLimited` |
| `LinkState` | `State`, `DeviceID`, `PeerName`, `LAN`, `Peer`, `Reason`, `PeerVersion` | See below |
| `SessionEnded` | `Outcome`, `Reason`, `RetryAfter`, `PeerVersion` | Last event of a session |

`LinkState.State` is `connecting` (paired, no link yet), `connected`, `reconnecting` (an open link was lost), or `waiting` (only on a host: the attempt ended and the host waits for the next join). `Peer` is `returned`, `restarted` or `new` and is set with `connected`. `Reason` is set with `waiting`: `unreachable`, `updateNeeded` or `left`.

`SessionEnded.Outcome` is `ended`, `lost`, `unreachable`, `updateNeeded`, `replaced`, `joinFailed`, `serverUnreachable`, `serverUnsupported` or `noCode`. `Reason` and `RetryAfter` belong to `joinFailed`.

## Risks / Trade-offs

- [While the host waits for its peer, another guest with the code can connect and pull the offered files] → Same exposure as a waiting host, accepted in change 1. A device with another `deviceId` cannot disturb a working link.
- [A stranger who guessed the code and opens a link can end the host's session with `bye`] → Accepted. A failed connection or a wrong version does not end it.
- [Without a content hash, a resumed file is trusted by name, size, time, sender and first 64 KiB] → An edit changes the modification time, so a wrong resume needs an edit after the first 64 KiB with the same size and a time that was set back.
- [After a crash or a power loss up to 64 MiB are sent again] → Accepted. After a lost link the count is flushed, so nothing is repeated.
- [A peer can offer items without limit and fill memory] → Accepted: the user paired with the peer, and names and texts have a size limit.
- [The Linux limit for watched directories can be reached in very large trees] → `AddedProblem` names the folder that is not watched. Its existing files are still offered.
- [Network drives may report no changes and may not support locks] → Existing content is sent; new files there may be missed. To be documented with the CLI.
- [A user who chooses the home directory on Windows as the download directory lets a peer place files in the startup folder] → Accepted: it is an explicit choice. The default is the Downloads folder.
- [A file that was edited after it was received, with its size and time kept, counts as held] → Needs a time that was set back on purpose.

## Migration Plan

Nothing is deployed by this change. The v1 service keeps running from `main`.

## Open Questions

- The size of pion's receive buffer. It changes one constant and is settled by the measurement in task 7.4.
