# desktop-files Specification

## Purpose

Defines how files enter and leave the desktop app: native dialogs, dropped files and folders, watched folders, the download folder, and finding received files in the file manager.

## Requirements

### Requirement: Choosing files
`pickFiles` SHALL open the file dialog of the system, in which several files can be chosen. Each chosen file SHALL be added as an item of its own and appear through `ownItem`. Closing the dialog without a choice SHALL change nothing and show no error.

#### Scenario: Three files
- **WHEN** the user chooses three files in the dialog
- **THEN** three items appear in `Enviando`

#### Scenario: Names with special characters
- **WHEN** the user chooses `a+b %20 ç.txt`
- **THEN** the item has exactly this name and the content of this file

#### Scenario: Cancelled
- **WHEN** the user closes the dialog
- **THEN** the lists are unchanged

### Requirement: Choosing a folder
`pickFolder` SHALL open the folder dialog of the system. The chosen folder SHALL be added as `file-transfer` defines it for native clients: every file in it is offered, and the folder is watched.

#### Scenario: Folder with subfolders
- **WHEN** the user chooses `/home/ana/fotos` with `a.jpg` and `viagem/b.jpg`
- **THEN** the items `fotos/a.jpg` and `fotos/viagem/b.jpg` appear

### Requirement: Dialogs
A dialog SHALL be in front of the application window where the system allows it to belong to that window. Only one dialog SHALL be open at a time. The page SHALL stay usable while it is open. An open dialog SHALL be closed when the app ends.

#### Scenario: Window closed with an open dialog
- **WHEN** the user closes the application window while a file dialog is open
- **THEN** the dialog closes and the app exits

#### Scenario: Linux without a desktop portal
- **WHEN** no portal is running and `zenity` is installed
- **THEN** its dialog opens instead

#### Scenario: No dialog possible
- **WHEN** neither a portal nor one of the fallback programs exists
- **THEN** the answer is `commandFailed` with reason `system`, and the page says that files can be dropped into the window

### Requirement: Dropped files and folders
Files and folders that the user drops into the application window, on the screens where `web-ui` accepts them, SHALL be added by their path on the disk, without a copy. Each dropped file and each dropped folder SHALL be added as if it had been chosen in a dialog.

#### Scenario: Two files and a folder
- **WHEN** the user drops two files and one folder
- **THEN** the two files and the files of the folder appear, and the folder is watched

#### Scenario: Large file
- **WHEN** the user drops a file of 50 GiB
- **THEN** the item appears within 1 second and no copy of the file is made

### Requirement: Drop message
For a drop the page SHALL send `dropped {batch, count}` and keep the dropped objects until the app has answered with `dropResult {batch, refused}`. `batch` SHALL be a number that the page uses once, and `count` at most 500: a larger drop is several batches. `refused` SHALL list the positions, from 0, of the objects that were not added. The app SHALL read the path of each object from the browser, never from the page.

#### Scenario: All added
- **WHEN** the page sends `dropped` with `batch` 3 and `count` 2, and both objects have a path
- **THEN** `dropResult` arrives with `batch` 3 and an empty `refused`

#### Scenario: Object made by a script
- **WHEN** a script puts a `File` object that it made itself into a batch
- **THEN** its position is in `refused` and nothing is added for it

### Requirement: Drop without a path
A dropped object for which the browser reports no path, or a path that leads to nothing, SHALL NOT be added. The page SHALL name it and point to `Escolher arquivos` and `Escolher pasta`. Its content SHALL NOT be sent through the local server. The other objects of the same drop SHALL be added.

#### Scenario: File from an archive program
- **WHEN** the user drops one normal file and one object without a path
- **THEN** the normal file is added, and a message names the other one and the buttons

#### Scenario: Reload during a drop
- **WHEN** the page is reloaded before all paths were read
- **THEN** the objects whose path was read are added, and the others are not

### Requirement: Pasted files
Files that the user pastes into the page SHALL be treated as dropped files. A pasted picture that is not a file on the disk SHALL be refused with the same message.

#### Scenario: Screenshot in the clipboard
- **WHEN** the user pastes a screenshot that was never saved
- **THEN** nothing is added and the message says that it has to be saved as a file first

### Requirement: Paths given at the start
Every argument of the app SHALL be a path, except `--version`. Each existing file or folder SHALL be added when the page is shown for the first time. For a path that does not exist or cannot be read the page SHALL show a message once it is loaded, and the app SHALL start all the same. The app SHALL NOT start a session by itself.

#### Scenario: Opened with a folder
- **WHEN** the user opens the folder `fotos` with Drop in the file manager
- **THEN** the start page appears, and the files of `fotos` are in the list to send

#### Scenario: Missing path
- **WHEN** the app is started with `/tmp/x.txt`, which does not exist
- **THEN** the window opens and a message names the path

### Requirement: Added folders
For each added folder the app SHALL send `desktopFolder {addedId, name, removed}`: when it was added, and with `removed` true when the user removed it. The page SHALL show the folder with the mark `Acompanhando`, also when it holds no file. Removing the folder in the page SHALL send `remove` with its `addedId` in `ids`.

#### Scenario: Empty folder
- **WHEN** the user adds an empty folder and later copies a file into it
- **THEN** the folder is shown at once with the mark, and the file appears in it within 4 seconds after the copy ended

#### Scenario: Folder that cannot be watched
- **WHEN** the system refuses to watch a folder
- **THEN** its existing files are offered, the mark stays, and a new file in it is offered within 4 seconds after it was written

#### Scenario: Folder removed
- **WHEN** the user removes the folder
- **THEN** its items that were not delivered disappear, and later files in it are not offered

### Requirement: Received files are saved at once
A received file SHALL be stored in the download folder under its final name when it is complete, as `file-transfer` defines it for native clients. Folders SHALL arrive as folders. The page SHALL show no action to save, no zip and no limit of the browser storage.

#### Scenario: Folder received
- **WHEN** a phone sends the files `fotos/a.jpg` and `fotos/viagem/b.jpg` and both are downloaded
- **THEN** the download folder holds the folder `fotos` with both files, and no zip

### Requirement: Download continues after a restart
A download that did not end before the app was closed SHALL continue from the stored bytes when the app runs again, the same device offers the same file, and it is downloaded by the user or automatically. The page SHALL show the stored part of such an offer. The lists themselves SHALL start empty.

#### Scenario: Computer restarted
- **WHEN** the app was closed after 600 MiB of a 1 GiB file and the same sender offers it to the next session
- **THEN** the offer shows that 600 MiB are stored, and only the rest is transferred

### Requirement: Download folder
Received files SHALL be stored in the folder set as `downloadDir` in the configuration shared with the CLI, else in the Downloads folder of the system. `pickDownloadDir` SHALL open the folder dialog and store the choice. `resetDownloadDir` SHALL return to the Downloads folder of the system. Both SHALL be refused with reason `state` during a session.

#### Scenario: Shared with the CLI
- **WHEN** the user chooses `/dados/drop` in the desktop app and then runs the CLI without `--out`
- **THEN** the CLI stores its files in `/dados/drop`

#### Scenario: During a session
- **WHEN** a session runs and the page sends `pickDownloadDir`
- **THEN** the answer is `commandFailed` with reason `state`, and no dialog opens

### Requirement: Download folder that cannot be used
When the download folder cannot be created or written, `downloadDirOk` SHALL be false and the page SHALL say so with the path. `host` and `join`, and no other command, SHALL then be refused with reason `folder`. When the folder is lost during a session, downloads SHALL fail with reason `write`. The app SHALL NOT use another folder by itself. It SHALL check the folder again before each session.

#### Scenario: External disk is missing
- **WHEN** the download folder is on a disk that is not connected
- **THEN** the page names the folder, and a session starts only after the disk is back or another folder was chosen

#### Scenario: Files added before
- **WHEN** the download folder cannot be used and the user chooses two files to send
- **THEN** both appear in `Enviando`

### Requirement: Show in folder
Each finished received file SHALL have the action `Mostrar na pasta`. `showInFolder` SHALL open the file manager at the folder of the file, with the file selected when the file manager supports it. The app SHALL never open a received file itself.

#### Scenario: File selected
- **WHEN** the user activates the action on `fotos/a.jpg` on Windows
- **THEN** Explorer opens the folder `fotos` in the download folder with `a.jpg` selected

#### Scenario: File moved away
- **WHEN** the user deleted the file before
- **THEN** the page says that the file is not there any more

#### Scenario: Folder changed since
- **WHEN** the file was stored before the user chose another download folder
- **THEN** the folder that holds the file opens

### Requirement: Open the download folder
`openDownloads` SHALL open the download folder in the file manager. A folder that does not exist yet SHALL be created first.

#### Scenario: First use
- **WHEN** nothing was received yet and the user activates `Abrir pasta de downloads`
- **THEN** the file manager shows the empty folder

### Requirement: Statistics
The app SHALL add each file whose transfer to or from a peer was completed to the totals in the configuration shared with the CLI. It SHALL send `stats {uploadFiles, uploadBytes, downloadFiles, downloadBytes}` at most once per second after a change. `resetStats` SHALL set all four totals to zero. Texts SHALL NOT count, and neither SHALL files that a receiver already held, on either side.

#### Scenario: File received while the page reloads
- **WHEN** a file of 10 MiB is finished while no page is connected
- **THEN** the totals have grown by 1 file and 10 MiB

#### Scenario: Peer restarted
- **WHEN** a peer received three files, restarts, and confirms them again without a transfer
- **THEN** the totals of sent files do not grow a second time

#### Scenario: Reset
- **WHEN** the user resets the statistics
- **THEN** the statistics of the desktop app and of the CLI show zero
