# browser-transfer Specification

## Purpose

Describes what is particular to a web browser as a Drop client. The browser engine follows `signaling`, `peer-link` and `file-transfer`. This capability adds how it keeps its identity across reloads, how it streams received files into downloads of the browser, what it does when such a download ends early, how it sends chosen files, and how it behaves in the background.

## Requirements

### Requirement: Device identifier of a browser
The browser engine SHALL draw a `deviceId` of 32 lowercase hexadecimal characters at its first start and keep it in the storage of the site, so that all tabs and later visits have the same one. When the browser refuses that storage, the page SHALL use an identifier of its own until it is closed.

#### Scenario: Second visit
- **WHEN** a user closes the browser and opens Drop again the next day
- **THEN** `hello` carries the same `deviceId` as before

#### Scenario: Storage refused
- **WHEN** the browser blocks the storage of the site
- **THEN** the page works with a random `deviceId` and another page gets a different one

### Requirement: Session identifier of a page
Each load of the page SHALL start with an empty state and draw a new `sessionId`, which SHALL NOT be stored. A page that stays loaded SHALL keep its `sessionId`, also when it was hidden, frozen or without a connection. So a peer sees a reloaded page as restarted, and a page that only lost its link as returned.

#### Scenario: Reload
- **WHEN** a page with an open link is reloaded and connects again
- **THEN** the peer reports it as restarted and offers all of its items again

#### Scenario: Phone unlocked
- **WHEN** a phone was locked, the link was lost, and the page was not unloaded
- **THEN** the peer reports the page as returned, a file that the page was sending to a native client continues, and a download of the page that was interrupted waits for the user

#### Scenario: Duplicated tab
- **WHEN** a user duplicates a tab with a session
- **THEN** the two tabs have different `sessionId` values

### Requirement: Session kept in the tab
During a session the engine SHALL keep in the storage of the tab: its role, the code, the token of the code or of the pairing, the `deviceId` of the peer of the last open link (the kept peer), the number of own files that are not delivered, and the time. It SHALL renew the entry when a value changes, at least every 60 seconds, and when the page becomes hidden.

#### Scenario: Files not delivered yet
- **WHEN** a page with five own files, two of them delivered, is reloaded during a session
- **THEN** the kept entry states 3 own files

### Requirement: End of the kept session
The engine SHALL delete the kept entry when the session ends with any outcome except `serverUnreachable`, and SHALL ignore an entry older than 10 minutes.

#### Scenario: Tab restored on the next day
- **WHEN** the browser restores a tab that had a guest session the day before
- **THEN** the engine reports no saved session and joins nothing by itself

#### Scenario: Session ended by the user
- **WHEN** the user ends the session and reloads the page
- **THEN** the engine reports no saved session

### Requirement: Continuing after a reload
A session started with the role and the code of the kept entry SHALL be a restored session as `peer-link` defines it, with the kept role, code, token and, if there is one, the kept peer. Any other session SHALL start without the kept entry.

#### Scenario: Host reloads
- **WHEN** the page of the host of `4821` is reloaded within 10 minutes and hosts again
- **THEN** it gets `4821` back and the waiting guest connects to it again

#### Scenario: Guest reloads
- **WHEN** a guest page is reloaded and joins the same code while the server still holds its old connection
- **THEN** the join succeeds at once

#### Scenario: No link before the reload
- **WHEN** a guest page is reloaded before its first link opened, and its `join` is answered with `away`
- **THEN** there is no kept peer, so the session goes on as at any first join of a host that is away

### Requirement: Own items after a reload
A reload SHALL remove the own items from the list, because a browser gives up its access to chosen files. The page SHALL then send `offersEnd` without offering them. A file that the user adds again unchanged SHALL be offered with equal `name`, `size`, `mtime` and `head`, so that the receiver can continue it.

#### Scenario: Sender reloaded during a transfer
- **WHEN** a sending page is reloaded after a native receiver stored 1 GiB of a file and the user adds the same file again
- **THEN** the receiver pulls it with the bytes it holds as `offset`

### Requirement: Public address in the hello
For each signaling connection the engine SHALL ask `https://api.ipify.org` for the public IPv4 address of the browser and send it as `publicIpv4` in `hello`. It SHALL wait at most 3 seconds for the answer and SHALL leave the field out when there is none. The address SHALL be sent to no one but the signaling server.

#### Scenario: Service blocked
- **WHEN** a content blocker rejects the request
- **THEN** `hello` is sent at once without `publicIpv4`

#### Scenario: Service silent
- **WHEN** the service does not answer
- **THEN** `hello` is sent 3 seconds after the request

### Requirement: Received files as downloads
The engine SHALL stream the content of a received file into a download of the browser while it arrives, on every browser with a service worker. It SHALL store no received content on the site, and SHALL NOT collect it in memory. It SHALL announce the exact size of the file or the zip to the browser.

#### Scenario: Large file
- **WHEN** a browser receives a file of 4 GiB
- **THEN** its download is visible in the browser from the first content on, shows the full size, and the finished file equals the source

#### Scenario: Two devices of one kind
- **WHEN** an iPhone and an Android phone each receive the same file in a browser with a service worker
- **THEN** both get it as an ordinary download, without a further tap

### Requirement: Content the browser has not taken
The engine SHALL send `credit` for content only as fast as the browser's download takes it, or when it was dropped. The page and the service worker together SHALL hold at most 12 MiB of received content that the browser has not taken, over all downloads. When a download ends early, all of its content SHALL count as dropped.

#### Scenario: Slow disk
- **WHEN** the browser reads nothing from a download for 10 seconds because the disk is busy
- **THEN** the sender pauses, at most 12 MiB wait in the page and the worker, and the transfer then goes on

#### Scenario: Download cancelled with waiting content
- **WHEN** the user cancels a download in the browser while 5 MiB of it were not taken
- **THEN** a `credit` includes them, and the next pulled file is received at full speed

### Requirement: Stored and held content of a browser
For `file-transfer`, content that the browser's download has taken SHALL count as stored, and a file SHALL count as finished when its whole download was handed to the browser. A browser SHALL count as holding no content of an unfinished file, so each of its pulls SHALL carry `offset` 0.

#### Scenario: Pull after an interruption
- **WHEN** the link was lost after 200 MiB of a file and the user pulls it again
- **THEN** the `pull` carries `offset` 0, and the whole file arrives in a new download

### Requirement: Only whole downloads end as complete
The engine SHALL end a download of the browser as complete only when every announced byte was handed to it. In every other case it SHALL make the browser's download fail, as long as the service worker runs. Whatever the browser shows, the engine SHALL NOT report a file as finished whose download was not whole.

#### Scenario: Stopped download
- **WHEN** the user stops a file of 1 GiB in Drop after 300 MiB
- **THEN** the browser shows its download as failed or canceled, and Drop shows the file as an offer

#### Scenario: Session ends during a download
- **WHEN** the session ends while a file is being received, or before the browser has taken the last of it
- **THEN** the browser shows its download as failed or canceled, and the file is reported as failed with reason `sessionEnded`

### Requirement: Ending a download on request
A stop, a dismissal and the end of the session SHALL end a download at any moment before the browser has taken the last of it, also when all of its content has arrived. A `withdraw` or a lost link SHALL NOT end it once all content has arrived. While the link is open, the engine SHALL send `stop` for the files of a stopped download, also after the end-of-stream frame.

#### Scenario: Small file behind a dialog
- **WHEN** all content of a file has arrived, a dialog of the browser keeps it from being taken, and the user stops it
- **THEN** within 1 second the file is an offer again, the sender shows it as offered, and the next pulled file is received

### Requirement: Type of a download
The engine SHALL hand every received file to the browser as a plain binary file, whatever type the sender names, and with a policy that allows the answer nothing, so that no content of a peer is shown or run as part of the site.

#### Scenario: File that claims to be a page
- **WHEN** a peer offers `nota.html` and names its type as `text/html`
- **THEN** the browser saves it as a file, and shows none of it

### Requirement: Beginning of a download
A download of the browser SHALL begin when the first content of its file or zip arrives, for empty files at their end, and SHALL need no tap. When the browser has not begun it 60 seconds later, the engine SHALL end it as interrupted with reason `refused` and go on with the next pulled file.

#### Scenario: File in the queue
- **WHEN** a user pulls two files one after the other
- **THEN** the browser lists the download of the second one only when its first content arrives

#### Scenario: Several downloads not allowed
- **WHEN** the browser does not allow a second download without a user action and never asks for its content
- **THEN** the file is an offer again with reason `refused`, and the sender does not show it as failed

#### Scenario: Empty file
- **WHEN** a user pulls a file of 0 bytes
- **THEN** the browser saves an empty file with its name

#### Scenario: Empty file that the browser never asks for
- **WHEN** the browser does not begin the download of a file of 0 bytes
- **THEN** the file is not reported as finished, and is an offer with reason `refused` after 60 seconds

### Requirement: Interrupted download
A download SHALL count as interrupted when it ends before it is complete because the link was lost, or because the browser, its user or the service worker ended it. The file SHALL be an offer again at once, with a reason as `session-feed` states. The engine SHALL send `stop` for it while the link is open, and SHALL NOT send `fail`.

#### Scenario: Cancelled in the browser
- **WHEN** the user cancels a running download in the list of the browser while another file is pulled
- **THEN** the file is an offer again with reason `interrupted`, the sender shows it as offered, and the other file is received

#### Scenario: Disk full
- **WHEN** the browser ends a download because the disk is full
- **THEN** the file is an offer again with reason `interrupted`

### Requirement: No download again by itself
For as long as the page stays loaded, the engine SHALL NOT pull a file again by itself after it was pulled and its download was interrupted, begun or not. This holds for a returned and for a restarted peer, and with automatic download on: the content SHALL count as refused content of `file-transfer`. Only a pull by the user SHALL download it again, from the first byte.

#### Scenario: Peer returns
- **WHEN** the link is lost during a download and the peer returns
- **THEN** no `pull` is sent for the file until the user asks for it

#### Scenario: Automatic download on
- **WHEN** automatic download is on, the user cancels a download in the browser, and the sender restarts and offers the file again
- **THEN** the file is listed as an offer and is not pulled

### Requirement: Unfinished files after a reload
A page that was loaded again SHALL know only the files that it finished in this session. A file whose download the reload cut SHALL be an offer like any other for it: with automatic download on it is downloaded from the first byte, otherwise it waits for a tap.

#### Scenario: Reload during a download with automatic download on
- **WHEN** a page with automatic download on is reloaded while one of two files is still arriving, and the other was finished before
- **THEN** the finished file is confirmed without content, and the other one is downloaded again from the first byte

### Requirement: Lost link and pulled files
When the link is lost, every file that was pulled and is not finished SHALL be an offer again with reason `interrupted`, also one whose download had not begun. When the last content of a download had already arrived, the download SHALL be completed instead.

#### Scenario: Three files pulled
- **WHEN** the link is lost while the first of three files, pulled one by one, is received
- **THEN** its download fails in the browser, all three are offers with reason `interrupted`, and each is pulled again only when the user asks, also with automatic download on

#### Scenario: Link lost after the last byte
- **WHEN** the link is lost after all content of a file arrived and before the browser has taken it
- **THEN** the download completes, the file is reported as finished, and the offer of the returned peer is answered with `ack`

### Requirement: Interrupted files across a new link
An interrupted file SHALL stay in the list when the next link opens, and SHALL keep its reason when it is offered again. When a restarted sender offers it with a new `id`, the new item SHALL take its place. When `offersEnd` arrives and the file was not offered, it SHALL leave the list.

#### Scenario: Sender restarted
- **WHEN** a download was interrupted and the restarted sender offers the same content with a new `id`
- **THEN** the list shows the file once, as an offer with reason `interrupted`

### Requirement: Files pulled without a link
Files that one command pulls while there is no link SHALL be pulled together when the same peer has returned and its `offersEnd` has arrived, as one download of those that it offered again. The same SHALL hold for a pull given on a link before its `offersEnd` when not all of its files are offered yet; when that link is lost first, the pull SHALL wait for the next one.

#### Scenario: Tapped right after the link came back
- **WHEN** a zip of three files was interrupted, the link is open again, only the first file was offered again, and the user taps `Baixar` on the folder
- **THEN** nothing is sent until `offersEnd`, and then one download with all three files begins

#### Scenario: Pulled while reconnecting
- **WHEN** the user pulls three offered files with one command while the session is reconnecting, and the peer returns without one of them
- **THEN** one zip with the other two is downloaded

### Requirement: Service worker that stops
While a download is open the engine SHALL keep the service worker running, also when no content arrives for several minutes. When the worker stops all the same, the engine SHALL notice it within 40 seconds while the page is visible, and in a hidden page as soon as its timers run, SHALL end the download as interrupted, and SHALL go on with the next pulled file.

#### Scenario: Slow sender
- **WHEN** a sender delivers no content for 5 minutes while the link stays open
- **THEN** the download goes on afterwards and completes

#### Scenario: Hidden page with late timers
- **WHEN** the timers of a hidden page run once a minute while its service worker runs
- **THEN** no download is ended for this reason

#### Scenario: Worker ended by the browser
- **WHEN** the browser ends the service worker in the middle of a file and shows the cut file as a finished download
- **THEN** Drop reports the file as an offer with reason `interrupted`, and never as finished

### Requirement: Download that stands still
The engine SHALL NOT end a download because the browser takes nothing from it for a while, for example because the user paused it or has not answered a dialog of the browser. Files that were pulled after it SHALL wait.

#### Scenario: Paused by the user
- **WHEN** the user pauses a download in the browser for 10 minutes and continues it, while the link stays open
- **THEN** it completes, and the file pulled after it is received then

### Requirement: Page that goes away during a download
When the page is closed, reloaded, crashes or is ended by the system, its running downloads SHALL fail in the browser within 5 seconds. The browser SHALL NOT be left with a cut file that it shows as finished.

#### Scenario: Reload in the middle of a file
- **WHEN** a page is reloaded after 200 MiB of a file of 1 GiB
- **THEN** the browser shows the download as failed or canceled, and the file is an offer when the peer offers it again

#### Scenario: Tab crash
- **WHEN** the tab crashes during a download
- **THEN** the browser shows the download as failed or canceled

### Requirement: Confirmation to the sender
The engine SHALL send `ack` for a file when every byte of its download was handed to the browser, and for the files of a zip when this holds for the whole zip. It SHALL NOT wait for anything after that, because the browser does not tell what becomes of a download.

#### Scenario: Zip not complete yet
- **WHEN** two of three files of a zip have arrived
- **THEN** the sender shows none of them as delivered

#### Scenario: Zip complete
- **WHEN** the end of a zip with three files was handed to the browser
- **THEN** the sender shows all three as delivered

### Requirement: One pull, one download
The files of one `pull` command SHALL arrive as one download: a single file as itself, several as one zip that is written while they arrive. The entries of a zip SHALL be the files of the command, in its order, and SHALL NOT change afterwards. A file that is already being downloaded SHALL be left out of a new command.

#### Scenario: Folder pulled
- **WHEN** a user pulls a folder of 200 files with one command
- **THEN** the browser shows one download of a zip from the first content on, and at its end the zip holds the 200 files

#### Scenario: File added during the download
- **WHEN** a watched folder of the sender gets a new file while its zip is downloaded
- **THEN** the file is a new offer and not part of that zip

### Requirement: Zip that fails
When a file of a zip fails, is withdrawn, stopped or dismissed, or when its download is interrupted, the whole zip SHALL fail, also when it had not begun. The file that caused it SHALL get its own state and reason. Every other file of the zip SHALL count as interrupted, also one that had arrived completely. Files that the user stopped SHALL be offers without a reason, or finished as "Second download that ends early" states.

#### Scenario: Unreadable file in a folder
- **WHEN** the sender cannot read the 50th of 200 files that were pulled together
- **THEN** the download fails in the browser, that file is failed with reason `read`, and the other 199 are offers with reason `interrupted`

#### Scenario: Link lost during a zip
- **WHEN** the link is lost after 50 of 200 files arrived
- **THEN** the download fails in the browser, no zip that can be opened is shown as finished, and the returned peer offers all 200 files

#### Scenario: Whole folder stopped
- **WHEN** the user stops all files of a running zip with one command
- **THEN** all of them are offers without a reason

### Requirement: Automatic download as one pull
With automatic download on, the engine SHALL pull offered files together, as if by one command, once `offersEnd` has arrived and no further offer came for 1 second. Files offered later SHALL form the next pull.

#### Scenario: Automatic download of many small files
- **WHEN** automatic download is on and a peer offers 100 small files one after the other within 2 seconds
- **THEN** one zip with 100 files is downloaded

#### Scenario: Files offered during the download
- **WHEN** two more files are offered while that zip is running
- **THEN** they are downloaded after it as a zip of their own

### Requirement: Downloads without a service worker
When no service worker of Drop runs 10 seconds after the start of the page, the engine SHALL keep the content of a file or a zip in memory until it is complete and SHALL then hand it to the browser whole. All other rules SHALL stay the same.

#### Scenario: Private window
- **WHEN** a private window without a service worker receives a file of 100 MiB
- **THEN** the browser saves the whole file at its end

#### Scenario: Link lost
- **WHEN** the link is lost in the middle of such a file
- **THEN** nothing is saved, and the file is an offer with reason `interrupted`

### Requirement: Limit without a service worker
Without a service worker one download SHALL have at most 536,870,912 bytes (512 MiB), a zip with everything it holds. A `pull` of more SHALL be refused as a whole with `commandFailed` before any content is requested, with reason `fileLimit` for one file and `zipLimit` for several. The peer SHALL be sent nothing, and the files SHALL stay as they were. Automatic download SHALL leave such files to the user.

#### Scenario: File too large for memory
- **WHEN** a file of 600 MiB is pulled in a private window without a service worker
- **THEN** the command is refused with reason `fileLimit`, and the file stays an offer on both sides

#### Scenario: Files too large together
- **WHEN** three files of 200 MiB are pulled with one command there, and then each by its own command
- **THEN** the first command is refused with reason `zipLimit`, and each of the three files is then received

### Requirement: Room in memory
Without a service worker, a file that was handed to the browser SHALL count as held until its address is dropped, 60 seconds later. A download SHALL begin only when its size and the bytes held are at most 536,870,912 together, and SHALL wait otherwise; while it waits its files are `receiving` without bytes and the sender is given no credit. A stop, a lost link or the end of the page SHALL end the wait.

#### Scenario: Three files one after the other
- **WHEN** a window without a service worker downloads three files of 200 MiB one after the other
- **THEN** the third begins only after the first is no longer held, and all three are saved whole

#### Scenario: Stopped while waiting
- **WHEN** the user stops a download that waits for room
- **THEN** it ends at once, and the next pull proceeds

### Requirement: Service worker that does not answer
When a pulled file arrives, the service worker does not answer, and the download is above the limit of a page without one, the engine SHALL send `stop` for its files, SHALL report them as they were before the pull, without a reason, and SHALL send `commandFailed` as for a refused `pull`. It SHALL then send the new `browserInfo`, and SHALL do the same with every waiting pull above the limit. Files of automatic download SHALL cause no `commandFailed`.

#### Scenario: Worker silent at the first content
- **WHEN** a user pulled a file of 2 GiB and then one of 1 MiB, and the service worker does not answer when the first content arrives
- **THEN** the first file is an offer again, the feed sends `commandFailed` with reason `fileLimit` and `browserInfo` with a `fileLimit`, and the second file is received

### Requirement: Files finished in this session
The tab SHALL remember the content identity of each file that it downloaded completely, until `clear`, and across a reload for as long as it keeps the session. It SHALL NOT keep names or content for this. An offer of such content SHALL be answered with `ack` without a pull and reported as `done`, and SHALL NOT be pulled by automatic download. For `file-transfer` the content SHALL count as finished and still held.

#### Scenario: Receiver reloaded
- **WHEN** a page downloaded three of five files, is reloaded, and the peer offers all five again
- **THEN** three are shown as done without a transfer, and two are shown as offers or pulled

#### Scenario: Lists cleared
- **WHEN** a session ended after a file was downloaded, the interface sends `clear`, and the same device offers the file in the next session
- **THEN** it is shown as a new offer

### Requirement: Finished file of a restarted sender
When a restarted sender offers content that the tab remembers and still lists as finished, the new item SHALL take the place of the listed one, so that the file can be downloaded again under its new `id`. When the user had dismissed the finished file, the new item SHALL stay hidden.

#### Scenario: Sender restarted
- **WHEN** a file was downloaded and the restarted sender offers it with a new `id`
- **THEN** the list shows it once, as done and available to be downloaded again

### Requirement: Downloading a finished file again
A finished file SHALL be available for another `pull` while the present link has offered it and the sender has not withdrawn it. Such a pull SHALL transfer the whole file into a new download. When the link is lost or the file is withdrawn, the file SHALL stay finished and this SHALL end.

#### Scenario: Download deleted by mistake
- **WHEN** a user deletes a downloaded file and pulls it again while the sender is connected
- **THEN** the file is transferred again and saved as a new download

#### Scenario: After a reconnect
- **WHEN** the link is lost after a file was finished, and the same peer returns
- **THEN** the file stays finished and cannot be pulled again

#### Scenario: Withdrawn by the sender
- **WHEN** the sender removes a delivered file from its list
- **THEN** the file stays finished at the receiver and cannot be pulled again

### Requirement: Second download that ends early
When a second download of a finished file does not complete for any reason, a stop by the user included, the file SHALL stay finished, because the first download is whole, and SHALL carry a reason as `session-feed` states. It SHALL NOT wait for its peer, and SHALL stay in the list when the peer returns without offering it.

#### Scenario: Link lost during the second download
- **WHEN** the link is lost while a finished file is downloaded again, and the same peer returns
- **THEN** the second download fails in the browser, and the file stays in the list as done, after `offersEnd` too

#### Scenario: Withdrawn during the second download
- **WHEN** the sender removes the file while it is downloaded again
- **THEN** the second download fails in the browser, and the file stays done and cannot be pulled again

### Requirement: Name of a single file
A single file SHALL be downloaded under the last segment of its cleaned name. Characters that the browser does not accept MAY be replaced by it.

#### Scenario: File from a folder
- **WHEN** a user pulls only `photos/2026/a.jpg`
- **THEN** the browser saves `a.jpg`

#### Scenario: Accents and emoji
- **WHEN** a user pulls `Relatório 📈.pdf`
- **THEN** the browser saves a file with this name

### Requirement: No peer content on the site
The engine SHALL hand a received file to the browser only as a download of type `application/octet-stream`, and SHALL NOT open, render or run it under the address of Drop.

#### Scenario: HTML file with a script
- **WHEN** a peer sends `invoice.html` with a script and the user downloads it
- **THEN** the browser downloads the file and the script does not run

### Requirement: Content of a zip
A zip SHALL hold its files without compression, with the CRC-32, size and modification time of each, and with the time in the time zone of the browser. It SHALL use the 64-bit form only for what needs it: a size or position of 4,294,967,295 bytes or more, or 65,535 files or more. Programs that read a zip from its start to its end without jumping SHALL be able to unpack it.

#### Scenario: Usual zip
- **WHEN** three files of together 100 MB are downloaded as a zip
- **THEN** the zip needs no 64-bit records and other programs unpack three files that equal their sources

#### Scenario: Large zip
- **WHEN** one file of 5 GiB and one after it are downloaded together
- **THEN** both are unpacked unchanged by a program that supports 64-bit zips

#### Scenario: Names with accents
- **WHEN** a zip with `férias/praia é.jpg` is unpacked on Linux with the program `unzip`
- **THEN** the file has this name

### Requirement: Names inside a zip
The entries of a zip SHALL have the cleaned names with their folders, in UTF-8 and marked as such. When a name is already used by another entry, compared without regard to case, or by a folder of another entry, the entry SHALL get the first free name of the form `name (n).ext`, as for files stored by name.

#### Scenario: Equal names
- **WHEN** `a.txt` and `A.txt` are downloaded together
- **THEN** the zip holds `a.txt` and `A (1).txt`

#### Scenario: Path traversal
- **WHEN** a peer offers `../../evil.sh`
- **THEN** the offer is rejected as in `file-transfer`, and no zip can hold that name

### Requirement: Name of a zip
When all names of a zip begin with the same folder, the zip SHALL be named after it, for example `photos.zip`. Otherwise it SHALL be named `Drop-<year>-<month>-<day>-<hour><minute>.zip` with the time of the pull in the time zone of the browser.

#### Scenario: One folder
- **WHEN** `photos/a.jpg` and `photos/trip/b.jpg` are downloaded together
- **THEN** the zip is named `photos.zip` and holds both files under `photos/`

#### Scenario: Loose files
- **WHEN** `a.jpg` and `notes.txt` are downloaded together on 25 December 2026 at 15:30
- **THEN** the zip is named `Drop-2026-12-25-1530.zip`

### Requirement: Offers of chosen files
The engine SHALL offer a file under its name, or under its path when it came with a folder, with the modification time that the browser states. It SHALL read only the first 65,536 bytes before the offer. Offers SHALL follow the order in which the files were added.

#### Scenario: Folder chosen
- **WHEN** a user chooses the folder `photos` with `a.jpg` and `trip/b.jpg`
- **THEN** `photos/a.jpg` and `photos/trip/b.jpg` are offered

#### Scenario: Large file
- **WHEN** a user adds a file of 10 GiB
- **THEN** it is offered without reading more than its first 65,536 bytes

### Requirement: Folders are read once
A browser SHALL offer the files a folder holds when it is added, and SHALL NOT watch it. It SHALL skip entries whose name begins with a dot, with everything below them, but not the added folder itself. An entry that cannot be read SHALL be reported and SHALL NOT keep the others from being offered.

#### Scenario: New file in the folder
- **WHEN** a file is copied into the folder after it was added
- **THEN** it is not offered

#### Scenario: Unreadable entry in a dropped folder
- **WHEN** a dropped folder holds ten files and the browser cannot open one of them
- **THEN** nine files are offered and one problem is reported

### Requirement: Memory while sending
The engine SHALL read a file in pieces while it sends, and SHALL hold at most 4 MiB of file content in memory, whatever the size of the file and the speed of the link.

#### Scenario: Large file over a slow link
- **WHEN** a browser sends a file of 10 GiB over a slow link
- **THEN** at most 4 MiB of it are read ahead of what the link has taken

### Requirement: Chosen file changed
When a chosen file ends early, or the browser refuses to read it because it changed or is gone, the engine SHALL send `fail` with reason `changed` and then `withdraw`. It SHALL keep the item in the own list as `failed` with reason `changed` and SHALL NOT offer it again, because only the user can choose the file again. Any other read error SHALL be `fail` with reason `read`.

#### Scenario: File edited after it was added
- **WHEN** a user adds a file, edits it, and the peer pulls it
- **THEN** the peer gets `fail` with reason `changed` and `withdraw`, and the own list shows the item as failed with reason `changed`

#### Scenario: Peer returns
- **WHEN** another peer connects later
- **THEN** the changed file is not offered to it

### Requirement: Return to the page
When the page becomes visible, is resumed, or the browser reports that it is online, the engine SHALL check at once, without waiting for a timer: it SHALL send `ping` and treat the signaling connection as lost after 5 seconds without an answer, and SHALL measure how long the link was `disconnected` by the time that really passed.

#### Scenario: Phone unlocked after 2 minutes
- **WHEN** a phone is unlocked after 2 minutes and both connections are dead
- **THEN** the engine begins to connect again within 6 seconds, a file that the page was sending to a native client continues, and an interrupted download waits for the user

#### Scenario: Phone unlocked after 12 minutes
- **WHEN** a guest loses its link, its phone is locked a few seconds later, and is unlocked after 12 minutes
- **THEN** the guest sends `join` again, and its session does not end before it got an answer

#### Scenario: Short look at another app
- **WHEN** the user returns after 3 seconds and both connections still work
- **THEN** nothing is interrupted

### Requirement: Screen stays on during transfers
While a transfer runs or waits and the page is visible, the engine SHALL ask the browser to keep the screen on, and SHALL ask again when the page becomes visible again. It SHALL end this when no transfer is left. A refusal SHALL change nothing else.

#### Scenario: Transfer on a phone
- **WHEN** a transfer of 10 minutes runs on a phone whose screen turns off after 30 seconds
- **THEN** the screen stays on until the transfer has ended

### Requirement: Notification at the end of transfers
When all transfers have ended while the page is hidden, the browser client SHALL show one system notification through the registration of the service worker, if the user allowed notifications. The engine SHALL provide the event and the function to show it, and the interface the words.

#### Scenario: Transfer ends in another tab
- **WHEN** 20 files finish while the user is in another tab and notifications are allowed
- **THEN** one notification appears

#### Scenario: Page visible
- **WHEN** the files finish while the page is visible
- **THEN** no notification appears

### Requirement: Page closed
When the page is closed or reloaded, the engine SHALL close its link and its signaling connection without `bye` and without `leave`, because it cannot tell a reload from the end of the visit. The peer then waits for its return under the rules of `peer-link`.

#### Scenario: Reload of a host
- **WHEN** a host page is reloaded during a session
- **THEN** the guest reports that it is reconnecting and its session does not end

### Requirement: Differences from native clients
The browser client SHALL meet all requirements of `file-transfer` except those stated for native clients and where this capability says otherwise. A single file SHALL get the time of its download instead of the `mtime` of its offer. The browser client SHALL NOT look for received files in the download folder of the user, and SHALL leave free names there to the browser.

#### Scenario: Old photo
- **WHEN** a single photo with an `mtime` in 2019 is received
- **THEN** the downloaded file has the time of the download, while the same photo inside a zip has its time of 2019

#### Scenario: File downloaded last week
- **WHEN** a peer offers a file that the user downloaded a week ago in an earlier session
- **THEN** it is shown as a new offer
