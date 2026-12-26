# Spec Delta

## Purpose

Describes what is particular to a web browser as a Drop client. The browser engine follows `signaling`, `peer-link` and `file-transfer`. This capability adds how it keeps its identity across reloads, stores and resumes received files, hands them to the user, sends chosen files, and behaves in the background.

## ADDED Requirements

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
- **THEN** the peer reports the page as returned, and interrupted transfers continue in both directions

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
- **WHEN** a sending page is reloaded after the receiver stored 1 GiB of a file and the user adds the same file again
- **THEN** the receiver pulls it with the bytes it holds as `offset`

### Requirement: Public address in the hello
For each signaling connection the engine SHALL ask `https://api.ipify.org` for the public IPv4 address of the browser and send it as `publicIpv4` in `hello`. It SHALL wait at most 3 seconds for the answer and SHALL leave the field out when there is none. The address SHALL be sent to no one but the signaling server.

#### Scenario: Service blocked
- **WHEN** a content blocker rejects the request
- **THEN** `hello` is sent at once without `publicIpv4`

#### Scenario: Service silent
- **WHEN** the service does not answer
- **THEN** `hello` is sent 3 seconds after the request

### Requirement: Received files on disk
The engine SHALL write the content of a received file into the private storage of the site while it arrives, on every browser that offers one, and SHALL NOT collect it in memory. It SHALL count content as stored for `credit` only after the write. The service worker SHALL take no part in a transfer.

#### Scenario: Large file
- **WHEN** a browser receives a file of 4 GiB
- **THEN** the page holds at most 8 MiB of received content in memory at any time

#### Scenario: Service worker stopped
- **WHEN** the browser stops the service worker during a transfer
- **THEN** the transfer goes on

### Requirement: Durable bytes in a browser
For each unfinished file the engine SHALL keep a record with the content identity, the number of bytes flushed to storage and the CRC-32 of these bytes. It SHALL flush the data first and then write the record: every 64 MiB, when a transfer ends without completing, when the link is lost, and within 1 second after the page becomes hidden. Only the recorded number SHALL count as held durably. The size of the stored file SHALL NOT be used.

#### Scenario: Reload in the middle of a file
- **WHEN** a page is reloaded after 200 MiB of a file arrived and the peer offers the file again
- **THEN** the next pull of the file carries an `offset` of at least 134,217,728 and at most the bytes that arrived, and the finished file equals the source

#### Scenario: Tab crash
- **WHEN** the tab crashes during a transfer, and the same content is pulled later in a new tab
- **THEN** the pull carries the recorded number as `offset`

#### Scenario: Page hidden
- **WHEN** a phone is locked after 20 MiB arrived and the system then ends the tab
- **THEN** the next pull of the file carries an `offset` above 0

### Requirement: Unreadable record
When the record of a stored file is missing, cannot be read, or states more bytes than the file has, the engine SHALL treat the file as holding 0 bytes.

#### Scenario: Damaged record
- **WHEN** the browser was killed while the record was written and the record is not valid JSON
- **THEN** the file is offered with `held` 0 and pulled with `offset` 0

### Requirement: Resume point of a stored file
When the storage holds a file with the content of an item, the engine SHALL open it for itself alone before it sends the `pull`, and SHALL take the `offset` from the record it then reads, never from an earlier list. When it finds at the first frame that another tab has stored the same content in the meantime, it SHALL leave that file unchanged and store the item in a file of its own, from byte 0.

#### Scenario: File stored by another tab after this page started
- **WHEN** a page pulls a file with `offset` 0, and another tab stored 100 MiB of the same content after the page had read the storage
- **THEN** the page stores all bytes in a second file, that file equals the source, and the file of the other tab is unchanged

#### Scenario: More bytes than listed
- **WHEN** a page listed a file with 64 MiB and another tab has stored 128 MiB of it and stopped
- **THEN** the pull of the page carries `offset` 134217728

### Requirement: File in use by another tab
While a tab receives a file, no other tab SHALL write to its stored bytes. When the stored bytes are in use before a `pull` is sent, the engine SHALL try again for 10 seconds, because a browser can release them late after a crash, and SHALL then send `fail` with reason `inUse` instead of the `pull`. Other pulled items SHALL NOT wait for this. When the file is in use at the first frame, the engine SHALL send `fail` with reason `inUse` and the `stream` at once.

#### Scenario: Reload after a crash
- **WHEN** the storage is released 2 seconds after a crash and the item is pulled at once in the new page
- **THEN** the item is pulled after 2 seconds with the recorded bytes as `offset`

#### Scenario: Two tabs
- **WHEN** one tab receives a file, and a second tab that finds the stored file is told to pull the same content
- **THEN** the second tab sends no `pull` for it, the item fails there with reason `inUse` after 10 seconds, and the first tab is not affected

#### Scenario: Lock met at the first frame
- **WHEN** another tab begins to store the same content after this tab sent its `pull` and before its first frame arrived
- **THEN** the item fails at once with reason `inUse`, and the next pulled item is received without a pause

### Requirement: Space for a received file
Before it stores the first byte of a pull, the engine SHALL reserve the full size of the file in the storage. When the browser refuses this or a later write for lack of space, the item SHALL fail with reason `space` and keep its recorded bytes. The engine SHALL NOT refuse a file because of the browser's estimate of free space.

#### Scenario: File larger than the quota
- **WHEN** a file of 20 GB is pulled and the browser allows 10 GiB
- **THEN** the item fails with reason `space` before any of its content is stored, and the next pulled item is received

#### Scenario: Estimate too low
- **WHEN** the browser estimates 10 GiB of free space, allows more, and a file of 12 GiB is pulled
- **THEN** the file is received

### Requirement: Question for persistent storage
When the estimate of free space is lower than the bytes a pull still needs, the engine SHALL first ask the browser for persistent storage, once per page, and SHALL wait at most 60 seconds for the answer.

#### Scenario: Question of the browser not answered
- **WHEN** the browser asks the user about persistent storage and the user does nothing
- **THEN** the item is pulled after 60 seconds

### Requirement: Making room
When the browser refuses the space for a file, the engine SHALL remove copies that were saved more than 10 minutes ago, the oldest first and only as many as needed. When all of them together would not be enough, it SHALL remove none and the item SHALL fail with reason `space`.

#### Scenario: Several large files in a row
- **WHEN** the browser allows 10 GiB, two files of 4 GiB were received and saved 15 minutes ago, and a third one of 4 GiB is pulled
- **THEN** the copy of the first file is removed, that of the second one stays, and the third file is received

#### Scenario: Not enough in any case
- **WHEN** the browser allows 10 GiB, a file of 4 GiB was saved 15 minutes ago, and a file of 12 GiB is pulled
- **THEN** the item fails with reason `space` and the saved copy can still be saved again

### Requirement: Space of unfinished files
An unfinished file that is not being received SHALL occupy only its recorded bytes. After a crash this SHALL be restored when Drop is opened again.

#### Scenario: Stopped download
- **WHEN** the user stops a file of 9 GiB after 100 MiB
- **THEN** the storage of the site holds about 100 MiB for it and another file of 9 GiB can be received within a quota of 10 GiB

### Requirement: Removal of stored files
The engine SHALL delete the stored bytes of an item that is withdrawn, dismissed before it was saved, or failed with reason `size`. When a page starts and every 10 minutes, it SHALL delete copies saved more than 1 hour ago, and files not saved and not written for 7 days. It SHALL NOT delete what another tab is receiving or owns.

#### Scenario: Old copy
- **WHEN** Drop is opened 2 hours after a file was saved and its tab is closed
- **THEN** the stored copy is deleted

#### Scenario: Old unfinished file
- **WHEN** Drop is opened 8 days after a download was interrupted
- **THEN** its stored bytes and its record are deleted

#### Scenario: Finished but not saved
- **WHEN** a file was finished 3 hours ago and is not saved yet, because other files of the same pull are still running
- **THEN** its copy is kept

### Requirement: Owner of a finished file
A finished file SHALL belong to the page that finished it. While that page is open, no other tab SHALL list, confirm, reuse or remove the file. A page MAY take over a finished file of a page that is not open any more, and SHALL first record itself as the owner. A page SHALL count as open only when its lock cannot be taken within 1 second, because a browser can release the lock of a reloaded page late.

#### Scenario: Two tabs with the same content
- **WHEN** tab A finished a file and is open, and the same sender offers the same content to tab B
- **THEN** tab B shows a new offer, a pull stores a second file, and dismissing it in tab B does not touch the copy of tab A

#### Scenario: Two tabs opened after a crash
- **WHEN** a tab with one finished file that was not saved crashed, and two tabs are opened at the same time
- **THEN** exactly one of them lists the file

#### Scenario: Space needed in another tab
- **WHEN** tab B needs space and the only saved copies belong to the open tab A
- **THEN** no copy is removed and the item fails in tab B with reason `space`

### Requirement: Browser without private storage
When a page cannot write a test file into the private storage of the site at its start for any reason other than a lack of space, it SHALL keep received content in memory instead, with all other rules unchanged.

#### Scenario: Private window
- **WHEN** a private window without storage receives a file of 100 MiB, and the link is lost and returns in the middle
- **THEN** the download continues with the bytes in memory as `offset`, and the file is saved

#### Scenario: Reload in a private window
- **WHEN** the page is reloaded in the middle of a file
- **THEN** the file is offered with `held` 0

### Requirement: Limit of files in memory
A page that keeps files in memory SHALL hold at most 536,870,912 bytes (512 MiB) over all files. Before each pull it SHALL add up the bytes it holds, with every pulled file at its full size. When the new file does not fit, it SHALL remove saved copies, the oldest first and only as many as needed. When all of them together would not be enough, it SHALL remove none and SHALL send `fail` with reason `space` instead of the `pull`.

#### Scenario: File too large for memory
- **WHEN** a file of 600 MiB is pulled in a private window without storage
- **THEN** the item fails with reason `space` and no content is requested

#### Scenario: Two files at once
- **WHEN** two files of 300 MiB are pulled with one command
- **THEN** the first is received, and the second fails with reason `space` before any of its content is requested

### Requirement: Files the browser already holds
When an offer has the content identity of a finished file that is still stored and that the page owns or can take over, the engine SHALL reply `ack` without a pull, and SHALL report the item as `done` with a copy that can be saved. Before the reply it SHALL check that the copy still exists.

#### Scenario: Receiver reloaded
- **WHEN** a page received three of five files, is reloaded, and the peer offers all five again
- **THEN** three are shown as done without a transfer, and two are shown as offers or pulled

#### Scenario: Copy removed
- **WHEN** the copy of a finished file was removed after 1 hour and the peer offers the file again
- **THEN** it is shown as a new offer

### Requirement: Finished files that were never saved
A finished file that was never saved SHALL stay stored until it is saved or dismissed, for at most 7 days, also after a reload and after `clear`. When a page starts, the engine SHALL take over such files of pages that are not open and list them as items with state `done`. After `clear` it SHALL list those of this page in the same way. For `file-transfer` all of them SHALL count as finished in an earlier run.

#### Scenario: Tab closed by the system before saving
- **WHEN** an iPhone ends the tab after a file was finished and before the user saved it, and the user opens Drop again without a peer
- **THEN** the file is listed as done and can be saved

#### Scenario: Another tab is still receiving
- **WHEN** a tab has finished two of five files pulled together and the user opens a second tab
- **THEN** the second tab does not list the two files

#### Scenario: Lists cleared
- **WHEN** a session ended with one saved and one unsaved finished file, and the interface sends `clear`
- **THEN** only the unsaved file is listed, as done and with a copy that can be saved

### Requirement: Confirmation before saving
The engine SHALL send `ack` when a file is completely stored in the browser. It SHALL NOT wait until the file was saved, because the browser does not tell whether a download was accepted, blocked or cancelled.

#### Scenario: Download blocked
- **WHEN** the browser blocks the download of a finished file
- **THEN** the sender shows the file as delivered, and the receiver can save it again

### Requirement: Batches
The files of one `pull` command SHALL form one batch. Files pulled by automatic download SHALL form one batch until `offersEnd` has arrived and nothing was pulled or running for 1 second. A file that is pulled again on a new link of the same session SHALL stay in its batch. The files that were pulled before a session began and continue in it SHALL form one new batch.

#### Scenario: Folder pulled
- **WHEN** a user pulls a folder of 200 files with one command and 2 of them fail
- **THEN** the other 198 are saved as one zip after the last one has ended

#### Scenario: Automatic download of many small files
- **WHEN** automatic download is on and a peer offers 100 small files one after the other within 2 seconds
- **THEN** one zip is saved and not 100 files

#### Scenario: Link lost during a batch
- **WHEN** the link is lost after 50 of 200 files and returns
- **THEN** nothing is saved until the other 150 files have ended, and then one zip is saved

### Requirement: End of a batch
A batch SHALL end when none of its files is waiting, running or interrupted, and at the latest when the session ends or a link with another device opens. The engine SHALL then save the finished files of the batch without a further command, except where files leave only through a tap. It SHALL leave out files that were already saved with `save`.

#### Scenario: Session ends during a batch
- **WHEN** the session ends with outcome `lost` after 50 of 200 files pulled together were finished
- **THEN** the 50 files are saved as one zip

#### Scenario: One file saved earlier
- **WHEN** the user saves one of three files with `save` while the other two are running
- **THEN** the zip saved at the end holds only the other two

#### Scenario: All files saved earlier
- **WHEN** the user saved each finished file of a batch before the batch ended
- **THEN** nothing is saved at its end

### Requirement: Pace of automatic saves
The engine SHALL start the saves of ended batches one at a time, each at least 200 ms after the last save it started, also one by `save`, because a browser can drop downloads that start too fast without reporting it. Until its save starts, a file SHALL stay `ready`. `save` SHALL NOT be delayed and SHALL take its files out of the waiting saves. Dismissing a file SHALL drop it from the waiting saves without a download.

#### Scenario: Thirteen files finish together
- **WHEN** thirteen separately pulled files finish within one second
- **THEN** the browser receives thirteen downloads, and each file is reported `saved` only when its own download started

### Requirement: Waiting saves at the end of a session
When the session ends, the engine SHALL at once save all files that still wait for their automatic save as one save (one file as itself, several as one zip), before it carries out a `clear`. A reload or close of the page SHALL drop the waiting saves, and their files are listed as unsaved finished files at the next visit.

#### Scenario: Session ends while files wait
- **WHEN** five separately pulled files finish together and the session ends 100 ms later
- **THEN** the first file was saved by itself at once, the other four arrive as one zip at the end of the session, and all five are reported `saved`

#### Scenario: Page closed while files wait
- **WHEN** thirteen files finish together and the page is closed one second later
- **THEN** the files whose save had not started are listed as unsaved finished files at the next visit

### Requirement: Saving one file
A batch or `save` command with one file SHALL save that file as itself, under the last segment of its cleaned name. The page SHALL hand it to the browser as a download without reading its content.

#### Scenario: File from a folder
- **WHEN** a user pulls only `photos/2026/a.jpg`
- **THEN** the browser saves `a.jpg`

### Requirement: No peer content on the site
The engine SHALL hand a received file to the browser only as type `application/octet-stream`, and SHALL NOT open, render or run it under the address of Drop.

#### Scenario: HTML file with a script
- **WHEN** a peer sends `invoice.html` with a script and the user saves it
- **THEN** the browser downloads the file and the script does not run

### Requirement: Saving several files as a zip
Several files SHALL be saved as one zip without compression, put together from the stored files without copying their content. The zip SHALL state the CRC-32, size and modification time of each file, with the time in the time zone of the browser. It SHALL use the 64-bit form only for what needs it: a size or position of 4,294,967,295 bytes or more, or 65,535 files or more.

#### Scenario: Usual zip
- **WHEN** three files of together 100 MB are saved
- **THEN** the zip needs no 64-bit records and other programs unpack three files that equal their sources

#### Scenario: Large zip
- **WHEN** one file of 5 GiB and one after it are saved together
- **THEN** both are unpacked unchanged by a program that supports 64-bit zips

### Requirement: Names inside a zip
The entries of a zip SHALL have the cleaned names with their folders, in UTF-8 and marked as such. When a name is already used by another entry, compared without regard to case, or by a folder of another entry, the entry SHALL get the first free name of the form `name (n).ext`, as for files stored by name.

#### Scenario: Equal names
- **WHEN** `a.txt` and `A.txt` are saved together
- **THEN** the zip holds `a.txt` and `A (1).txt`

#### Scenario: Path traversal
- **WHEN** a peer offers `../../evil.sh`
- **THEN** the offer is rejected as in `file-transfer`, and no zip can hold that name

### Requirement: Name of a zip
When all names of a zip begin with the same folder, the zip SHALL be named after it, for example `photos.zip`. Otherwise it SHALL be named `Drop-<year>-<month>-<day>-<hour><minute>.zip` in the time of the browser.

#### Scenario: One folder
- **WHEN** `photos/a.jpg` and `photos/trip/b.jpg` are saved together
- **THEN** the zip is named `photos.zip` and holds both files under `photos/`

#### Scenario: Loose files
- **WHEN** `a.jpg` and `notes.txt` are saved together on 25 December 2026 at 15:30
- **THEN** the zip is named `Drop-2026-12-25-1530.zip`

### Requirement: Saving in an iOS home-screen app
In an app opened from the iOS home screen the engine SHALL save nothing by itself, because a download there leaves the user in a preview without a way back. It SHALL report `saveByTap`, and SHALL open the share sheet with the file or the zip when it receives `save`. A share sheet that the user closes SHALL leave the copy as it was.

#### Scenario: File finished
- **WHEN** a file is finished in a home-screen app
- **THEN** its copy is reported as ready, nothing is opened, and `save` opens the share sheet

#### Scenario: Share sheet closed
- **WHEN** the user closes the share sheet without a choice
- **THEN** the copy stays ready and `save` works again

### Requirement: Share sheet refused
When the browser cannot share the file or refuses to open the share sheet in an iOS home-screen app, the engine SHALL leave the copy as it was and answer the `save` with `commandFailed` and reason `share`. It SHALL NOT start a normal download instead.

#### Scenario: File that cannot be shared
- **WHEN** the browser states that it cannot share a finished zip and the interface sends `save`
- **THEN** the feed sends `commandFailed` with command `save` and reason `share`, the copy stays ready, and no download starts

### Requirement: Saving again
A copy SHALL stay stored for 1 hour after it was last handed to the browser, and `save` SHALL hand it over again during that time, unless its space was needed for another file.

#### Scenario: Download deleted by mistake
- **WHEN** a user deletes a saved file and asks to save it again after 30 minutes
- **THEN** the browser downloads it again without the peer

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
- **THEN** the engine begins to connect again within 6 seconds, and the interrupted transfer continues from the recorded bytes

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
The browser client SHALL meet all requirements of `file-transfer` except those stated for native clients. A single saved file SHALL get the time of its download instead of the `mtime` of its offer. The browser client SHALL NOT look for received files in the download folder of the user, and SHALL leave free names there to the browser.

#### Scenario: Old photo
- **WHEN** a single photo with an `mtime` in 2019 is received and saved
- **THEN** the saved file has the time of the download, while the same photo inside a zip has its time of 2019

#### Scenario: File saved last week
- **WHEN** a peer offers a file that the user received and saved a week ago
- **THEN** it is shown as a new offer
