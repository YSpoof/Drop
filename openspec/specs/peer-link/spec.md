# peer-link Specification

## Purpose

Connects two paired devices directly over WebRTC and keeps them connected. Defines the negotiation messages, the two data channels, the peer handshake, and what both sides do when the link or the signaling connection drops.

## Requirements

### Requirement: Link channels
The guest (role `guest` in `paired`) SHALL create the WebRTC connection offer and two data channels, both ordered and reliable: `ctrl` for text messages and `data` for binary messages. The host SHALL answer and SHALL NOT create channels.

#### Scenario: Channels created by the guest
- **WHEN** two devices receive `paired`
- **THEN** the guest sends the offer, the host answers, and both sides end up with one `ctrl` and one `data` channel

### Requirement: Refused channels
A peer SHALL close every channel that the other side opens and that is not one of the two: a channel opened by the host, one with another label, a second one with the same label, or one that is unordered or has a limit for its retransmits or its lifetime. When more than 8 such channels were opened on a link, the peer SHALL end it as lost.

#### Scenario: Unknown channel
- **WHEN** a guest opens a third channel named `extra`
- **THEN** the host closes it and the `ctrl` and `data` channels keep working

#### Scenario: Unordered channel
- **WHEN** a guest opens an unordered channel `ctrl` and then an ordered and reliable one
- **THEN** the host closes the first and uses the second

#### Scenario: Too many channels
- **WHEN** a guest opens 9 channels named `extra`
- **THEN** the host ends the link as lost

### Requirement: Negotiation messages
Peers SHALL negotiate through the signaling message `signal {data}`, where `data` is `{type: "description", link, description: {type, sdp}}` or `{type: "candidate", link, candidate}`. `candidate` SHALL have the fields of `RTCIceCandidateInit`. Each ICE candidate SHALL be sent as soon as it is found. The end of candidates SHALL NOT be signaled. `data` with another `type` SHALL be ignored.

#### Scenario: Offer and answer
- **WHEN** the guest sends `data` of type `description` with an SDP of type `offer`
- **THEN** the host replies with `data` of type `description`, the same `link`, and an SDP of type `answer`

#### Scenario: Unknown negotiation message
- **WHEN** a peer receives `data` of type `somethingNew`
- **THEN** it ignores the message and the negotiation continues

### Requirement: Negotiation order
A peer SHALL send its description before any candidate of the same `link`. A candidate that it finds earlier SHALL wait until the description was sent.

#### Scenario: Candidate found at once
- **WHEN** the guest finds its first candidate before its offer was sent
- **THEN** the host receives the offer first and the candidate after it

### Requirement: Early candidates
A peer SHALL apply candidates only after the remote description of the same `link` is set. It SHALL keep candidates that arrive while the description is being applied, and SHALL then apply them in the order received.

#### Scenario: Candidate right after the answer
- **WHEN** a candidate of the current link arrives while the guest is still applying the answer
- **THEN** the candidate is applied after the answer and the link opens

### Requirement: Limit of candidates
A peer SHALL use at most the first 100 candidate messages that it receives for a link, including those that wait for the remote description. It SHALL ignore the others.

#### Scenario: Flood of candidates
- **WHEN** a peer receives 90 candidates before the remote description and 100 after it
- **THEN** it uses 100 of them and the link is not affected by the others

### Requirement: Loopback addresses of a native client
A native client SHALL use addresses of the loopback interface for a link only when no other connected interface has an address besides IPv6 link-local ones, because a browser can refuse to check a loopback address of its peer.

#### Scenario: Guest on the computer of a Firefox host
- **WHEN** a native client joins a session that Firefox hosts on the same computer, and the computer has a network
- **THEN** the native client offers no loopback candidate, and the link opens through an address of the network

#### Scenario: Computer without a network
- **WHEN** two native clients of one computer pair and no interface besides loopback has an address
- **THEN** both offer their loopback addresses and the link opens

### Requirement: Link identifier
`link` SHALL be a random string of 16 lowercase hexadecimal characters that the guest chooses for each new WebRTC connection. An offer with a `link` that is not current SHALL make the host close its current connection, if it has one, and answer with a new one. A peer SHALL ignore an answer or candidate whose `link` is not current, and a second offer with the current `link`.

#### Scenario: New connection from the guest
- **WHEN** the host has a connection with `link` `00000000000000aa` and receives an offer with `link` `00000000000000bb`
- **THEN** the host closes the first connection and answers with `link` `00000000000000bb`

#### Scenario: Late candidate
- **WHEN** a peer receives a candidate whose `link` belongs to a connection it already closed
- **THEN** it ignores the candidate

### Requirement: ICE servers
Both peers SHALL use the ICE servers of the last `welcome` message they received, and no other.

#### Scenario: Configured server
- **WHEN** `welcome.iceServers` holds one STUN server
- **THEN** the connection is created with exactly that server

### Requirement: Control message format
Each message on `ctrl` SHALL be one text message that holds one JSON object with a string field `type`. Type values and field names SHALL be camelCase. A receiver SHALL ignore unknown fields, and SHALL ignore a message that is not valid JSON, has an unknown `type`, or has a missing or invalid field.

#### Scenario: Unknown type
- **WHEN** a peer receives `{"type":"somethingNew"}` after the handshake
- **THEN** it ignores the message and the link stays open

#### Scenario: Invalid field
- **WHEN** a peer receives a `credit` whose `bytes` is a string
- **THEN** it ignores the message

### Requirement: Control message size
A message on `ctrl` SHALL be at most 65,536 bytes of UTF-8. A sender with a longer list of items to pull SHALL split it into several `pull` messages. A receiver SHALL ignore a longer message.

#### Scenario: Pulling many items
- **WHEN** a receiver pulls 5,000 items at once
- **THEN** it sends several `pull` messages, each at most 65,536 bytes, and all 5,000 items are pulled in order

### Requirement: Peer handshake
When `ctrl` opens, each peer SHALL send `hello {v, deviceId, sessionId}` as its first message, with `v` equal to 2 and `deviceId` equal to the one it sent to the signaling server. A peer SHALL send nothing else until it has received the other peer's `hello`. The link SHALL count as open when both channels are open and both `hello` messages have arrived.

#### Scenario: Link opens
- **WHEN** both channels are open and both peers sent `hello` with `v` 2
- **THEN** both sides report the link as open and may send offers

#### Scenario: No message before the handshake
- **WHEN** a peer has items to offer and has not received the other peer's `hello`
- **THEN** it sends no `offer`

### Requirement: Session identifier
`sessionId` SHALL be 32 lowercase hexadecimal characters that identify the transfer state of a client: its items and what it knows about received items. A client SHALL draw it at random when it starts with an empty state, SHALL keep it for as long as it keeps that state, also on new links and after a new join, and SHALL draw a new one when the state is lost or cleared.

#### Scenario: New link
- **WHEN** a link is lost and a new one opens without a restart of the client
- **THEN** `hello` carries the same `sessionId`

#### Scenario: Reloaded page
- **WHEN** a browser client is reloaded and connects again
- **THEN** `hello` carries the same `deviceId` and another `sessionId`

### Requirement: Peer version mismatch
When the first message on `ctrl` is not a valid `hello` with `v` equal to 2, the peer SHALL report that an update is needed, with the version of the other peer when it is known, and SHALL close the link after its own `hello` was sent or after 2 seconds. A guest SHALL end its session with outcome `updateNeeded`. A host SHALL keep its code and wait.

#### Scenario: Newer host
- **WHEN** a guest receives `hello` with `v` 3
- **THEN** its session ends with `updateNeeded` and version 3, and the host has received `hello` with `v` 2

#### Scenario: Newer guest
- **WHEN** a host receives `hello` with `v` 3
- **THEN** it reports that an update is needed and another guest can join its code

#### Scenario: First message is not a hello
- **WHEN** the first message on `ctrl` is an `offer`
- **THEN** the link is closed as for another version and no offer is reported to the user

### Requirement: Time limit to open a link
A guest SHALL give up a link that is not open 30 seconds after its offer. A guest session that never had an open link SHALL end with outcome `unreachable` when none opened within 30 seconds after its first `paired`.

#### Scenario: No direct path
- **WHEN** a guest pairs and no direct network path to the host exists
- **THEN** its session ends after 30 seconds with outcome `unreachable`

### Requirement: Host after a failed link
A host SHALL NOT end its session because a link did not open or its handshake failed. It SHALL report the failure and wait. The time limit of the host SHALL be 35 seconds, after which it closes the connection. For the peer of its last open link it SHALL count from the latest offer. For any other device it SHALL count from `paired`, and the host SHALL then also send `leave`, so that its code accepts the next join.

#### Scenario: Guest with a blocked network
- **WHEN** a guest pairs with a waiting host and the direct connection cannot be established
- **THEN** the host reports the failure, keeps its code, and another guest can join it

#### Scenario: Several attempts after a loss
- **WHEN** the guest of a lost link stays paired and its second offer arrives 32 seconds after `paired`
- **THEN** the host gives this attempt 35 seconds and does not send `leave`

### Requirement: Lost link
A link SHALL count as lost when the connection state becomes `failed`, when it stays `disconnected` for more than 5 seconds, or when a channel closes without a `bye`. A peer whose link was open and is lost SHALL close the connection and report that it is reconnecting. There SHALL be no ICE restart.

#### Scenario: Short interruption
- **WHEN** the connection is `disconnected` for 3 seconds and then returns to `connected`
- **THEN** the link is kept and running transfers continue

#### Scenario: Long interruption
- **WHEN** the connection stays `disconnected` for more than 5 seconds
- **THEN** the peer closes it and reports that it is reconnecting

#### Scenario: Channel closed
- **WHEN** the `data` channel closes and no `bye` was received
- **THEN** the link counts as lost at once

### Requirement: Link after a suspension
A native client that did not run for more than 12 seconds, as after a suspended computer or a stopped process, SHALL count its open link as lost at once when it runs again, without waiting for the connection state: its peer gave the link up after at most 10 seconds without packets. It SHALL notice this from the wall clock, with the timer of "Counting the reconnect time".

#### Scenario: Laptop wakes up
- **WHEN** a receiving computer is suspended for 20 seconds during a transfer and wakes up
- **THEN** it reports that it is reconnecting within 6 seconds and the file continues on a new link

### Requirement: Messages before the end of a link
When the other side closes the link, a peer SHALL first handle the `ctrl` messages that arrived before, in their order, and only then treat the link as ended. A link on which a `bye` arrived SHALL NOT count as lost.

#### Scenario: Goodbye behind many offers
- **WHEN** a peer sends 1,000 offers and `bye` and closes the link, and the other side has handled only 10 of the offers by then
- **THEN** the other side handles the rest, and its session ends with outcome `ended`

### Requirement: New link after a loss
A guest without a working link SHALL open a new link, with a new `link` identifier, whenever it is paired with its host in signaling: at once after a loss when the pairing still exists, after each `paired`, and 1 second after a link that did not open. It SHALL NOT send `leave` or `join` to do so while this pairing exists.

#### Scenario: Signaling still paired
- **WHEN** a link is lost and neither device lost its signaling connection
- **THEN** the guest sends an offer with a new `link` and no `join`

### Requirement: Joining again
When the pairing ended and the session goes on, the guest SHALL send `join {code, token}`, with the `token` of its last `paired`, at once, again 5 seconds later, and then every 15 seconds while the answer is `joinFailed` with reason `away` or `busy`. After `rateLimited` it SHALL wait `retryAfter` seconds. After `invalid` it SHALL stop, and SHALL end the session with outcome `lost` when it has no working link.

#### Scenario: Host returns
- **WHEN** the host lost its signaling connection, the guest gets `away`, and the host is back within 1 minute
- **THEN** a later `join` of the guest succeeds and a new link opens

#### Scenario: Host page reloaded
- **WHEN** a host reloads its page, the guest's first `join` gets `away`, and the host is back 2 seconds later
- **THEN** the guest's second `join`, 5 seconds after the first, succeeds

#### Scenario: Guest changes its network
- **WHEN** the guest reconnects to the signaling server while the server still holds its old connection
- **THEN** its `join` with the token succeeds at once

#### Scenario: Code no longer exists
- **WHEN** the guest gets `joinFailed` with reason `invalid` while it has no link
- **THEN** it stops joining and the session ends with outcome `lost`

### Requirement: Attempt given up by the host
A guest that had an open link and has none now SHALL NOT end its session when it receives `peerLeft` with reason `left`. It SHALL send `join` 15 seconds later and go on as in "Joining again". When this `join` is answered with `invalid`, the host has given up its code, and the session SHALL end with outcome `ended`.

#### Scenario: Restarted host
- **WHEN** a host program was restarted and took its code back, the guest of its earlier link joins again, and no link opens for 35 seconds
- **THEN** the host sends `leave`, and the guest joins again 15 seconds later under the same reconnect time limit

#### Scenario: Host ends the session while reconnecting
- **WHEN** a link is lost, both devices are still paired, and the user of the host ends the session
- **THEN** the `join` of the guest 15 seconds later is answered with `invalid`, and its session ends with outcome `ended`

### Requirement: Join after a refused code
A guest that stopped joining after `invalid` while its link worked SHALL send one more `join` when that link is lost.

#### Scenario: Code is still gone
- **WHEN** the link is lost and the additional `join` is answered with `invalid`
- **THEN** the session ends with outcome `lost`

### Requirement: Host replaced by a stranger
From its first `paired` on, a guest that receives `paired` with a `peer.deviceId` other than that of the first `paired` of its session, or than the kept one in a session restored with a peer, SHALL send `leave`, SHALL open no link, and SHALL go on as after `joinFailed` with reason `invalid`. After an open link this is the device of that link. A session that ends as `lost` because its code is gone SHALL carry the reason `invalid`.

#### Scenario: Code given to another host
- **WHEN** the server restarted, another host got the same code, and a guest without a link joins again
- **THEN** the guest sends `leave`, offers nothing to that host, and its session ends with outcome `lost`

#### Scenario: Code given to another host before the first link
- **WHEN** a guest is paired and no link has opened, the server restarts, another host gets the same code, and the guest joins again
- **THEN** the guest sends `leave`, offers nothing to that host, and its session ends with outcome `lost`

### Requirement: Host of a guest across a restart
A guest that keeps a session SHALL also keep the `deviceId` of its host from the first `paired` on. A session restored with it and without a peer SHALL take it as that of the first `paired` of its session, and SHALL still count as one that never had an open link.

#### Scenario: Guest reloaded before its first link, code given to another host
- **WHEN** such a guest is restored and `paired` names another `deviceId`
- **THEN** it sends `leave`, opens no link, and its session ends with outcome `lost` and reason `invalid`

### Requirement: Reconnect time limit
The guest SHALL stop reconnecting and end the session with outcome `lost` when no new link opened within 10 minutes after the link was lost. Only time in which the client could run SHALL count. A client that was suspended SHALL go on with the count it had before. A host SHALL have no such limit.

#### Scenario: Host never returns
- **WHEN** a link is lost and the host does not return for 10 minutes
- **THEN** the guest ends the session with outcome `lost`

#### Scenario: Phone locked
- **WHEN** a guest loses its link, is suspended 1 minute later, and runs again after 30 minutes
- **THEN** it goes on reconnecting for at least 8 minutes before it gives up

### Requirement: Counting the reconnect time
A native client SHALL count the reconnect time with a timer that runs every 5 seconds. Each run SHALL add the time that passed on the wall clock since the run before, at least 0 and at most 60 seconds.

#### Scenario: Laptop that slept
- **WHEN** a laptop sleeps for 2 hours while its guest session is reconnecting
- **THEN** these 2 hours count as at most 60 seconds, and the guest tries to join again

#### Scenario: Clock set back
- **WHEN** the clock of the computer is set back by 1 hour while a guest is reconnecting
- **THEN** this run adds 0 seconds and the next ones count as before

### Requirement: Restored session
A client MAY start a session with a role, code, token and peer `deviceId` that it kept from an earlier run. This session SHALL count as one whose link with this peer was lost when it started. It SHALL report that it is reconnecting, and every rule for a session with a lost link SHALL apply from its first message, also the reconnect time limit. Without a kept peer `deviceId` the session SHALL count as one that never had an open link.

#### Scenario: Host away
- **WHEN** a guest starts a restored session and its first `join` is answered with `away`, `busy` or `rateLimited`
- **THEN** the session goes on, and the guest joins again as in "Joining again"

#### Scenario: Code of a stranger
- **WHEN** a guest starts a restored session and `paired` names another `deviceId` than the kept one
- **THEN** the guest sends `leave`, offers nothing, and the session ends with outcome `lost`

#### Scenario: No free code
- **WHEN** a host starts a restored session and gets `hostFailed`
- **THEN** the session goes on and the host sends `host` again after 15 seconds

#### Scenario: Slow link of a restored host
- **WHEN** the kept peer joins a restored host and the first link does not open within 35 seconds
- **THEN** the host closes the connection and sends no `leave`

### Requirement: Signaling loss during a working link
A peer SHALL keep a working link and its transfers when its own signaling connection drops or when it receives `peerLeft` with reason `disconnected`.

#### Scenario: Server restart during a transfer
- **WHEN** the signaling server restarts while a file is being sent
- **THEN** the transfer completes without interruption

### Requirement: Restoring signaling
A client that loses its signaling connection during a session SHALL connect again at once, and 5 seconds after each failed attempt. The host SHALL then send `host` with its code and token, and the guest SHALL join again. When `paired` for the same device arrives while the link works, both sides SHALL keep the link and the guest SHALL NOT send an offer.

#### Scenario: Guest restores the pairing
- **WHEN** the guest loses and restores its signaling connection while the link works
- **THEN** both sides receive `paired` and the link stays open

#### Scenario: Host changes its network
- **WHEN** the host reconnects to the signaling server while the server still holds its old connection
- **THEN** it gets its code back and the guest can join it

#### Scenario: Host gets another code
- **WHEN** the host sends `host` with its code and token and receives a different code
- **THEN** it reports the new code and keeps a working link

### Requirement: Signaling connection that ends early
A signaling connection that ended less than 5 seconds after its attempt began SHALL count as a failed attempt, also when the server had answered on it. A connection that ended after a failed liveness check SHALL NOT count as one.

#### Scenario: Server that drops each connection
- **WHEN** the server accepts each connection, answers `host` with `code`, and closes the connection at once
- **THEN** the host connects again every 5 seconds, not without a pause

### Requirement: No free code after a reconnect
A host that had a code and gets `hostFailed` SHALL keep its session and send `host` again every 15 seconds.

#### Scenario: Code becomes free
- **WHEN** a host reconnects, gets `hostFailed`, and a code is free 20 seconds later
- **THEN** the host gets a code within 30 seconds after the first request

### Requirement: Dead signaling connection
During a session a client SHALL send `ping` every 15 seconds, and SHALL check the connection at once when a link is lost, with `ping` or a WebSocket ping frame. When nothing arrives from the server within 5 seconds after a `ping` or this check, the client SHALL treat the signaling connection as lost. An attempt to connect to the server SHALL fail after 10 seconds.

#### Scenario: Network change
- **WHEN** a device moves to another network and its link and its signaling connection both stop working without being closed
- **THEN** it begins to connect to the signaling server again at most 5 seconds after the link was lost

#### Scenario: Server that does not answer
- **WHEN** a client connects to an address that never answers
- **THEN** the attempt fails after 10 seconds

### Requirement: Values of each signaling connection
A client SHALL determine the values of its signaling `hello` anew for each attempt to connect to the server, because the device name and the network can change in between. A changed device name SHALL be sent with the next signaling connection. It SHALL NOT make the client connect again, and a running pairing SHALL keep the earlier name.

#### Scenario: Name changed during a session
- **WHEN** a user changes the device name while a link works, and the signaling connection is lost and restored later
- **THEN** the first `hello` after the change carries the new name, and nothing is sent to the peer or the server before that

### Requirement: Public address of a native client
Before each attempt to connect, the program that starts the session, command-line client or desktop app, SHALL ask `https://api.ipify.org` for its public IPv4 address and pass it on as `publicIpv4`. It SHALL wait at most 3 seconds, which do not count in the time limit of the attempt. Without an answer the field SHALL be absent. The address SHALL be sent to no one but the signaling server. The engine and the session SHALL NOT make this request themselves.

#### Scenario: New network
- **WHEN** a device moves to another network and connects to the signaling server again
- **THEN** its `hello` carries the public address of the new network

#### Scenario: Service silent
- **WHEN** the service does not answer
- **THEN** the client connects after 3 seconds and its `hello` has no `publicIpv4`

### Requirement: Other devices during a working link
A host that receives `paired` for a device with another `deviceId` while its link works SHALL send `leave` and keep the link. A host without a working link SHALL open a link with it.

#### Scenario: Another guest during a session
- **WHEN** the guest's signaling connection is down, the link works, and another device joins the host's code
- **THEN** the host sends `leave` and the transfer with the first guest continues

#### Scenario: Another guest while reconnecting
- **WHEN** the link is lost and another device joins the host's code
- **THEN** the host opens a link with that device and reports it as a new peer

### Requirement: Recognizing a peer
On each new link a client SHALL compare `hello` with that of its earlier links. A peer with the same `deviceId` and `sessionId` SHALL count as returned, one with the same `deviceId` and another `sessionId` as restarted, which means that it lost its state, and any other as new. The same rules SHALL apply to a link that opens after the guest gave up reconnecting and its user joined the code again.

#### Scenario: Returned peer
- **WHEN** a new link opens and `hello` carries the same `deviceId` and `sessionId` as before
- **THEN** the client reports the peer as returned

#### Scenario: Reloaded page
- **WHEN** a new link opens and `hello` carries the same `deviceId` and another `sessionId`
- **THEN** the client reports the peer as restarted

#### Scenario: Join after giving up
- **WHEN** a guest gave up after 10 minutes, kept its state, and its user joins the same code later
- **THEN** the host reports it as returned and interrupted transfers continue

### Requirement: Intended end of a session
When its user ends a session, a client SHALL send `bye {}` on an open link, close the link after `bye` was sent or after 2 seconds, and send `leave` when it is paired. A peer that receives `bye` SHALL close the link, end the session with outcome `ended`, and SHALL NOT reconnect.

#### Scenario: User ends the session
- **WHEN** a user ends the session on one device
- **THEN** the other device reports `ended` and sends no `join`

### Requirement: End of a guest without its user
A guest whose session ends without its user asking for it SHALL close its signaling connection without `leave`. The host then receives `peerLeft` with reason `disconnected`, keeps its session, and its code accepts the next join.

#### Scenario: First link not possible
- **WHEN** a guest pairs with a waiting host and its session ends with outcome `unreachable`
- **THEN** the guest sends no `leave`, and the host receives `peerLeft` with reason `disconnected` and keeps its code

#### Scenario: Given up after a reload
- **WHEN** the page of a guest is reloaded and continues its session, and no link opens before the reconnect time limit
- **THEN** its session ends with outcome `lost`, the guest sends no `leave`, the host's session goes on, and its code accepts the next join

### Requirement: Peer left the pairing
A guest that receives `peerLeft` with reason `left` SHALL end the session with outcome `ended` while a link is open and `unreachable` before its first open link. Without a link after that, "Attempt given up by the host" SHALL apply. A host SHALL end its session with outcome `ended` only when the device that left is the peer of its last open link. Otherwise the host SHALL report it and keep waiting on its code. `peerLeft` with reason `disconnected` SHALL NOT end a session.

#### Scenario: Peer leaves while reconnecting
- **WHEN** a link was open and is lost, and the user of the guest ends the session
- **THEN** the host receives `peerLeft` with reason `left` and its session ends with outcome `ended`

#### Scenario: Guest cancels before the link opens
- **WHEN** a guest pairs with a waiting host and its user leaves before the link opens
- **THEN** the host reports it and keeps waiting with its code

#### Scenario: Host gives up the first link
- **WHEN** a guest receives `peerLeft` with reason `left` before its first link opened
- **THEN** its session ends with outcome `unreachable`

### Requirement: Giving up a code
Whenever the session of a host ends, except with outcome `replaced`, the host SHALL send `unhost` before it closes the signaling connection. When it is paired it SHALL send `leave` first, because the server ignores `unhost` during a pairing.

#### Scenario: Host ends the session
- **WHEN** the user of a paired host ends the session
- **THEN** the host sends `leave` and then `unhost`, and a later join with its code fails with reason `invalid`

### Requirement: Replaced client
A client that receives `replaced` on its current signaling connection SHALL close its link without `bye`, end the session with outcome `replaced`, and SHALL NOT connect or join again by itself. It SHALL ignore `replaced` on a connection that it has already given up for a newer one.

#### Scenario: Duplicated browser tab
- **WHEN** a second copy of a guest joins with the same token
- **THEN** the first copy ends its session with outcome `replaced`, and the host continues with the second copy

#### Scenario: Own reconnect
- **WHEN** a client changed its network, returned on a new signaling connection, and the old connection receives `replaced`
- **THEN** the session goes on

### Requirement: Failed start of a session
A session that is not restored with a peer SHALL end when its first contact fails: with outcome `serverUnreachable` when the signaling server cannot be reached, `noCode` when a host without a code gets `hostFailed`, and `joinFailed` with the reason and `retryAfter` when the first `join` of a guest fails with another reason than `away`.

#### Scenario: Wrong code
- **WHEN** a guest joins a code that no host holds
- **THEN** its session ends with outcome `joinFailed` and reason `invalid`

#### Scenario: Server lost later
- **WHEN** the signaling server goes away while a host waits for a guest
- **THEN** the session goes on and the host keeps trying to connect

### Requirement: Host away at the first join
When the first `join` of a guest is answered with `away`, the session SHALL NOT end. The guest SHALL report that the host is away for a moment and SHALL repeat `join` every 5 seconds. Any other answer SHALL count as the answer to a first `join`. After 10 minutes, counted like the reconnect time, the session SHALL end with outcome `joinFailed` and reason `away`.

#### Scenario: Host returns
- **WHEN** a guest joins a code whose host lost its connection, and the host is back 1 minute later
- **THEN** a `join` of the guest succeeds within 5 seconds after that, without an action of its user

#### Scenario: Host does not return
- **WHEN** a guest waits for a host that is away, and the server releases the code
- **THEN** the next `join` is answered with `invalid`, and the session ends with outcome `joinFailed` and reason `invalid`

#### Scenario: Another guest was faster
- **WHEN** a guest waits for a host that is away, and the next answer is `busy`
- **THEN** the session ends with outcome `joinFailed` and reason `busy`

### Requirement: Unsupported by the server
A client that receives `unsupported` SHALL NOT contact the signaling server again. Without a working link its session SHALL end at once with outcome `serverUnsupported`. With a working link the session SHALL go on and end with this outcome when the link is lost.

#### Scenario: Server updated during a transfer
- **WHEN** the server restarts with another protocol version while a file is being sent, and answers `unsupported` to the reconnecting client
- **THEN** the transfer completes, and the session ends when the link is lost
