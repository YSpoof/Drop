# desktop-local-server Specification

## Purpose

Serves the page of the desktop app on the local computer, keeps every other program, page and user away from it, and carries the session feed between the page and the native engine.

## Requirements

### Requirement: Local address only
The server SHALL listen on `127.0.0.1` only, on a free port chosen by the system at each start. It SHALL NOT listen on another address and SHALL NOT use the name `localhost`.

#### Scenario: Request from the network
- **WHEN** another computer in the network connects to the port on the address of this computer
- **THEN** the connection is refused

### Requirement: Only the user of the app
The server SHALL serve a connection only when the program at its other end belongs to the user who runs the app, as the operating system reports it. Every request on another connection, also one with a valid ticket or cookie, SHALL get status 403 before anything else is looked at. A program whose user cannot be determined SHALL be refused.

#### Scenario: Another user has the ticket
- **WHEN** another user of the computer reads the address of the fallback and requests it first
- **THEN** the answer is 403, the ticket stays valid, and the tab of the user opens

#### Scenario: Another user has the cookie
- **WHEN** a program of another user connects with the right cookie, `Host` and `Origin`
- **THEN** the answer is 403 and no WebSocket is opened

#### Scenario: Unknown owner
- **WHEN** the operating system names no owner for the connection
- **THEN** the answer is 403

### Requirement: Host check
The server SHALL answer a request only when its `Host` is exactly `127.0.0.1:<port>`. Any other request SHALL get status 403. A request that is not valid HTTP MAY be answered by the HTTP layer itself with its own error status; such a request SHALL NOT reach the app.

#### Scenario: Name that leads to this computer
- **WHEN** a web page at `http://evil.example:<port>` whose name resolves to `127.0.0.1` sends a request
- **THEN** the answer is 403

### Requirement: Secret of the run
At each start the app SHALL draw a secret of 32 random bytes. The browser SHALL hold it only as a cookie that scripts cannot read and that is not sent with requests from other sites. A request without exactly one cookie with this value SHALL get status 401, for every address except that of a ticket. The comparison SHALL take the same time for every wrong value. The secret SHALL NOT replace the check of the user, because a browser sends the cookie to every port of `127.0.0.1`.

#### Scenario: Another program
- **WHEN** a program without the cookie requests the page or a script file
- **THEN** the answer is 401 and holds nothing of the app

#### Scenario: Secret of an earlier run
- **WHEN** a request carries the cookie of an earlier run
- **THEN** the answer is 401

### Requirement: Cookie before the first page
In the application window the app SHALL set the cookie through the control pipe before it loads the page. The secret SHALL NOT appear in an address, an argument, a page, a script or a log.

#### Scenario: Window opened again
- **WHEN** the window opens again after a crash of the browser
- **THEN** the page loads without any address that holds a secret

### Requirement: Origin check
A request with an `Origin` other than `http://127.0.0.1:<port>`, or with more than one, SHALL get status 403. A WebSocket connection and a POST request SHALL carry the right `Origin`. A request that the browser marks as coming from another site or another port SHALL get status 403. Methods other than GET, HEAD and POST SHALL get status 405.

#### Scenario: Page on another local port
- **WHEN** a page at `http://127.0.0.1:3000` opens the WebSocket of the app and the browser adds the cookie
- **THEN** the answer is 403

#### Scenario: WebSocket without an origin
- **WHEN** a program opens the WebSocket with the right cookie and no `Origin`
- **THEN** the answer is 403

### Requirement: Content policy
Every answer SHALL carry a Content Security Policy that allows scripts, styles, fonts and images only from the local server, images also as `data:`, and connections only to the local server. It SHALL forbid inline scripts, embedding of the page, and forms to other sites. The page SHALL load nothing from the internet and SHALL have no analytics.

#### Scenario: Peer sends markup
- **WHEN** a peer offers a file named `<img src=x onerror=alert(1)>` or sends such a text
- **THEN** the name is shown as text and no script runs

#### Scenario: Computer without internet
- **WHEN** the computer is offline and the app is started
- **THEN** the page is complete, and starting a session reports that the server cannot be reached

### Requirement: No paths from the page
The server SHALL offer no command and no address that takes a path of the computer. Files SHALL enter only through a native dialog, a drop or paste by the user, or the arguments of a start. Commands on stored files SHALL name an item by its identifier.

#### Scenario: Compromised page
- **WHEN** a script in the page sends `showInFolder` with `/home/ana/.ssh/id_ed25519` as `id`
- **THEN** nothing is opened or read, and the answer is `commandFailed` with reason `gone`

### Requirement: Feed over one WebSocket
The page SHALL receive events and send commands over one WebSocket at `/feed`. Each message SHALL be one JSON object of `session-feed` or of this capability. The app SHALL follow `session-feed` as a native engine: it SHALL send no event that exists only in a browser, and SHALL answer `save` with `commandFailed` and reason `invalid`.

#### Scenario: Command of the shared feed
- **WHEN** the page sends `{"type":"join","code":"4821"}`
- **THEN** the native engine joins the code, and `sessionStarted` with role `guest` arrives

#### Scenario: Message that is not a command
- **WHEN** the page sends text that is not a JSON object with a `type`
- **THEN** the answer is `commandFailed` with reason `invalid` and the connection stays open

### Requirement: Full state on each connection
On each connection the app SHALL first send the state on attaching as `session-feed` defines it, from `reset` to `resetEnd`. Directly after `reset` it SHALL send `desktopInfo`, and before `resetEnd` also `pageValues`, `stats`, the last `desktopFolder` of each added folder, and `reminder` when it is due. The state SHALL include items and changes from the time in which no page was connected.

#### Scenario: Reload during a transfer
- **WHEN** the page is reloaded after 400 MiB of a 1 GiB download
- **THEN** the new page receives the item with state `receiving` and a `progress` of at least 419430400 bytes, before `resetEnd`

#### Scenario: Finished without a page
- **WHEN** a download finishes while the page is loading
- **THEN** the page receives the item once, with state `done`

### Requirement: Problems while no page is connected
An `addedProblem` that arises while no page is connected SHALL be sent once, directly after the next `resetEnd`. The app SHALL keep at least the first 100 of them.

#### Scenario: Second start during a reload
- **WHEN** a second start hands over a path that cannot be read while the page is loading
- **THEN** the page receives one `addedProblem` for it after `resetEnd`, and none after a further reload

### Requirement: Clearing the lists in the desktop app
After `clear` the page SHALL receive the full state from `reset` to `resetEnd` without items, folders and session events. The page SHALL NOT have to wait for a file that is still being stored. Such a file SHALL be stored completely and SHALL count in the statistics.

#### Scenario: Slow disk
- **WHEN** the last step of storing a file hangs on a slow network drive, the session ends, and the page sends `clear`
- **THEN** the empty state arrives at once and a new session can start

### Requirement: One active page
Only the newest connection SHALL be active. When a page connects while another one is connected, the app SHALL send `detached {}` to the older one and close it. An interface that received `detached` SHALL NOT connect again by itself.

#### Scenario: Two tabs in the default browser
- **WHEN** the user opens the page in a second tab
- **THEN** the second tab works, and the first one says that Drop is open in another tab and stays idle

### Requirement: Lost connection to the app
When the WebSocket closes without `detached` or `quitting`, the page SHALL connect again after 1 second and then every second, and SHALL say so when it takes longer than 3 seconds. After 60 seconds it SHALL say that Drop has ended.

#### Scenario: Short interruption
- **WHEN** the connection closes and the app still runs
- **THEN** the page shows the current state about 1 second later without a message

### Requirement: Slow page
The engine SHALL never wait for the page, and no command SHALL wait for an open dialog, a disk or the browser because of an earlier command, except commands of the same kind. Of several `progress` events of one item that the page has not received yet, the app SHALL send only the last. When the page takes no data for 10 seconds, the app SHALL close the connection.

#### Scenario: Page is stopped
- **WHEN** the page does not run for 5 minutes during a transfer
- **THEN** the transfer keeps its speed, the memory use of the app stays bounded, and the page shows the current state once it runs again

### Requirement: Information about the app
`desktopInfo {platform, window, version, computerName, siteOrigin, downloadDir, downloadDirSet, downloadDirOk, menuEntry, updateLink}` SHALL be sent again after each change. `platform` SHALL be `linux` or `windows`, and `window` `app` or `tab`. `downloadDirSet` SHALL be true when the user chose the folder. `menuEntry` SHALL be present on Linux only. `updateLink` SHALL be present only when a newer release exists. An interface SHALL recognize the desktop app by this event.

#### Scenario: Windows
- **WHEN** the page connects in the application window on Windows
- **THEN** `desktopInfo` holds `platform` `windows` and `window` `app`, and no `menuEntry`

#### Scenario: Download folder changed
- **WHEN** the user chose another download folder
- **THEN** `desktopInfo` arrives with the new `downloadDir`

### Requirement: Commands of the desktop app
Beside the commands of `session-feed` the app SHALL accept `pickFiles {}`, `pickFolder {}`, `dropped {batch, count}`, `showInFolder {id}`, `openDownloads {}`, `pickDownloadDir {}`, `resetDownloadDir {}`, `setMenuEntry {on}`, `openLink {url}`, `resetStats {}`, `closeReminder {}`, `setPageValue {key, value}`, `raise {}` and `quit {}`.

#### Scenario: Quit
- **WHEN** the page sends `quit`
- **THEN** it receives `quitting {}`, the session ends, and the app exits as after closing the window

#### Scenario: Menu entry on Windows
- **WHEN** the page sends `setMenuEntry` on Windows
- **THEN** the answer is `commandFailed` with reason `unsupported`

### Requirement: Refused desktop commands
A desktop command that cannot be carried out SHALL be answered with `commandFailed {command, reason}`. Beside the reasons of `session-feed`, `reason` SHALL be `busy` when a dialog is already open, `gone` when the item or its file does not exist any more, and `system` when the operating system refused the action or did not answer in 10 seconds. `host` and `join` SHALL be refused with reason `folder` when the download folder cannot be used.

#### Scenario: Two dialogs
- **WHEN** the page sends `pickFiles` while a file dialog is open
- **THEN** the answer is `commandFailed` with command `pickFiles` and reason `busy`, and the open dialog stays

### Requirement: Links open outside
`openLink` SHALL open an address with the scheme `https`, `http` or `mailto` and at most 2,048 bytes with the default program of the system. A `mailto` address SHALL hold only the recipient, without `?`. Any other address SHALL be answered with `commandFailed` and reason `invalid`.

#### Scenario: Address of a file
- **WHEN** the page sends `openLink` with `file:///usr/bin/xterm`
- **THEN** nothing is opened and the answer is `commandFailed` with reason `invalid`

#### Scenario: Mail with an attachment
- **WHEN** the page sends `openLink` with `mailto:a@example.com?attach=/home/ana/.ssh/id_ed25519`
- **THEN** nothing is opened and the answer is `commandFailed` with reason `invalid`

### Requirement: Values that the page stores
The address of the page differs at each start, so nothing that the page stores in the browser lasts. The app SHALL keep such values for it: `setPageValue {key, value}` SHALL store a text, and `pageValues {values}` SHALL carry all of them on each connection. A key SHALL have at most 64 bytes and a value at most 1,024. There SHALL be at most 32 keys. Beyond these limits the answer SHALL be `commandFailed` with reason `invalid`.

#### Scenario: Second start
- **WHEN** the user finished the first run and starts the app again
- **THEN** the first run does not appear

#### Scenario: Value too long
- **WHEN** the page sends `setPageValue` with a value of 2,000 bytes
- **THEN** the answer is `commandFailed` with reason `invalid`, and the stored values are unchanged

### Requirement: Settings of the feed
The app SHALL keep the values of `setAutoDownload` and `setName` in the configuration file. The name SHALL be the one shared with the CLI. While it is empty, `settings.name` SHALL be empty, the peer SHALL see the name of the computer, and the page SHALL show that name as the default.

#### Scenario: Name set in the CLI
- **WHEN** the user set the name `Notebook da Ana` in the CLI and then starts the desktop app
- **THEN** the peer and the settings show `Notebook da Ana`

#### Scenario: No name
- **WHEN** no name is set on the computer `notebook-ana`
- **THEN** the page and the peer show `notebook-ana`

### Requirement: Page of the desktop app
The page SHALL be that of `web-ui`, with the differences that the capabilities of the desktop app state. It SHALL belong to the build of the app: it SHALL NOT load itself again because the signaling server reports another build. Where `web-ui` offers to load a newer page, the desktop app SHALL offer the download of the newer app.

#### Scenario: Server with another build
- **WHEN** the signaling server has another build identifier than the app and the user ends a session
- **THEN** the home screen appears without a reload

#### Scenario: App too old for the server
- **WHEN** the session ends as `serverUnsupported`
- **THEN** the page offers the link to the current app, and no `Atualizar agora`

### Requirement: Same-network mark
For each signaling connection the app SHALL ask `https://api.ipify.org` for its public IPv4 address and send it as `publicIpv4` in `hello`. It SHALL wait at most 3 seconds and SHALL leave the field out when there is no answer. The address SHALL be sent to no one but the signaling server.

#### Scenario: Phone in the same network
- **WHEN** the desktop app and a phone behind the same public address pair
- **THEN** `linkState` carries `lan` true and the page shows the same-network mark

#### Scenario: Service not reachable
- **WHEN** the service does not answer within 3 seconds
- **THEN** the session starts without the field

### Requirement: Share link and QR code
The share link and the QR code SHALL lead to the public site, `<origin>/?c=<code>`, with the origin that follows from the address of the signaling server. They SHALL never hold the local address. The local server SHALL produce the QR code itself.

#### Scenario: Host on the desktop
- **WHEN** the desktop app hosts with code `4821` and the default server
- **THEN** the link is `https://drop.lzart.com.br/?c=4821`, and a phone that reads the QR code opens this address
