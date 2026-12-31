# session-feed Specification

## Purpose

Connects a Drop engine with its user interface. Defines the events the interface receives and the commands it sends as JSON objects, so that one interface works on the browser engine and, over a WebSocket, on the native engine.

## Requirements

### Requirement: Messages of the feed
Each event and each command SHALL be one JSON object with a string field `type`. Type values, field names and string values that name a state or a reason SHALL be camelCase. A field without a value SHALL be absent. Both sides SHALL ignore unknown fields, and the interface SHALL ignore events with an unknown `type`. Sizes and byte counts SHALL be whole numbers of at most 53 bits.

#### Scenario: Same message on every transport
- **WHEN** an event is turned into JSON text and parsed again
- **THEN** the result equals the event

#### Scenario: Unknown event
- **WHEN** the interface receives `{"type":"somethingNew"}`
- **THEN** it ignores the event and later events are shown

### Requirement: Order of events
Events SHALL reach the interface one at a time and in the order in which the engine produced them. A command that the interface sends while it handles an event SHALL take effect after that event has reached every listener.

#### Scenario: Command inside an event
- **WHEN** the interface sends `pull` while it handles `offerReceived`
- **THEN** the `receivedState` caused by the pull arrives after `offerReceived` on every listener

### Requirement: State on attaching
When an interface attaches, the feed SHALL send `reset {}`, then the events that rebuild the current state, then `resetEnd {}`, and then new events. The rebuilding events SHALL be the last `settings`, the events of "Repeated session events", and for each item in the lists, in list order, its first event followed by its last state and, as "Progress on attaching" states, its progress. Past `joinFailed`, `addedProblem`, `commandFailed` and `transfersEnded` events SHALL NOT be repeated.

#### Scenario: Interface attaches during a transfer
- **WHEN** the interface attaches while one file is being received and two are finished
- **THEN** between `reset` and `resetEnd` it receives `offerReceived` and the last `receivedState` of all three files, and the last `progress` of the running one

#### Scenario: Empty engine
- **WHEN** the interface attaches before any session
- **THEN** it receives `reset`, `settings` and `resetEnd`, and no session event

#### Scenario: Removed item
- **WHEN** an item was removed before the interface attaches
- **THEN** no event mentions it

### Requirement: Progress on attaching
The state on attaching SHALL hold the last `progress` of an item only while its state is `sending`, `sent`, `pulled`, `receiving` or `interrupted`. In every other state the interface SHALL show the item without progress, so that an own file that waits again does not show the bytes of an earlier attempt.

#### Scenario: Failed download
- **WHEN** a download fails after 400 of 1,000 bytes and an interface attaches
- **THEN** it receives the offer and its state `failed` without a `progress`

### Requirement: Repeated session events
On attaching, the feed SHALL repeat the last `sessionStarted` and, of the events after it, the last `server`, `code`, `linkState` and `sessionEnded`. Events of an earlier session SHALL NOT be repeated. `clear` SHALL make the feed forget all session events, so none is repeated until the next session starts.

#### Scenario: Second session
- **WHEN** a session as host with code `4821` ended, a session as guest runs, and the interface attaches
- **THEN** it receives `sessionStarted` with role `guest`, and neither `code` nor `sessionEnded` of the first session

#### Scenario: After an ended session
- **WHEN** a session ended with outcome `lost` and the interface attaches
- **THEN** it receives its `sessionStarted` and, after the other session events, its `sessionEnded`

#### Scenario: Attached again after clearing
- **WHEN** a session ended with outcome `lost`, the interface sent `clear`, and an interface attaches later
- **THEN** it receives neither `sessionStarted` nor `sessionEnded`

### Requirement: Link since the last clearing
The repeated `sessionStarted` SHALL carry `linked: true` when a link was open since the last `clear`, in this session or an earlier one, or when the session has reported `reconnecting`, so that an interface that attaches later knows that the lists may hold another device's items.

#### Scenario: Attached while reconnecting
- **WHEN** an interface attaches to a session whose link was open and is now being opened again
- **THEN** the repeated `sessionStarted` carries `linked` true, although the repeated `linkState` is `connecting` or `reconnecting`

### Requirement: Events of own items
The feed SHALL report own items with `ownItem {id, addedId, kind, name, size, text}`, `ownState {id, addedId, state, reason}` and `ownItemRemoved {id, addedId}`. `kind` SHALL be `file`, with `name` and `size`, or `text`, with `text`. `addedId` SHALL be equal for all items of one added file, folder or text. `state` SHALL be `offered`, `queued`, `sending`, `sent`, `delivered`, `declined` or `failed`, and `reason` SHALL be present only with `failed`.

#### Scenario: Folder of two files
- **WHEN** a user adds the folder `photos` with two files
- **THEN** the feed sends two `ownItem` events with different `id` and the same `addedId`

#### Scenario: File delivered
- **WHEN** the peer acknowledges a file
- **THEN** the feed sends `ownState` with `state` `delivered`

### Requirement: Events of received items
The feed SHALL report received items with `offerReceived {id, kind, name, size, held, text, replaces}`, `receivedState {id, state, reason, savedAs, again}` and `offerRemoved {id}`. `name` SHALL be the cleaned name. `held` SHALL be the bytes already stored, always 0 in a browser. `replaces` SHALL be the `id` of the listed item whose place the new item takes, as `file-transfer` states. `state` SHALL be `available`, `pulled`, `receiving`, `interrupted`, `done`, `failed` or `dismissed`.

#### Scenario: Offer with stored bytes
- **WHEN** a peer offers a file of which a native engine stored 300 MiB
- **THEN** `offerReceived` carries `held` 314572800

#### Scenario: Interrupted item offered again by a restarted peer
- **WHEN** a download was interrupted and the restarted peer offers the same content with a new `id`
- **THEN** `offerReceived` carries the new `id` and the earlier one in `replaces`, and no `offerRemoved` is sent for the earlier one

#### Scenario: Text arrives
- **WHEN** the peer sends a text
- **THEN** the feed sends `offerReceived` with `kind` `text` and the text, and as the next event `receivedState` with `state` `done`

### Requirement: Interrupted downloads in a browser
The browser engine SHALL NOT send the state `interrupted`, because its downloads do not continue. It SHALL report a download that ended early with `available`, or with `done` when an earlier download of the file was whole, and with a `reason`: `refused` when the browser did not begin the download, and `interrupted` in every other case.

#### Scenario: Link lost during a download
- **WHEN** the link is lost while the browser engine receives a file
- **THEN** the feed sends `receivedState` with `state` `available` and `reason` `interrupted`

#### Scenario: Pulled again
- **WHEN** the interface sends `pull` for this file on the next link
- **THEN** the feed sends `receivedState` with `state` `pulled` and no `reason`

### Requirement: Life of the reason of a download
The reason SHALL stay with the file until its next `receivedState` with another `state`. A repeat that only changes `again`, or the same state of a file offered again, SHALL carry it too. A first download that the user stopped SHALL have no reason. A stopped second download of a finished file SHALL be `done` with the reason `interrupted`, so that an interface can tell it from a complete one.

#### Scenario: Link lost after a cut second download
- **WHEN** a second download of a finished file was cancelled in the browser and the link is lost later
- **THEN** the feed sends `receivedState` with `done` and `reason` `interrupted` and without `again`

#### Scenario: Second download stopped
- **WHEN** the interface sends `stop` for a finished file that is downloaded again
- **THEN** the feed sends `receivedState` with `done`, `again` true and `reason` `interrupted`

### Requirement: Finished files that can be pulled again
`again` SHALL be `true` in a `receivedState` with `done` while the present link offers the file, and SHALL be absent otherwise. When this changes, the feed SHALL send `receivedState` with `done` again. `pull` SHALL accept an item in this state. Only the browser engine SHALL send `again`.

#### Scenario: File finished
- **WHEN** a download has completed while the link is open
- **THEN** the feed sends `receivedState` with `state` `done` and `again` true

#### Scenario: Offer gone
- **WHEN** the link is lost, or the sender withdraws the file
- **THEN** the feed sends `receivedState` with `state` `done` without `again`, no `offerRemoved`, and a later `pull` of the file has no effect

### Requirement: Reasons
`reason` of an item with the state `failed` SHALL be a failure reason of `file-transfer`, or `unknown` for any other string from the peer. A received item that was stopped by the end of the session SHALL have the reason `sessionEnded`, which no peer sends. The feed SHALL carry codes and data, never sentences for the user.

#### Scenario: Unknown reason
- **WHEN** the peer sends `fail` with reason `diskOnFire`
- **THEN** the event carries `reason` `unknown`

#### Scenario: Session ends during a download
- **WHEN** a session ends with outcome `lost` while the native engine has one interrupted file
- **THEN** the feed sends `receivedState` with `state` `failed` and `reason` `sessionEnded` for it, and then `sessionEnded`

### Requirement: Files of a zip that is not complete
A file that a browser engine receives as part of a zip SHALL stay `receiving` until the whole zip is complete, with all its bytes in its last `progress`. All files of the zip SHALL then become `done` one after the other.

#### Scenario: Two of three files arrived
- **WHEN** two of three files of a zip have arrived and the third one is running
- **THEN** no `receivedState` with `done` was sent for any of them

### Requirement: Progress events
The feed SHALL report running transfers with `progress {id, own, bytes, size}`, where `own` is true for a sent item and `bytes` includes the bytes of earlier attempts that were kept. It SHALL send at most 10 per second and item.

#### Scenario: Resumed download
- **WHEN** a native engine pulls a file of 1 GiB with an offset of 300 MiB
- **THEN** its first `progress` carries `bytes` of at least 314572800

### Requirement: Progress of a download in a browser
In the browser engine `bytes` of a received file SHALL be the bytes that the browser's download has taken in this attempt. It SHALL begin at 0 with each pull.

#### Scenario: Second attempt
- **WHEN** a download was interrupted at 300 MiB and the file is pulled again
- **THEN** its first `progress` counts only bytes of the second attempt

### Requirement: Problems with added files
The feed SHALL report a problem with an added file or folder with `addedProblem {addedId, path, reason}`. `reason` SHALL be `read` when a file cannot be read, `name` for a name that is too long as `file-transfer` states, and `watch` when a folder cannot be watched and is scanned every 2 seconds instead. With `read` and `name` the file is not offered and gets no `ownItem`. Only a native engine SHALL send `watch`.

#### Scenario: One unreadable file
- **WHEN** a folder of ten files is added and one of them cannot be read
- **THEN** the feed sends one `addedProblem` with reason `read` and nine `ownItem` events

#### Scenario: Folder that cannot be watched
- **WHEN** a native engine cannot watch an added folder
- **THEN** the feed sends `addedProblem` with reason `watch`, and the files of the folder are offered, also new ones

### Requirement: Session events
The feed SHALL report a session with `server {state, version, clientVersion}`, `code {code}`, `joinFailed {reason, retryAfter}`, `linkState {state, deviceId, peerName, lan, peer, reason, peerVersion}` and, as its last session event, `sessionEnded {outcome, reason, retryAfter, peerVersion}`. The values SHALL be those of the outcomes and reasons of `peer-link` and `signaling`. `server.state` SHALL be `connected` or `disconnected`.

#### Scenario: Host gets a code
- **WHEN** the signaling server gives a host the code `4821`
- **THEN** the feed sends `code` with `code` `"4821"`

#### Scenario: Wrong code
- **WHEN** a guest joins a code that no host holds
- **THEN** the feed sends `joinFailed` with reason `invalid` and then `sessionEnded` with outcome `joinFailed` and reason `invalid`

### Requirement: Link states
`linkState.state` SHALL be `connecting` (paired, no link yet), `connected`, `reconnecting` (an open link was lost) or `waiting` (only on a host: the attempt ended and the host waits for the next guest). `peer` SHALL be `returned`, `restarted` or `new` and present only with `connected`. `reason` SHALL be present only with `waiting`, as `unreachable`, `updateNeeded` or `left`, and with `connecting`, as `away`.

#### Scenario: Link lost and back
- **WHEN** an open link is lost and the same peer returns with its state
- **THEN** the feed sends `linkState` with `reconnecting`, then `connecting`, then `connected` with `peer` `returned`

### Requirement: Host away for a moment
While the engine waits for a host that is away at the first join, as `peer-link` states, the feed SHALL report it once with `linkState` `connecting` and `reason` `away`, without `deviceId` and `peerName`, and SHALL send `joinFailed` for each refused `join`. The engine repeats the `join` by itself, so an interface SHALL NOT send `join` again. When a `join` succeeds, `connecting` without a reason SHALL follow.

#### Scenario: Host comes back
- **WHEN** a guest joins, gets `away` three times, and then succeeds
- **THEN** the feed sends three `joinFailed` with reason `away`, one `linkState` `connecting` with reason `away`, and then `linkState` `connecting` without a reason

#### Scenario: Host stays away
- **WHEN** the host does not return and the 10 minutes of `peer-link` have passed
- **THEN** the feed sends `sessionEnded` with outcome `joinFailed` and reason `away`

### Requirement: Start of a session
When a session starts, the feed SHALL first send `sessionStarted {role, code}`, with `role` `host` or `guest` and `code` only for a guest. Between `sessionStarted` and `sessionEnded` there SHALL be no other `sessionStarted`.

#### Scenario: Interface that attaches later
- **WHEN** a guest session with code `4821` runs and an interface attaches
- **THEN** it receives `sessionStarted` with role `guest` and code `4821`

### Requirement: Session commands
The feed SHALL accept `host {}` and `join {code}` to start a session and `end {}` to end it as its user. `host` and `join` during a session SHALL be refused. `end` without a session SHALL have no effect.

#### Scenario: Join while hosting
- **WHEN** a session as host runs and the interface sends `join`
- **THEN** the feed sends `commandFailed` with reason `state` and the session goes on

#### Scenario: End
- **WHEN** the interface sends `end` while a link is open
- **THEN** the peer receives `bye` and the feed sends `sessionEnded` with outcome `ended`

### Requirement: Item commands
The feed SHALL accept `addText {text}`, `remove {ids}`, `pull {ids}`, `stop {ids}` and `dismiss {ids}`. `ids` SHALL be a list, also for one item. In `remove` an entry SHALL be the `id` of an own item or an `addedId`, which stands for all of its items. The items SHALL be handled in the order given. An item that is gone, or whose state does not allow the command, SHALL be left out without `commandFailed`, because the item can change while the command is on its way.

#### Scenario: Pull of a withdrawn item
- **WHEN** the interface sends `pull` with two ids and the peer has just withdrawn the first
- **THEN** the second item is pulled and no `commandFailed` is sent

#### Scenario: Folder removed
- **WHEN** the interface sends `remove` with the `addedId` of a folder in `ids`
- **THEN** the feed sends `ownItemRemoved` for each of its items

#### Scenario: Folder of downloads cancelled
- **WHEN** the interface sends one `stop` with the ids of 5,000 pulled files
- **THEN** all of them are stopped

### Requirement: Dismissed items
A dismissed item, finished or not, SHALL get `receivedState` with `dismissed` as its last event and SHALL NOT be part of the state on attaching. What the peer is told is defined in `file-transfer`.

#### Scenario: List cleaned up
- **WHEN** the interface dismisses a finished item and another interface attaches later
- **THEN** the first gets `receivedState` `dismissed`, and no event for the later one mentions the item

### Requirement: Refused commands
The feed SHALL answer a command it cannot carry out with `commandFailed {command, reason}`, where `command` is the type of the command. `reason` SHALL be `state` when the session does not allow it, `text` when a text is empty or longer than 16,384 bytes, `unsupported` when the program cannot run a session, and `invalid` for an unknown type or a missing or wrong field. A refused command SHALL change nothing.

#### Scenario: Text too long
- **WHEN** the interface sends `addText` with a text of 20,000 bytes
- **THEN** the feed sends `commandFailed` with command `addText` and reason `text`, and no `ownItem`

#### Scenario: Wrong field
- **WHEN** the interface sends `join` with `code` `"48"`
- **THEN** the feed sends `commandFailed` with command `join` and reason `invalid`, and no session starts

#### Scenario: Single identifier
- **WHEN** the interface sends `stop` with a field `id` and no `ids`
- **THEN** the feed sends `commandFailed` with command `stop` and reason `invalid`

#### Scenario: Message without a type
- **WHEN** the feed receives a message whose `type` is absent or not a string
- **THEN** it answers `commandFailed` with `command` `""` and reason `invalid`

### Requirement: Pull above the limit
A browser engine SHALL refuse a `pull` above `browserInfo.fileLimit` with `commandFailed` and reason `fileLimit` when it asks for one file, and `zipLimit` when it asks for several that are too large together. The files SHALL stay as they were. When the engine learns only during the download that there is a limit, the answer comes late, as "Service worker that does not answer" of `browser-transfer` states.

#### Scenario: Download too large for this window
- **WHEN** `browserInfo` carries `fileLimit` 536870912 and the interface sends `pull` for a file of 600 MiB
- **THEN** the feed sends `commandFailed` with command `pull` and reason `fileLimit`, and the state of the file does not change

#### Scenario: Several files too large together
- **WHEN** the interface sends there `pull` for three files of 200 MiB
- **THEN** the feed sends `commandFailed` with reason `zipLimit`

### Requirement: Items outlive a session
Items SHALL stay in the lists when a session ends, with the states that `file-transfer` gives them at the end of a session, until `clear`.

#### Scenario: Files added before pairing
- **WHEN** a user adds two files, then hosts, and a guest connects
- **THEN** both files are offered

#### Scenario: Interface after the end
- **WHEN** a session ended with one delivered and one unfinished own file, and the interface attaches
- **THEN** it receives both items, one as `delivered` and one as `offered`

### Requirement: Clearing the lists
`clear {}` SHALL remove all items of both lists, forget all session events, and start with an empty state and a new `sessionId`. The feed SHALL then send `reset`, the current state and `resetEnd` to every listener, and no event for each removed item. `clear` SHALL be refused with reason `state` during a session. A browser SHALL also forget which files it has finished.

#### Scenario: Next session with another device
- **WHEN** a session has ended and the interface sends `clear` and then `host`
- **THEN** the next guest receives no offer from the earlier session

#### Scenario: Interface after clearing
- **WHEN** a session has ended with ten items and the interface sends `clear`
- **THEN** every listener receives `reset`, `settings` and `resetEnd` with no item and no session event between them

### Requirement: Settings
The feed SHALL accept `setAutoDownload {on}` and `setName {name}`, keep both values across restarts of the program, and send `settings {autoDownload, name}` after each change. Automatic download SHALL be off and `name` empty until the user sets them. A name of only white space SHALL count as none. `setName` SHALL change the name that the program gives for the next signaling connection, as "Values of each signaling connection" of `peer-link` states.

#### Scenario: Automatic download switched on
- **WHEN** three files are available and the interface sends `setAutoDownload` with `on` true
- **THEN** the feed sends `settings` with `autoDownload` true and the three files are pulled

#### Scenario: Program restarted
- **WHEN** automatic download was switched on and the program is started again
- **THEN** the first `settings` carries `autoDownload` true

### Requirement: Default device name
While the user has stored no name, the engine SHALL send the default name that the program gave it as `name` in the `hello` to the signaling server. `settings.name` SHALL stay empty in that case, so that the interface can tell a default from a choice. `setName` with an empty `name` SHALL return to the default.

#### Scenario: No name chosen
- **WHEN** the program starts the engine with the default name `Celular Android` and the user has stored no name
- **THEN** the peer sees `Celular Android` and `settings` carries `name` `""`

#### Scenario: Chosen name removed
- **WHEN** the user stored the name `Ana` and the interface sends `setName` with an empty `name`
- **THEN** `settings` carries `name` `""`, and the next signaling connection sends the default name

### Requirement: End of all transfers
When the last running or waiting transfer of both directions has ended and none started for 1 second, the feed SHALL send `transfersEnded {received, delivered, failed}` with the number of files that ended in each way since the last such event. A file whose transfer has not ended when the session ends, or when a link with another device opens, SHALL count as `failed`, whatever its state is. Until then a file with the state `interrupted` SHALL count as running. A text SHALL NOT cause the event.

#### Scenario: Mixed end
- **WHEN** four files were received, one was delivered and one failed, and nothing runs for 1 second
- **THEN** the feed sends `transfersEnded` with `received` 4, `delivered` 1 and `failed` 1

#### Scenario: Link lost in between
- **WHEN** the native engine loses the link during a download
- **THEN** no `transfersEnded` is sent while the session is reconnecting

#### Scenario: Session ends with unfinished files
- **WHEN** three files were received, a fourth is interrupted, an own file waits for its `ack`, and the session ends with outcome `lost`
- **THEN** the feed sends `transfersEnded` with `received` 3, `delivered` 0 and `failed` 2, and the own file is shown as `offered`

#### Scenario: Only a text
- **WHEN** a peer sends a text and nothing else
- **THEN** no `transfersEnded` is sent

### Requirement: Counting of ended transfers
A running or waiting download whose offer is removed, and a download that a browser engine reports with the reason `interrupted` or `refused`, SHALL count as `failed`. Files that were stopped, declined or removed by their own side SHALL NOT count, whatever reason they carry, so the event MAY carry three zeros. `clear` SHALL drop an event that is still waiting for its quiet second.

#### Scenario: Sender reloads during a download
- **WHEN** a sender reloads during a download and no longer offers the file on the next link
- **THEN** `transfersEnded` counts this file as `failed`

#### Scenario: Link lost during a download in a browser
- **WHEN** the browser engine loses the link while one file is received and nothing else runs
- **THEN** after 1 second the feed sends `transfersEnded` with `failed` 1, also while the session is reconnecting

#### Scenario: Only stopped files
- **WHEN** the user stops the only running download and nothing else runs
- **THEN** the feed sends `transfersEnded` with `received` 0, `delivered` 0 and `failed` 0

### Requirement: Own files that are pulled again
An own file that its peer has acknowledged SHALL NOT count in `transfersEnded` again when the same peer pulls it another time, however that transfer ends.

#### Scenario: Second pull stopped
- **WHEN** the peer pulls a delivered file again and stops it, and nothing else runs
- **THEN** the feed reports the file as `delivered`, and sends `transfersEnded` with `delivered` 0 and `failed` 0

### Requirement: Browser parts of the feed
`browserInfo`, `sessionSaved`, the field `again`, the reasons of "Interrupted downloads in a browser", the reasons `fileLimit` and `zipLimit` and the adding of files as browser objects SHALL exist only in the browser engine. Another engine SHALL send none of them. An interface SHALL recognize the browser engine by `browserInfo`, which the browser engine sends first after each `reset`.

#### Scenario: Native engine
- **WHEN** an interface attaches to the native engine
- **THEN** it receives no `browserInfo` between `reset` and `resetEnd` and offers no action to download a finished file again

### Requirement: Browser information
The browser engine SHALL send `browserInfo {fileLimit, missing}`. `fileLimit` SHALL be the most bytes of one download, and present only while the engine has to keep downloads in memory. When it comes or goes, the engine SHALL send `browserInfo` again. `missing` SHALL list what the browser lacks to run a session: `secureContext`, `webRtc` or `language`. When `missing` is not empty, `host` and `join` SHALL be refused with reason `unsupported`.

#### Scenario: Private window without a service worker
- **WHEN** a page finds no service worker within 10 seconds after its start
- **THEN** it sends `browserInfo` with `fileLimit` 536870912

#### Scenario: First visit
- **WHEN** the service worker is installed 3 seconds after the page was opened for the first time
- **THEN** no `browserInfo` with a `fileLimit` is sent

#### Scenario: Page without a secure context
- **WHEN** the page is opened as `http://192.168.0.10:4321/`
- **THEN** `missing` holds `secureContext`, and `host` is answered with `commandFailed` and reason `unsupported`

### Requirement: Session kept by the tab
When a page was loaded and its tab holds the session of an earlier page, the browser engine SHALL send `sessionSaved {role, code, ownItems}` before the first `resetEnd`. `ownItems` SHALL be the number of own files that were not delivered and are gone from the list. The interface continues that session by sending `host`, or `join` with the same code. The event SHALL be sent on later attaching only while no session was started on this page.

#### Scenario: Host page reloaded
- **WHEN** the page of the host of `4821` is reloaded while three own files are not delivered
- **THEN** the feed sends `sessionSaved` with role `host`, code `4821` and `ownItems` 3, and after `host` it sends `code` with `4821`

#### Scenario: Reloaded guest continues
- **WHEN** a guest page with an open link is reloaded and the interface sends `join` with the same code
- **THEN** the feed sends `sessionStarted`, then `linkState` with `reconnecting` and the `deviceId` of the host, and later `linkState` with `connected` and `peer` `new`, because the page knows no earlier link

#### Scenario: New tab
- **WHEN** Drop is opened in a new tab
- **THEN** no `sessionSaved` is sent

### Requirement: Adding files in a browser
The browser engine SHALL accept files as a list of `File` objects, and as the data of a drop or a paste. Each chosen file and each folder SHALL get its own `addedId`. The files SHALL appear through `ownItem`, in the order given. This is a function call beside the JSON commands, because a `File` has no JSON form.

#### Scenario: Two files and a folder dropped
- **WHEN** a user drops two files and one folder with three files
- **THEN** five `ownItem` events with three different `addedId` arrive
