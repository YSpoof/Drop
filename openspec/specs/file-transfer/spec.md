# file-transfer Specification

## Purpose

Moves files and text snippets between two linked devices. Defines the messages and data frames both sides exchange, how an interrupted transfer continues, how received names are made safe, and how native clients store partial files and watch folders.

## Requirements

### Requirement: File offers
A sender SHALL announce each file with `offer {id, kind: "file", name, size, mtime, head}`. `name` SHALL be a relative path in valid UTF-8 with `/` separators, 1 to 1,024 bytes long. `size` SHALL be the length in bytes. `mtime` SHALL be the modification time in whole milliseconds since 1970-01-01 UTC. `head` SHALL be the lowercase hexadecimal SHA-256 of the first min(`size`, 65,536) bytes. `size` and `mtime` SHALL fit in 53 bits.

#### Scenario: Single file
- **WHEN** a user adds `/tmp/report.pdf` of 100,000 bytes
- **THEN** the sender sends `offer` with `name` `report.pdf`, `size` 100000 and the SHA-256 of its first 65,536 bytes

#### Scenario: Empty file
- **WHEN** a user adds an empty file
- **THEN** the sender sends `offer` with `size` 0 and `head` `e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855`

### Requirement: Own names that are too long
When the `name` of an own file, as it would be sent, is longer than 1,024 bytes, the sender SHALL NOT offer the file. The file SHALL NOT become an item, and the sender SHALL report its path to the user with reason `name`. The other files of an added folder SHALL still be offered.

#### Scenario: Deep folder
- **WHEN** a user adds a folder of ten files and the `name` of one of them would be 1,100 bytes long
- **THEN** nine files are offered, and the user is told which file is not offered and why

### Requirement: Item identifiers
`id` SHALL be 32 lowercase hexadecimal characters drawn at random by the side that offers the item, so that identifiers of both directions differ. An item SHALL keep its `id` on every link for as long as the sender keeps its `sessionId`. An `id` SHALL NOT be used for other content. A receiver SHALL ignore an offer whose `id` it already received on the same link or uses for an item of its own.

#### Scenario: Both sides offer
- **WHEN** both peers offer one item each and one of them sends `fail` with an `id`
- **THEN** the other side finds exactly one item with that `id`

### Requirement: Content identity
Two offers SHALL count as the same content when they come from the same sender `deviceId` and have equal `name`, `size`, `mtime` and `head`. `name` SHALL be compared as received.

#### Scenario: Same file with a new identifier
- **WHEN** a sender restarts and offers an unchanged file with a new `id`
- **THEN** the receiver recognizes it as the same content

#### Scenario: Same file from another device
- **WHEN** another device offers a file with equal `name`, `size`, `mtime` and `head` while a download of the first device's file is interrupted
- **THEN** the receiver treats it as other content and does not continue the interrupted download with it

### Requirement: Text items
A sender SHALL send a text snippet as `offer {id, kind: "text", text}`. `text` SHALL be 1 to 16,384 bytes of UTF-8 with no control characters except tab, line feed and carriage return. The receiver SHALL remove other control characters, show the text as an item, and reply `ack {id}`. A text item SHALL NOT be pulled. An offer with a longer text or an unknown `kind` SHALL be ignored.

#### Scenario: Text is delivered
- **WHEN** a user sends the text `https://example.com`
- **THEN** the receiver shows it in its item list without a pull, and the sender reports it as delivered after `ack`

#### Scenario: Text too long
- **WHEN** a user tries to send a text of 20,000 bytes
- **THEN** the sender refuses it locally and sends no offer

### Requirement: State of a text item
A receiver SHALL report a text item as finished directly after it reported the offer. A client SHALL NOT count a text as a file in any total.

#### Scenario: Text and file
- **WHEN** a peer sends one text and one file, and both arrive
- **THEN** the text is finished at once without a pull, and the client counts one received file

### Requirement: Withdrawing an offer
The sender SHALL remove an offer with `withdraw {id}`, also when the item is sent, delivered or declined, and SHALL NOT send it for an item it did not offer on the present link. When the item is queued or being sent, the sender SHALL send no further frame of it. A sender SHALL ignore an `ack` for an item it has withdrawn.

#### Scenario: Withdrawn before a pull
- **WHEN** the sender withdraws an item that was not pulled
- **THEN** the item disappears from the receiver's list

#### Scenario: Withdrawn during the transfer
- **WHEN** the sender withdraws the item it is sending
- **THEN** it sends no further frame of that item, the receiver ends the transfer, and the next pulled item is sent

#### Scenario: Delivered item removed
- **WHEN** the user of the sender removes an item that the receiver acknowledged on this link
- **THEN** the sender sends `withdraw`, the receiver keeps the finished file, and a later `pull` is ignored

### Requirement: Withdrawn item at the receiver
When a `withdraw` arrives, the receiver SHALL remove the item and close its stream. A receiver SHALL keep an item it has finished, with its file, and SHALL end a new pull of it.

#### Scenario: Finished item pulled again
- **WHEN** a receiver pulls an item again that it has finished, and the sender withdraws it during this transfer
- **THEN** the receiver ends the transfer, and the item stays finished

### Requirement: Pull
A sender SHALL send file content only after the receiver asked for it with `pull {items: [{id, offset, stream}]}`. `offset` SHALL be the resume point, from 0 to `size`, and `stream` the number the receiver chose for this transfer. The sender SHALL ignore an `id` it does not offer. It SHALL reply `fail` with reason `protocol` when `offset` is above `size` or `stream` is not higher than every earlier one on this link.

#### Scenario: Offer without a pull
- **WHEN** a sender offers a file and the receiver sends no `pull`
- **THEN** no data frame is sent

#### Scenario: Pull of a withdrawn item
- **WHEN** a `pull` arrives for an item the sender has just withdrawn
- **THEN** the sender ignores it, and the receiver closes the stream when the `withdraw` arrives

### Requirement: Resume point
The `offset` in `pull` SHALL be a number of bytes, from the start of the item, that the receiver holds durably for the same content. It SHALL be 0 when the receiver holds none. How a client stores these bytes is not part of the protocol. The sender SHALL send the bytes from `offset` on and no earlier byte.

#### Scenario: Resumed item
- **WHEN** a receiver pulls an item with `offset` 5,000,000 on stream 4
- **THEN** the first frame of stream 4 holds the bytes from position 5,000,000

#### Scenario: Changed first bytes
- **WHEN** a receiver holds bytes of a file and the same device offers the same `name`, `size` and `mtime` with another `head`
- **THEN** the pull carries `offset` 0

#### Scenario: All bytes held
- **WHEN** a receiver holds all bytes of an item it has not finished and pulls it with `offset` equal to `size`
- **THEN** the sender sends only the end-of-stream frame

### Requirement: Stream numbers
The receiver SHALL take stream numbers from a counter that starts at 1 on each link and increases with each pulled item. A number SHALL NOT be used twice on a link and SHALL be at most 4,294,967,295. Each direction SHALL have its own counter. A stream SHALL be open from its `pull` until the receiver sends `ack`, `stop`, `decline` or `fail` for the item, or receives `withdraw` or the sender's `fail`. A receiver SHALL NOT pull an item that has an open stream.

#### Scenario: Same item twice
- **WHEN** a receiver pulled an item on stream 3, stops it, and pulls it again
- **THEN** the second pull carries a stream number higher than 3

#### Scenario: New link
- **WHEN** a new link opens after stream 12 was used on the previous one
- **THEN** the first pull carries stream 1

### Requirement: Order of sending
The sender SHALL send pulled items in the order of their pulls and SHALL NOT mix frames of two items. After the end-of-stream frame of an item it SHALL go on with the next pulled item without waiting for `ack`. The two directions SHALL be independent and MAY be active at the same time.

#### Scenario: Pull order
- **WHEN** a receiver pulls items B, A and C in this order
- **THEN** the frames of B come first, then those of A, then those of C

#### Scenario: Many small files
- **WHEN** a receiver pulls 1,000 files of 1 KiB over a link with a round trip of 50 milliseconds
- **THEN** the sender sends all of them without waiting for an `ack` between two files

#### Scenario: Both directions
- **WHEN** both peers pull a large file from each other
- **THEN** both files are transferred at the same time

### Requirement: Data frames
Each message on `data` SHALL be the stream number as a 4-byte big-endian unsigned integer, followed by content bytes in file order. A frame with no content bytes SHALL mark the end of the stream. The sender SHALL send that frame after the last content byte, and SHALL NOT send it when the item ended in any other way. A receiver SHALL ignore a message shorter than 4 bytes.

#### Scenario: Frame layout
- **WHEN** a sender sends the bytes `61 62 63` on stream 7
- **THEN** the message is `00 00 00 07 61 62 63` and the end of the stream is `00 00 00 07`

#### Scenario: Empty file
- **WHEN** a receiver pulls a file of size 0
- **THEN** the sender sends one end-of-stream frame, and the receiver replies `ack`

### Requirement: Frames of closed streams
A receiver SHALL drop every frame whose stream is not open. The content of a dropped frame SHALL NOT be stored, and SHALL count in `credit`.

#### Scenario: Late frames of a stopped item
- **WHEN** the receiver stopped the item of stream 3 and frames of stream 3 arrive before those of stream 4
- **THEN** they are dropped and the file of stream 4 contains only its own bytes

#### Scenario: Unknown stream
- **WHEN** a frame with 1,000 content bytes arrives for a stream number the receiver never used
- **THEN** it is dropped and the next `credit` includes the 1,000 bytes

### Requirement: Frame size
A frame, including its 4-byte header, SHALL be at most the maximum message size of the other peer's connection and at most 262,144 bytes. When the other peer states no maximum, the limit SHALL be 65,536 bytes. When it states that it has no limit, the limit SHALL be 262,144 bytes; a client whose WebRTC library cannot tell this from no statement MAY use 65,535 bytes. A receiver SHALL accept frames of any size up to 262,144 bytes and SHALL NOT expect equal sizes.

#### Scenario: Very large maximum
- **WHEN** the other peer states a maximum of 1,073,741,823 bytes
- **THEN** no frame is larger than 262,144 bytes

#### Scenario: Unknown maximum
- **WHEN** the other peer's session description holds no maximum message size
- **THEN** no frame is larger than 65,536 bytes

### Requirement: Send window
The sender SHALL keep the content bytes it has sent on a link minus the last `credit` at or below 8,388,608 (8 MiB), over all streams together. Only a `credit` SHALL free the window: `ack`, `stop`, `fail`, `withdraw` and the end of a stream SHALL NOT. The sender SHALL ignore a `credit` that is lower than an earlier one or above the bytes it has sent.

#### Scenario: Slow receiver
- **WHEN** a receiver stores bytes slower than the network delivers them
- **THEN** the sender pauses 8 MiB ahead of the last `credit` and the receiver holds at most 8 MiB in memory

#### Scenario: Several files in the window
- **WHEN** a receiver that stores nothing yet pulled ten files of 2 MiB
- **THEN** the sender pauses after 8 MiB in total

#### Scenario: Stop with a full window
- **WHEN** the window is full with bytes of one item and the receiver stops that item
- **THEN** the receiver drops these bytes, sends a `credit` that includes them, and the sender goes on with the next pulled item

#### Scenario: Sender ends an item with a full window
- **WHEN** the window is full and the sender sends `fail` or `withdraw` for the item it was sending
- **THEN** it sends no frame of the next item before a `credit` arrives

### Requirement: Window overrun
When a frame would make a receiver hold more than 8 MiB of content that it has neither stored nor dropped, the receiver SHALL drop the frame and end its item with `fail` and reason `protocol`.

#### Scenario: Sender ignores the window
- **WHEN** a peer sends 20 MiB while the receiver can store nothing
- **THEN** the receiver sends `fail` with reason `protocol` and holds at most 8 MiB

### Requirement: Credit
`credit {bytes}` SHALL tell how many content bytes the receiver has disposed of since the link opened, over all streams: stored, or dropped. Frame headers SHALL NOT count. Each `credit` SHALL be higher than the one before. The receiver SHALL send one at the latest when it has disposed of 1 MiB more since the last one, and whenever it has disposed of everything it received. Each direction and each link SHALL have its own count, starting at 0.

#### Scenario: Resumed item
- **WHEN** the first item of a link starts at `offset` 5,000,000 and 1,048,576 bytes of it are stored
- **THEN** the receiver sends `credit` with `bytes` 1048576

#### Scenario: Two items
- **WHEN** a receiver has stored an item of 300 bytes and dropped 200 bytes of a stopped one, and nothing else arrived
- **THEN** its last `credit` carries `bytes` 500

#### Scenario: Bytes not stored yet
- **WHEN** 4 MiB arrived and 1 MiB of them is stored
- **THEN** no `credit` is above 1 MiB

### Requirement: Progress of a sent item
The sender SHALL derive the progress of each item from `credit`, because it knows which part of the bytes it sent belongs to which item. The progress of a resumed item SHALL include its `offset`. It SHALL be used for display only.

#### Scenario: Second item of a link
- **WHEN** a sender sent an item of 3 MiB and then 2 MiB of a second item, and receives `credit` with 4 MiB
- **THEN** it reports 3 MiB for the first item and 1 MiB for the second

### Requirement: Completion
When the end-of-stream frame arrives and the stored bytes equal `size`, the receiver SHALL finish storing the item and then send `ack {id}`. When fewer bytes are stored it SHALL send `fail` with reason `size`. The sender SHALL report an item as delivered only after `ack`. There SHALL be no time limit for `ack` or `credit`.

#### Scenario: Complete file
- **WHEN** all bytes and the end-of-stream frame of an item arrived and the item is stored
- **THEN** the receiver sends `ack` and the sender reports the item as delivered

#### Scenario: Missing bytes
- **WHEN** the end-of-stream frame arrives after 900 of 1,000 bytes
- **THEN** the receiver sends `fail` with reason `size` and does not store the item as finished

### Requirement: Finishing an item
Once the last step of storing an item has begun, a stop, a dismissal, a `withdraw` or the loss of the link SHALL NOT cancel it. When it succeeds, the receiver SHALL treat the item as finished, and SHALL send `ack` on the link on which the item was received if that link is still open. An offer of the same item that arrives during this step SHALL be answered after its result.

#### Scenario: Link lost during the final move
- **WHEN** the link is lost while a file is moved to its final name, and the peer returns and offers the item before the move has ended
- **THEN** the receiver replies `ack` after the move, sends no `pull`, and the file exists only once

#### Scenario: Final step fails after a reconnect
- **WHEN** the final step fails and the item was offered again in the meantime
- **THEN** the receiver sends `fail` with reason `write` and no `stream`

### Requirement: Size limit of a received item
A receiver SHALL never store more than `size` bytes for an item. When a frame would exceed `size`, the receiver SHALL store nothing of that frame, discard what it holds of the item, and send `fail` with reason `size`.

#### Scenario: Sender sends too much
- **WHEN** a peer offers a file of 1,000 bytes and sends 1,200 bytes
- **THEN** the receiver sends `fail` with reason `size` and does not store the item

### Requirement: Stop by the receiver
A receiver SHALL end a running or queued transfer with `stop {id}` and close its stream at once. The sender SHALL then send no further frame of that item and keep the offer; "Delivered item pulled again" states what it shows for an item that was acknowledged before. The receiver MAY pull the item again later, on a new stream.

#### Scenario: Stop during the transfer
- **WHEN** a user stops a running download and other pulled items are waiting
- **THEN** the sender stops that item, keeps offering it, and sends the next pulled item

#### Scenario: Continue later
- **WHEN** a user stops a download of a native client after 30 MiB were stored and pulls it again
- **THEN** the pull carries the bytes held durably as `offset` and a new `stream`

### Requirement: Delivered item pulled again
A sender SHALL serve another `pull` of an item that the receiver acknowledged on the present link. When that transfer ends without an `ack`, for any reason except `changed`, the item SHALL be delivered again and not offered, and it SHALL NOT be offered to the returned peer. A later `decline` SHALL NOT take back an `ack`. The sender SHALL count the item in its totals once, however often the same peer pulls it.

#### Scenario: Second pull stopped
- **WHEN** a receiver acknowledged a file, pulls it again and sends `stop` in the middle
- **THEN** the sender shows the file as delivered, and a command-line client in quick mode counts it as done

#### Scenario: Link lost during the second pull
- **WHEN** the link is lost during such a transfer and the same peer returns
- **THEN** the sender shows the file as delivered and does not offer it

#### Scenario: Second pull complete
- **WHEN** the receiver acknowledges the file a second time
- **THEN** the totals of the sender hold the file once

### Requirement: Declining an offer
When the user dismisses a file that is not finished, the receiver SHALL send `decline {id}`, close its stream if one is open, and discard what it holds of the item. The sender SHALL stop sending the item, report it as declined, and keep it for a later peer. The receiver SHALL NOT pull a declined item.

#### Scenario: Offer dismissed
- **WHEN** a user removes an offer from the list without downloading it
- **THEN** the sender reports the item as declined

#### Scenario: Dismissed during the transfer
- **WHEN** a user dismisses an item that is being received
- **THEN** the sender sends no further frame of it and goes on with the next pulled item

### Requirement: Dismissing a finished item
When the user dismisses an item that is finished, a file or a text, the receiver SHALL hide it and SHALL send nothing. A native client SHALL keep the stored file. When the same `id` is offered again, the receiver SHALL keep the item hidden and reply `ack {id}`, not `decline`.

#### Scenario: List cleaned up
- **WHEN** a user dismisses a received file
- **THEN** the file stays in the download directory, and the sender still shows it as delivered

#### Scenario: Offered again
- **WHEN** a link is lost before the `ack` of a file arrived, the user dismisses the finished file, and the peer returns and offers it again
- **THEN** the receiver replies `ack` and does not show the file

### Requirement: Declined items after a reconnect
A receiver SHALL keep an item that it declined hidden when the same `id` is offered again, and SHALL reply `decline {id}` again.

#### Scenario: Decline was lost
- **WHEN** a link is lost before the sender received the `decline`, and the peer returns and offers the item with the same `id`
- **THEN** the receiver does not show it and the sender reports it as declined

### Requirement: Failure of an item
Either side SHALL report an error of one item with `fail {id, reason, stream?}`. `reason` SHALL be `read`, `changed`, `write`, `space`, `size`, `name`, `inUse` or `protocol`; the other side SHALL accept any other string as an unknown error. A failure SHALL end only that transfer and close its stream. The offer SHALL stay, and the sender SHALL go on with the next pulled item.

#### Scenario: Source cannot be read
- **WHEN** a file cannot be read while it is sent
- **THEN** the sender sends `fail` with reason `read`, both sides show the item as failed, and the next pulled item is sent

#### Scenario: Disk full
- **WHEN** the receiver has no space left to store an item
- **THEN** it sends `fail` with reason `space` and the user can pull the item again later

### Requirement: Stream of a failure
`fail` SHALL carry the `stream` of the pull it belongs to. Only a receiver SHALL omit it, and only for an item that has no open stream, for example with reason `name` or `inUse`. A receiver SHALL ignore a `fail` whose `stream` is not open.

#### Scenario: Failure of an earlier pull
- **WHEN** a receiver stops an item on stream 3, pulls it again on stream 5, and then receives `fail` with `stream` 3
- **THEN** it ignores the `fail` and stream 5 stays open

### Requirement: File changed since its offer
Before the first frame and before the end-of-stream frame, a native sender SHALL check that size and modification time of the file still equal the offer. When they differ or the file ends early, it SHALL send `fail` with reason `changed` and then `withdraw {id}`, and SHALL offer the file again with a new `id` when it is settled.

#### Scenario: File grows while it is sent
- **WHEN** a file grows while it is being sent
- **THEN** the sender sends `fail` with reason `changed` and `withdraw`, no end-of-stream frame, and later a new `offer` with the new size

#### Scenario: Same size, new content
- **WHEN** a file is rewritten with the same size while it is being sent
- **THEN** the transfer fails with reason `changed` and the receiver does not store a mixed file

### Requirement: Automatic download
Automatic download SHALL be a setting of the receiver that is not sent to the peer. When it is on, the receiver SHALL pull each file when its offer arrives. It SHALL NOT pull an item again by itself after the item failed or the user stopped it. When it is off, the receiver SHALL pull only what the user chooses. "Refused content" states what this means for a file that is offered again.

#### Scenario: Automatic download on
- **WHEN** a sender offers three files to a receiver with automatic download on
- **THEN** the receiver pulls all three without a user action

#### Scenario: Failed item
- **WHEN** an automatically pulled item fails
- **THEN** the receiver does not pull it again until the user asks for it

### Requirement: Refused content
A receiver SHALL remember the content identity of a file whose download the user stopped or declined before it was complete, or that failed with a reason other than `changed`, and SHALL NOT pull an offer with that content identity by itself, also when the sender offers it under a new `id` or automatic download is switched on later. A pull by the user SHALL end this for that content. The memory MAY be limited in size, oldest first.

#### Scenario: Failed file offered again
- **WHEN** a download fails for lack of space, the sender restarts and offers the same file under a new `id`, and automatic download is on
- **THEN** the receiver lists the offer and does not pull it until the user asks

#### Scenario: Changed file
- **WHEN** a download fails with reason `changed` and the sender offers the file again
- **THEN** a receiver with automatic download on pulls it

### Requirement: Offers to a returned peer
After the handshake on a new link with a returned peer (same `deviceId` and `sessionId`), a sender SHALL offer, in list order and with their earlier `id`, the items that this peer has neither acknowledged nor declined.

#### Scenario: Reconnect
- **WHEN** a link is lost after two of five files were acknowledged and the same peer returns
- **THEN** the sender offers the other three with the same identifiers

### Requirement: Failure repeated to a returned peer
When an item whose transfer the receiver failed is offered again with the same `id`, the receiver SHALL repeat `fail` with that reason and no `stream`, because its first `fail` may have been lost with the link. A sender SHALL ignore a repeated `fail` with the reason it already holds.

#### Scenario: Failure lost with the link
- **WHEN** a receiver fails an item for lack of space, the link is lost before the sender reads the `fail`, and the same peer returns
- **THEN** the sender learns the failure on the new link and shows the item as failed

### Requirement: Offers to a restarted or new peer
After the handshake on a link with any other peer, a sender SHALL offer every item in its list, also items that an earlier peer acknowledged or declined, and SHALL report them as offered again. This includes a peer with the same `deviceId` and another `sessionId`: it has lost its state.

#### Scenario: Reloaded page
- **WHEN** two of five files were acknowledged and the peer returns with the same `deviceId` and another `sessionId`
- **THEN** the sender offers all five files

#### Scenario: Another device
- **WHEN** another device connects after the first peer declined a file
- **THEN** the sender offers that file to it

### Requirement: End of the first offers
On each new link, each side SHALL send `offersEnd {}` once, after the offers of the items it has when the link opens, also when it has none. A native client SHALL count the files of folders that were added before the link opened, and SHALL first finish the scan of these folders. It SHALL NOT wait for files that are still changing. Items offered later SHALL follow without another `offersEnd`.

#### Scenario: Nothing to offer
- **WHEN** a link opens and a side has no items
- **THEN** it sends `offersEnd` after the handshake

#### Scenario: Restarted sender with a folder
- **WHEN** a sender restarts, adds a folder of 10,000 files, and the link opens before the scan has ended
- **THEN** it sends `offersEnd` after the offers of these files

### Requirement: Available offers
An offer that was not pulled SHALL stay in the list of the receiver when its link ends. When a new link opens, the receiver SHALL remove these earlier offers from its list before it shows new ones.

#### Scenario: Withdrawn while offline
- **WHEN** a sender removes an item while there is no link, and the link returns
- **THEN** the receiver no longer shows that item

### Requirement: Pull without a link
While no link is open, a receiver SHALL accept a pull of an item that is available or failed, and SHALL report the item as pulled. When the same peer offers the item again on a later link, the receiver SHALL send the `pull` then, as for an interrupted item.

#### Scenario: Pulled while reconnecting
- **WHEN** a link is lost, the user pulls an offered file, and the same peer returns and offers it again
- **THEN** the receiver sends its `pull` without another user action

#### Scenario: Another peer
- **WHEN** a user pulls a file while no link is open, and another device connects
- **THEN** no `pull` for that file is sent to this device

### Requirement: Interrupted items
An item SHALL count as interrupted when it was pulled and not finished at the loss of a link or at the end of a session. When a peer with the same `deviceId` offers it again, a native receiver SHALL pull it without a user action and with the resume point as `offset`, also when automatic download is off. It SHALL recognize the item by its `id` when the peer returned, and by its content identity when the peer restarted.

#### Scenario: Download continues
- **WHEN** the link of a native receiver is lost after 300 MiB of a 1 GiB file and the same peer returns
- **THEN** the receiver pulls the file with the bytes held durably as `offset` and the file completes

#### Scenario: Sender restarted
- **WHEN** a download of a native receiver is interrupted, and the sender returns with another `sessionId` and offers the same content with a new `id`
- **THEN** the receiver pulls the new `id` with the bytes held durably as `offset`

#### Scenario: Stopped while offline
- **WHEN** the user stops an interrupted item while there is no link
- **THEN** the item is not pulled when the peer returns

#### Scenario: Joined again after the end
- **WHEN** a session of a native receiver ended during a download, both sides kept their state, and they connect again in a later session
- **THEN** the receiver pulls the file with the bytes held durably as `offset`

### Requirement: Interrupted items of a browser
A browser receiver SHALL NOT pull an interrupted item again by itself, because it holds none of its content. It SHALL recognize the item as a native receiver does and offer it to its user again. The pull of the user SHALL carry `offset` 0.

#### Scenario: Browser after a lost link
- **WHEN** the link of a browser is lost after 300 MiB of a 1 GiB file and the same peer returns
- **THEN** no `pull` is sent until the user asks for the file, and it then carries `offset` 0

### Requirement: Own items at the end of a session
When a link or a session ends for any reason, own items that were queued, being sent, or sent without an `ack` SHALL return to offered, or to delivered when this peer acknowledged them before. Delivered, declined and failed items SHALL keep their state. All of them SHALL stay in the list, and a later session SHALL offer them under the rules for a returned, restarted or new peer, unless the client cleared its state.

#### Scenario: Peer ends the session
- **WHEN** the peer sends `bye` while one own file is being sent, two are queued and one is delivered
- **THEN** the first three are shown as offered, the last one as delivered, and all four stay in the list

### Requirement: Received items at the end of a session
When a link is lost and the session goes on, received items that were pulled and not finished SHALL be shown as interrupted. When the session ends, by its own user, by `bye` or after reconnecting was given up, they SHALL be shown as failed with reason `sessionEnded`, before the end of the session is reported. This reason SHALL NOT be sent to a peer. The bytes held of these items SHALL stay as after any failure.

#### Scenario: Reconnecting given up
- **WHEN** a link is lost during a download and the session ends with outcome `lost`
- **THEN** the item is first interrupted and then failed with reason `sessionEnded`, and a native client keeps its partial file for 7 days

#### Scenario: Own end
- **WHEN** the user ends the session while one file is being received and two are pulled
- **THEN** all three are failed with reason `sessionEnded`, and offers that were not pulled stay available

### Requirement: Interrupted items that are gone
When `offersEnd` arrives, a receiver SHALL remove the items of this sender that are interrupted, failed or were pulled without a link and that were not offered on this link, and SHALL report them as no longer offered.

#### Scenario: Failed file that is gone
- **WHEN** a download fails, the link is lost, the sender removes the file, and the peer returns
- **THEN** the failed item leaves the receiver's list when `offersEnd` arrives

#### Scenario: File deleted while offline
- **WHEN** a download is interrupted, the sender removes the file while there is no link, and the peer returns
- **THEN** the item leaves the receiver's list when `offersEnd` arrives

### Requirement: Receiver without its earlier state
A receiver that lost its state SHALL treat every offer as new, except one it can tell from its storage to hold completely. It SHALL still use bytes it holds durably for the same content as `offset` when the item is pulled, by the user or by automatic download.

#### Scenario: Receiver restarted
- **WHEN** a receiver restarts during a download with automatic download off, and the sender offers the file again
- **THEN** the file is shown as an offer, and when the user pulls it, the pull carries the bytes held durably as `offset`

### Requirement: Items already stored
A receiver SHALL answer an offer with `ack {id}`, without a pull and without showing it again, when it has finished the item with this `id`, or when it finished the same content under another `sessionId` of the same `deviceId` and still holds it. The sender SHALL accept an `ack` for any item it offers.

#### Scenario: Lost acknowledgement
- **WHEN** the link is lost after the receiver stored a file and before the sender got the `ack`
- **THEN** after the reconnect the receiver answers the offer with `ack` and the file exists only once

#### Scenario: Sender restarted
- **WHEN** a sender returns with another `sessionId` and offers content that the receiver finished before and still has
- **THEN** the receiver replies `ack` and no data frame is sent

### Requirement: Item in the place of an earlier one
When an offer has the content identity of an item that the receiver lists under another `id`, and that item is interrupted, was pulled without a link, or is a finished file of a browser, the receiver SHALL report that the new item takes the place of the listed one, so that a list shows the content once. When the listed item is finished and still held, the new one SHALL be shown as finished at once.

#### Scenario: Interrupted item of a restarted sender
- **WHEN** a download is interrupted and the restarted sender offers the same content with a new `id`
- **THEN** the new item takes the place of the interrupted one, and the earlier one is not reported as removed

#### Scenario: Finished file in a browser
- **WHEN** a browser lists a file that it finished, and the restarted sender offers the same content with a new `id`
- **THEN** the new item takes its place, is shown as finished, and is answered with `ack`

### Requirement: Rejected names
A receiver SHALL treat `name` as untrusted. It SHALL reply `fail` with reason `name`, and not show the offer, when the received name is empty, longer than 1,024 bytes or not valid UTF-8, when a segment between `/` is empty, `.` or `..`, or when the whole first segment is one ASCII letter followed by `:`.

#### Scenario: Path traversal
- **WHEN** a peer offers `../../.bashrc`
- **THEN** the receiver replies `fail` with reason `name` and writes nothing

#### Scenario: Absolute paths
- **WHEN** a peer offers `/etc/passwd` or `C:/Windows/x.dll`
- **THEN** the receiver replies `fail` with reason `name` to both

#### Scenario: Colon that is no drive
- **WHEN** a peer offers `C:x.dll` or `a/C:/x`
- **THEN** they are accepted and shown as `C_x.dll` and `a/C_/x`

### Requirement: Cleaned names
For each segment of a name, the receiver SHALL in this order: remove control characters and the characters U+202A to U+202E and U+2066 to U+2069; replace each of `< > : " \ | ? *` with `_`; remove trailing dots and spaces (U+0020); in the first segment, replace one leading dot with `_`; use `_` when nothing is left; and prefix `_` when the segment is a Windows device name. The receiver SHALL use only the result for display and storage.

#### Scenario: Characters that are invalid on Windows
- **WHEN** a peer offers `notes/what?.txt`
- **THEN** the item is shown and stored as `notes/what_.txt`

#### Scenario: Terminal escape sequence
- **WHEN** a peer offers a name that contains the escape character
- **THEN** the shown and stored name does not contain it

#### Scenario: Leading dots
- **WHEN** a peer offers `.zshenv`, `.config/autostart/x` and `project/.gitignore`
- **THEN** they are stored as `_zshenv`, `_config/autostart/x` and `project/.gitignore`

### Requirement: Characters and device names
Control characters SHALL be U+0000 to U+001F and U+007F to U+009F. A segment SHALL be a Windows device name when the part before its first dot, without spaces at its end, is `CON`, `PRN`, `AUX`, `NUL`, `CONIN$`, `CONOUT$`, or `COM` or `LPT` followed by one of `0` to `9`, `¹`, `²` or `³`. ASCII letters SHALL be compared without regard to case. A cleaned name MAY be longer than 1,024 bytes.

#### Scenario: Device names
- **WHEN** a peer offers `nul.txt`, `con .txt`, `com¹.txt` and `x/aux/y`
- **THEN** they are stored as `_nul.txt`, `_con .txt`, `_com¹.txt` and `x/_aux/y`

#### Scenario: Names that only look like devices
- **WHEN** a peer offers `com10`, `console.log` and `file.nul`
- **THEN** they are stored unchanged

### Requirement: No overwriting
A receiver that stores files by name SHALL never replace an existing file. When the name is taken it SHALL use the first free name of the form `name (n).ext` with `n` from 1, in the same directory. The extension SHALL begin at the last dot of the last segment, unless that dot is its first character.

#### Scenario: Name taken
- **WHEN** `photo.jpg` and `photo (1).jpg` exist and a file named `photo.jpg` is received
- **THEN** it is stored as `photo (2).jpg` and the existing files are unchanged

### Requirement: Default download directory
When the user has neither configured nor given a download directory, a native client SHALL use the Downloads folder of the system, and SHALL NOT use the current directory: on Linux the XDG download directory, or `~/Downloads` when none is set, and on Windows the known folder Downloads. A directory that the user chose SHALL be used as it is.

#### Scenario: Started in the home directory
- **WHEN** a native client without a configured download directory is started in `/home/ana` and receives `photo.jpg`
- **THEN** the file is stored in the Downloads folder of the user and not in `/home/ana`

#### Scenario: Directory chosen by the user
- **WHEN** the user chose `/home/ana` as the download directory
- **THEN** received files are stored in `/home/ana`

### Requirement: Partial files of native clients
A native client SHALL store an unfinished item in the directory `.drop-partial` inside the download directory, as one data file and one metadata file, identified by the content identity of the item. An unfinished file SHALL NOT appear under its final name. A partial file from an earlier run of the client SHALL be used as a resume point.

#### Scenario: During a transfer
- **WHEN** a native client has received half of `photo.jpg`
- **THEN** the bytes are in `.drop-partial` and `photo.jpg` does not exist

#### Scenario: Client restarted
- **WHEN** a native client is closed during a download, started again, and the same device offers the same file
- **THEN** the pull of that file carries the stored bytes as `offset`

### Requirement: Same content twice
When a native client receives two items with the same content identity at the same time, each SHALL have a partial file of its own. An item SHALL NOT use a partial file that another open item uses. Among the others of this content it SHALL use one that holds bytes, if there is one.

#### Scenario: Both interrupted
- **WHEN** two items with the same content are received at the same time, both are interrupted, and both are pulled again
- **THEN** each pull carries the bytes held in its own partial file as `offset`

### Requirement: Durable bytes of native clients
A native client SHALL count as held durably only bytes that were flushed to disk. It SHALL flush and record that count at least every 64 MiB and when a transfer ends without completing.

#### Scenario: Power loss during a transfer
- **WHEN** the receiving computer loses power during a transfer and the same file is pulled later
- **THEN** the pull carries the last recorded count, and the finished file equals the source

### Requirement: Lock on partial files
A native client SHALL hold an exclusive lock on a partial file while it receives the item: from the pull when it already holds bytes of the item, otherwise from the first frame. The system SHALL release the lock when the process ends in any way. A native client SHALL NOT write to a partial file that another process has locked.

#### Scenario: Program killed
- **WHEN** the program that held the lock is killed
- **THEN** another program can pull the item with the recorded bytes as `offset`

### Requirement: Partial files in use
When an item is to be pulled, by the user or automatically, and another process has locked its partial file, a native client SHALL NOT pull it, SHALL send `fail` with reason `inUse`, and SHALL tell the user that another Drop program is receiving the item. It SHALL do the same, with the `stream`, when another process takes the lock between the pull and the first frame.

#### Scenario: Two programs with one download directory
- **WHEN** the command-line client is receiving a file and the desktop app, with the same download directory, is about to pull the same content
- **THEN** the desktop app sends `fail` with reason `inUse` instead of a `pull` and says that another Drop program is receiving it

#### Scenario: Pulled again later
- **WHEN** the other program has ended and the user pulls the item again
- **THEN** the item is pulled with the recorded bytes as `offset`

### Requirement: Removal of partial files
A native client SHALL delete the partial file of an item when the item is finished, withdrawn, dismissed by the user, or failed with reason `size`. When it starts, it SHALL delete partial files that were not written for 7 days. It SHALL never delete a partial file that another process has locked, or a file that Drop did not create.

#### Scenario: Old partial file
- **WHEN** a native client starts and a partial file was last written 8 days ago
- **THEN** its data file and metadata file are deleted

#### Scenario: Foreign files
- **WHEN** the download directory holds `backup.drop` and `.drop-partial` holds a file `notes.txt`
- **THEN** neither file is deleted

### Requirement: Final file of native clients
A native client SHALL move a finished item to its cleaned name inside the download directory, creating missing directories, before it sends `ack`. It SHALL NOT write outside the download directory, also when a directory on the way is a symbolic link. When the move fails it SHALL send `fail` with reason `write` and keep the partial file.

#### Scenario: Nested name
- **WHEN** an item named `photos/2026/a.jpg` is finished
- **THEN** it is stored at `photos/2026/a.jpg` inside the download directory

#### Scenario: Symbolic link to another place
- **WHEN** `photos` in the download directory is a symbolic link to a directory outside it and `photos/a.jpg` is finished
- **THEN** nothing is written outside the download directory and the item fails with reason `write`

### Requirement: Crash during the final step
Before a native client creates the final name of an item, it SHALL record durably that the final step is in progress, with this name. When a crash leaves an empty file under the name, the client SHALL remove it at its next start, or earlier when it uses the partial file again. It SHALL NOT remove a file there that Drop did not create.

#### Scenario: Crash before the move
- **WHEN** the client crashes after it created `photo.jpg` as an empty file and before it moved the content there, and is started again
- **THEN** the empty file is gone, and a pull of the item carries its full size as `offset`

#### Scenario: File of the user
- **WHEN** the client crashes at the same point before `photo.jpg` was created, and the user puts an own file there 1 minute later
- **THEN** the file of the user stays

### Requirement: Partial directory is no target
Before a native client creates a directory or a final name for an item, it SHALL check each existing directory on the path. When one of them is the directory `.drop-partial` under another spelling, such as the short name `DROP-P~1` on Windows, or through a symbolic link, the item SHALL fail with reason `write` and nothing SHALL be created.

#### Scenario: Short name on Windows
- **WHEN** an item named `DROP-P~1/x/a.json` is finished and `DROP-P~1` leads to `.drop-partial`
- **THEN** the item fails with reason `write`, and `.drop-partial` holds no new file or directory

### Requirement: Modification time of received files
A native client SHALL set the modification time of a finished file to the `mtime` of its offer before the file gets its final name. A file system that refuses the time SHALL NOT make the item fail.

#### Scenario: Old photo
- **WHEN** a file with an `mtime` in 2019 is received
- **THEN** the stored file has that modification time

### Requirement: Files already in the download directory
A native client SHALL treat an offer as held when the download directory has a file with the cleaned name, or with a name `name (n).ext` that storing the item would have to skip, whose size, modification time and first 65,536 bytes match `size`, `mtime` and `head`. It SHALL reply `ack {id}` without a pull and show the item as finished with the name of that file.

#### Scenario: Receiver restarted
- **WHEN** a native client with automatic download received `photo.jpg`, restarts, and the sender offers it again
- **THEN** the client replies `ack`, no data frame is sent, and no `photo (1).jpg` appears

#### Scenario: Received file deleted
- **WHEN** the user deleted the received file and the sender removes it and adds it again
- **THEN** the receiver shows it as a new offer

#### Scenario: Same size and time, other content
- **WHEN** a file with the same name, size and modification time exists and its first bytes differ
- **THEN** the item is offered to the user as any other

### Requirement: Removing own items
The user SHALL be able to remove an item, or a folder that was added, at any time. Removing a folder SHALL withdraw every item of it, and SHALL stop watching it. A single file that the user removed from an added folder SHALL NOT be offered again while the folder is watched, also when it changes.

#### Scenario: Folder removed
- **WHEN** the user removes the added folder `photos` and then creates `photos/c.jpg`
- **THEN** the offers of the folder were withdrawn and `photos/c.jpg` is not offered

#### Scenario: One file of a folder removed
- **WHEN** the user removes `photos/a.jpg` from the list and the file is edited later
- **THEN** it is not offered, and other files of the folder still are

### Requirement: Folders of native clients
A native client that sends a folder SHALL offer every file in it and in its subfolders, and SHALL then watch it for the rest of the session. Names SHALL begin with the name of the folder. The watching SHALL continue while there is no link, and changes made in that time SHALL be offered on the next link.

#### Scenario: Existing content
- **WHEN** a user sends the folder `/data/photos` that contains `a.jpg` and `trip/b.jpg`
- **THEN** the sender offers `photos/a.jpg` and `photos/trip/b.jpg`

#### Scenario: New subfolder
- **WHEN** a folder `new` with the file `c.jpg` is copied into the watched folder
- **THEN** the sender offers `photos/new/c.jpg`

### Requirement: Folder added twice
A native client SHALL NOT watch or offer a folder a second time while it is already added. It SHALL report the second attempt as a problem with reason `duplicate` and SHALL offer nothing for it. A folder inside an added folder is another folder and SHALL be accepted.

#### Scenario: Same folder again
- **WHEN** a user adds the folder `/data/photos` while it is already added
- **THEN** no file is offered a second time, and the client says that the folder is already added

### Requirement: Skipped folder entries
A native client SHALL skip entries of a folder whose name begins with a dot, with everything below them, and SHALL skip symbolic links and everything that is not a regular file or a directory. The folder chosen by the user SHALL be exempt from the dot rule and MAY be a symbolic link.

#### Scenario: Hidden entries and links
- **WHEN** a watched folder contains `.git/config`, a symbolic link `latest` and a named pipe
- **THEN** none of them is offered

### Requirement: Settled files
A native client SHALL offer a file of a watched folder only when its size and modification time have not changed for 1 second. There SHALL be no upper limit for this wait.

#### Scenario: Long copy
- **WHEN** a file is copied into a watched folder for 60 seconds
- **THEN** it is offered once, after the copy has finished, with its final size

### Requirement: Watching folders on Windows
On Windows a native client SHALL find changes by scanning a watched folder every 2 seconds, and SHALL keep no directory of it open between two scans. The rules for settled, changed and removed files SHALL be those of other systems. A file whose name changed only between upper and lower case SHALL count as removed and as a new file.

#### Scenario: Watched folder renamed
- **WHEN** the user renames a subfolder of a watched folder on Windows
- **THEN** the system allows it, and its files are withdrawn and offered under their new names

#### Scenario: Change of case
- **WHEN** the user renames `photo.JPG` to `photo.jpg` in a watched folder on Windows
- **THEN** the sender withdraws the first and offers the second

### Requirement: Files open for writing on Windows
Before a native client on Windows treats a file as settled, it SHALL open the file with a share mode that excludes writers. While this fails with a sharing violation, the file SHALL stay unsettled.

#### Scenario: Slow writer
- **WHEN** a program on Windows keeps a file open for writing and its size and modification time stay equal for 10 seconds
- **THEN** the file is offered only after the program has closed it

### Requirement: Changed and removed files in a folder
When a file of a watched folder changes after it was offered, a native client SHALL send `withdraw` for the old item and offer the file with a new `id` when it is settled. When the file is removed or renamed, it SHALL send `withdraw`. An item whose content was already sent completely SHALL NOT be withdrawn for these reasons.

#### Scenario: Edited after the offer
- **WHEN** an offered file is edited before the receiver pulls it
- **THEN** the receiver sees the old item disappear and a new item with the new size

#### Scenario: Edited after it was sent
- **WHEN** a file that was sent completely is edited
- **THEN** the sender offers it as a new item and does not send `withdraw` for the old one

#### Scenario: Removed file
- **WHEN** an offered file is deleted from the watched folder
- **THEN** the sender sends `withdraw`

### Requirement: Received files in a watched folder
A native client SHALL NOT offer a file that it received in the same session and stored inside a watched folder, unless the file changes afterwards.

#### Scenario: Download directory is watched
- **WHEN** a client watches its download directory and receives a file
- **THEN** it does not offer the received file back to the peer
