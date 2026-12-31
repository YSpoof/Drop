# cli-inbox Specification

## Purpose

The interactive transfer screen of a session: shows what the peer offers, what is being downloaded and what is being sent, and lets the user download, remove, cancel, add and search with the keyboard.

## Requirements

### Requirement: Three lists
The transfer screen SHALL hold three lists: `Para baixar` with offers not downloaded yet, `Downloads` with received texts and downloads that are waiting, running or ended, and `Envios` with everything this device offers. Each item SHALL be in exactly one list. Tab and Shift+Tab SHALL move the focus between the lists.

#### Scenario: Offer becomes a download
- **WHEN** the user downloads an offer
- **THEN** it leaves `Para baixar` and appears in `Downloads`

#### Scenario: Focus
- **WHEN** `Para baixar` has the focus and the user presses Tab
- **THEN** `Downloads` has the focus and the arrow keys move its cursor

### Requirement: Header
The header SHALL show the connection state, the peer's name once known, and the code while this device hosts. When both devices are on the same network it SHALL show `LAN`. The states connecting, connected, reconnecting and ended SHALL differ in text, not only in color.

#### Scenario: Same network
- **WHEN** the pairing reports the same network
- **THEN** the header shows `LAN`

#### Scenario: Guest
- **WHEN** this device joined by a code
- **THEN** the header shows no code and the keys `c` and `C` do nothing on the lists

### Requirement: Offers as a folder tree
`Para baixar` SHALL show the offers as folders and files built from their relative paths, one level at a time: folders first, then files, each sorted by name, with sizes. Below the first level, the first row SHALL be `..`. Enter SHALL open a folder or `..`, Esc SHALL go one level up. Enter on a file SHALL do nothing.

#### Scenario: Nested offers
- **WHEN** the peer offers `photos/a.jpg` and `photos/trip/b.jpg`
- **THEN** the first level shows only the folder `photos`, and opening it shows `..`, the folder `trip` and the file `a.jpg`

#### Scenario: Folder becomes empty
- **WHEN** the user is inside `photos` and its last offer is withdrawn by the peer
- **THEN** the list shows the nearest level that still has offers

### Requirement: Selection
In `Para baixar`, Space SHALL select or clear the row under the cursor and `a` SHALL select or clear all rows of the level. Selecting a folder SHALL select every offer below it. Rows SHALL show `[ ]`, `[x]`, or `[-]` for a folder with only some offers selected. `..` SHALL NOT be selectable.

#### Scenario: Partly selected folder
- **WHEN** `photos` holds 3 offers and the user selects 1 of them
- **THEN** the row of `photos` shows `[-]`

#### Scenario: Offer added to a selected folder
- **WHEN** `photos` is selected and the peer offers another file in it
- **THEN** the new offer is not selected and the row shows `[-]`

### Requirement: Download and remove offers
In `Para baixar`, `d` SHALL download and `r` SHALL remove the selected offers, or the row under the cursor when nothing is selected. On a folder both SHALL apply to every offer below it. Nothing SHALL be downloaded in interactive mode without `d`, except an interrupted download that continues after a reconnection.

#### Scenario: Download a folder
- **WHEN** the cursor is on `photos` with 3 offers below it, nothing is selected, and the user presses `d`
- **THEN** the 3 files are downloaded and keep their relative paths in the download folder

#### Scenario: Remove
- **WHEN** the user presses `r` on an offer
- **THEN** it leaves the list, is not downloaded, and does not come back when the connection is lost and restored

#### Scenario: Nothing to act on
- **WHEN** the list is empty and the user presses `d`
- **THEN** the status line says that nothing is selected

### Requirement: Search
`f` SHALL open a search over `Para baixar` that matches any part of a name or path without regard to case, in the current level and below. While it is open, every printable key SHALL be part of the query. The arrow keys SHALL move through the results, Enter SHALL close the search with the cursor on the result, and Esc SHALL close it with the cursor where it was.

#### Scenario: Match in a subfolder
- **WHEN** the peer offers `iso/Ubuntu.iso` and the user searches `ubuntu` at the first level
- **THEN** the result shows the file with its path, and Enter opens `iso` with the cursor on it

#### Scenario: Action letters
- **WHEN** the search is open and the user types `q d`
- **THEN** the query is `q d`, nothing is downloaded and the session continues

### Requirement: Downloads list
`Downloads` SHALL show every download with its state: waiting, running, done, or failed with the reason. Running downloads SHALL come first, then waiting ones, then ended ones with the newest first. A download that continues after a reconnection SHALL keep its row. `d` on a failed download SHALL request it again while the peer still offers it.

#### Scenario: Several downloads requested
- **WHEN** the user downloads 5 files and the first one is running
- **THEN** the other 4 are listed as waiting

#### Scenario: Try again
- **WHEN** a download failed because the disk was full, the user freed space and presses `d` on it
- **THEN** the same row shows it as waiting or running

#### Scenario: Saved under another name
- **WHEN** a download ends and its name was already taken in the download folder
- **THEN** the row shows the name it was saved as

### Requirement: Interrupted downloads
A running or waiting download SHALL keep its row in `Downloads` when the connection is lost, and SHALL say that it waits for the sender to come back. It SHALL count as waiting for the order of the list, for `x` and for the confirmation of `q`. It SHALL continue when the peer offers the file again.

#### Scenario: Connection lost
- **WHEN** the connection is lost at 40% of a download
- **THEN** its row shows 40% and that it waits for the sender, without a speed or a remaining time

#### Scenario: Sender returns
- **WHEN** the peer returns and offers the file again
- **THEN** the same row shows the download as waiting or running, also when the sender was restarted

### Requirement: Download no longer offered
When the peer withdraws the file of a running, waiting or interrupted download, or returns after a loss without offering it, the row in `Downloads` SHALL stay and show it as failed because the peer no longer offers it. `d` on it SHALL say the same and request nothing. Finished downloads SHALL NOT change.

#### Scenario: Not offered after the return
- **WHEN** the peer returns after a loss and has removed the interrupted file from its list
- **THEN** the row shows that the peer no longer offers the file

#### Scenario: Only offered
- **WHEN** the peer withdraws a file that the user did not download
- **THEN** it leaves `Para baixar` and no row appears in `Downloads`

### Requirement: Download in use by another Drop
When another Drop program on this computer is already receiving the same file into the same download folder, the download SHALL NOT start. Its row in `Downloads` SHALL say that the file is in use by another Drop, and `d` SHALL try it again. Other downloads SHALL continue. Quick mode SHALL print it as a failed download.

#### Scenario: Desktop app is receiving the file
- **WHEN** the desktop app receives `big.iso` into the shared download folder and the user downloads the same offer in the CLI
- **THEN** the row says that the file is in use by another Drop, and the file the desktop app is receiving is not damaged

#### Scenario: Try again
- **WHEN** the desktop app stopped its download and the user presses `d` on the row
- **THEN** the download starts

### Requirement: Sent items list
`Envios` SHALL show every item this device offers, from the command line or added later, as a folder tree like `Para baixar`. A file SHALL show whether it is offered and not downloaded, waiting, running, delivered, declined or failed. A folder SHALL show how many of its files were delivered out of the total.

#### Scenario: Peer has not downloaded yet
- **WHEN** a file is offered and the peer did not download it
- **THEN** its row says that it waits for the peer

#### Scenario: Folder count
- **WHEN** 12 of 340 files of `photos` were delivered
- **THEN** the row of `photos` shows `12/340`

### Requirement: Declined items
When the peer removes an offered item without downloading it, its row in `Envios` SHALL show that it was declined and SHALL stay until the user removes it. A declined file SHALL NOT count as delivered in its folder, and SHALL NOT count as waiting when the user leaves.

#### Scenario: Peer declines a file
- **WHEN** the peer removes `a.jpg` from its offers
- **THEN** the row of `a.jpg` says that the peer declined it, and other items are not affected

#### Scenario: Offer it again
- **WHEN** the user removes the declined file from `Envios` and adds it again with `e`
- **THEN** the peer is offered it as a new item

### Requirement: Progress of a running transfer
A running transfer SHALL show its percentage in every terminal width, and, as far as the width allows, a bar, the bytes done and in total, the speed, and the remaining time. Speed SHALL be averaged so that it does not jump at each update. The remaining time SHALL be shown only when a speed is known.

#### Scenario: Running download
- **WHEN** a download of 100 MiB is at 50 MiB with a speed of 10 MiB/s
- **THEN** the row shows 50%, both sizes, the speed and 5 seconds remaining

#### Scenario: Stalled transfer
- **WHEN** no byte arrives for 5 seconds
- **THEN** the row shows no remaining time

### Requirement: Cancel a download
In `Downloads`, `x` SHALL cancel the running or waiting download under the cursor. Its offer SHALL return to `Para baixar`, so that it can be downloaded again. Other downloads SHALL continue. `x` on an ended download SHALL do nothing.

#### Scenario: Running download
- **WHEN** a download is at 40% and the user presses `x` on it
- **THEN** it stops, the file is offered in `Para baixar` again, and the next waiting download starts

#### Scenario: Waiting download
- **WHEN** the user presses `x` on a waiting download
- **THEN** it returns to `Para baixar` without having started

#### Scenario: Download again
- **WHEN** the user cancels a download at 40% and downloads the same offer again
- **THEN** it continues from the bytes already received

### Requirement: Remove sent items
In `Envios`, `x` or `r` SHALL take back the row under the cursor, also while it is being sent: the peer SHALL no longer be able to download it. On a folder it SHALL apply to every file below it, and removing an added folder SHALL also stop watching it. Files the peer already has SHALL NOT be affected.

#### Scenario: File being sent
- **WHEN** a file is being sent and the user presses `x` on it
- **THEN** sending stops and the row leaves the list

#### Scenario: Watched folder
- **WHEN** the user removes the watched folder `photos` and then creates `photos/c.jpg`
- **THEN** `c.jpg` is not offered

### Requirement: Add files and folders
`e` SHALL open a field to type the path of a file or folder to send, during the whole session. Tab SHALL complete the path from the file system. A leading `~` SHALL mean the home folder, and quotes around the path SHALL be removed. Enter SHALL offer the item and close the field, Esc SHALL close it. A folder SHALL be sent and watched as one given on the command line.

#### Scenario: Add a file
- **WHEN** the user presses `e`, types the path of an existing file and presses Enter
- **THEN** the file appears in `Envios` and the peer is offered it

#### Scenario: Folder cannot be watched completely
- **WHEN** the system refuses to watch a subfolder of an added folder
- **THEN** its existing files are offered and the status line names the subfolder that is not watched

#### Scenario: File cannot be read
- **WHEN** a file of an added folder cannot be read
- **THEN** it is not offered, the status line names it, and the other files are offered

#### Scenario: Path not found
- **WHEN** the user enters a path that does not exist
- **THEN** the field stays open with the typed path and an error

#### Scenario: Completion
- **WHEN** the user typed `/home/ana/Doc` and `/home/ana/Documentos` is the only match
- **THEN** Tab completes the path to that folder

### Requirement: Received text
A text from the peer SHALL appear in `Downloads` as soon as it arrives, marked as text with its first line, and the status line SHALL announce it. Enter SHALL open it in a view that shows all of it, wrapped to the width and scrollable. `c` in the view SHALL copy the text exactly as received. Esc SHALL close the view.

#### Scenario: Read and copy
- **WHEN** the peer sends a text and the user presses Enter on its row in `Downloads` and then `c`
- **THEN** the text is shown and the clipboard holds it unchanged

#### Scenario: Not saved as a file
- **WHEN** the user opens a received text
- **THEN** no file is written to the download folder

### Requirement: Copy keys on the transfer screen
While this device hosts, `c` SHALL copy the code and `C` the share link from any of the three lists. The status line SHALL say whether it worked.

#### Scenario: Copy during a session
- **WHEN** the host presses `c` with the focus on `Downloads`
- **THEN** the clipboard holds the code and the status line confirms it

### Requirement: Layout fits the terminal
The screen SHALL fit the terminal at every size from 40 columns by 12 rows, and adapt when it is resized. The list with the focus SHALL get the most rows. Lists SHALL scroll, keep the cursor visible, and show the position when not all rows fit. Long names SHALL be shortened with `…`. Below that size a message SHALL ask for a larger terminal, and transfers SHALL continue.

#### Scenario: Many offers
- **WHEN** the peer offers 500 files and the terminal has 24 rows
- **THEN** the header, the key hints and the headings of all three lists stay visible and the list scrolls

#### Scenario: Small terminal
- **WHEN** the terminal is resized to 30 columns during a download
- **THEN** the message is shown, the download continues, and the lists return when the terminal grows

### Requirement: Key hints
The last rows of the screen SHALL show the keys that work in the focused list, the search, the path field or the text view. Hints SHALL wrap on narrow terminals instead of being cut.

#### Scenario: Hints follow the focus
- **WHEN** the focus moves from `Para baixar` to `Downloads`
- **THEN** the hints show the key to cancel and no longer show the key to select

### Requirement: Empty lists
A list with no rows SHALL say so in one line. `Para baixar` SHALL say that it waits for the peer, and `Envios` SHALL name the key that adds an item.

#### Scenario: Nothing sent yet
- **WHEN** the user sent nothing in this session
- **THEN** `Envios` shows a line that mentions `e`

### Requirement: Stays responsive
The screen SHALL react to a key within 100 milliseconds while transfers run at full speed and with 10,000 items in the lists.

#### Scenario: Large folder
- **WHEN** the peer offers 10,000 files and one of them is being downloaded
- **THEN** moving the cursor is shown within 100 milliseconds
