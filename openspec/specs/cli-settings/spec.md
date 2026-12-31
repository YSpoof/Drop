# cli-settings Specification

## Purpose

Keeps the user's settings, the device identity and the transfer totals in one file shared by the CLI and the desktop app, and lets the user change them in the terminal.

## Requirements

### Requirement: Configuration file
Settings SHALL be kept in one JSON file shared with the desktop app: `Drop/config.json` in `$XDG_CONFIG_HOME` or `~/.config` on Linux, and `%LocalAppData%\Drop\config.json` on Windows. It SHALL hold `deviceId`, `deviceName`, `downloadDir` and `transferStats`, and under the key `cli` the values that belong to the CLI alone: `visitCount` and `donationReminderAnchor`. The CLI SHALL NOT read `~/.dropConfig`.

#### Scenario: First start on Linux
- **WHEN** the CLI starts a session for the first time and `XDG_CONFIG_HOME` is unset
- **THEN** `~/.config/Drop/config.json` exists afterwards and holds a `deviceId`

#### Scenario: Windows
- **WHEN** the CLI starts a session for the first time on Windows
- **THEN** the file is in `%LocalAppData%\Drop` and nothing is written to `%AppData%`

#### Scenario: v1 file present
- **WHEN** `~/.dropConfig` holds a device name and `config.json` does not exist
- **THEN** the CLI starts with default settings and leaves `~/.dropConfig` unchanged

### Requirement: Safe writes
A write SHALL replace the file in one step, so that a crash or power loss leaves either the old or the new content. Fields the CLI does not know SHALL be kept. Before changing a value the CLI SHALL read the file again, so that values saved meanwhile by another Drop process are kept.

#### Scenario: Change made by the desktop app
- **WHEN** the desktop app saves a new download folder while the CLI is running, and the CLI then counts a transfer
- **THEN** the file holds the new folder and the new totals

#### Scenario: Values of the desktop app
- **WHEN** the file holds a key `desktop` and the CLI saves a setting
- **THEN** the content of `desktop` is unchanged

#### Scenario: Unknown field
- **WHEN** the file holds a field written by a newer version and the CLI saves a setting
- **THEN** the field is still in the file

### Requirement: Damaged file
When the file exists and is not valid, the CLI SHALL start with default settings and copy the file to `config.json.bak` before its first write. A missing file SHALL NOT create a copy.

#### Scenario: Invalid JSON
- **WHEN** `config.json` holds invalid JSON and the CLI starts a session
- **THEN** `config.json.bak` holds the original content and `config.json` is valid

### Requirement: Configuration cannot be written
When the file cannot be read or written, the CLI SHALL still pair and transfer, with default or last known settings and a device identifier for this run. Saving in the settings screen SHALL show the error.

#### Scenario: Read-only directory
- **WHEN** the configuration directory is read-only and the user runs `drop --quick --host ./a.txt`
- **THEN** the file is sent and the exit code is 0

### Requirement: Device identifier
The first program that needs it SHALL create `deviceId` at random with 128 bits, and it SHALL then stay the same. A stored value that is empty or not made of 1 to 64 characters from `A-Z a-z 0-9 _ -` SHALL be replaced by a new one.

#### Scenario: Second start
- **WHEN** the CLI starts twice
- **THEN** both sessions report the same device identifier

#### Scenario: Edited by hand
- **WHEN** `deviceId` holds a space
- **THEN** the CLI creates a new identifier and the server accepts the connection

### Requirement: Device name
The name shown to the peer SHALL be `deviceName`, or the computer's name when it is empty, or `Drop` when that cannot be read. The settings screen SHALL limit it to 40 characters. No flag SHALL set it.

#### Scenario: No name set
- **WHEN** `deviceName` is empty on a computer named `notebook-ana`
- **THEN** the peer sees `notebook-ana`

### Requirement: Download folder
Received files SHALL be saved in the folder given by `--out`, else in `downloadDir`, both used as given, else in the default download folder. `--out` SHALL apply to this run only and SHALL NOT be saved. A missing folder SHALL be created. When it cannot be created or written, the CLI SHALL say so before it connects.

#### Scenario: Order
- **WHEN** `downloadDir` is `/home/ana/Drop` and the user runs `drop --quick --code 4821 --out /tmp/x`
- **THEN** files are saved in `/tmp/x` and `downloadDir` is unchanged

#### Scenario: Nothing set
- **WHEN** `downloadDir` is empty and `--out` is absent
- **THEN** files are saved in the Downloads folder of the system, whatever the current folder is, and `downloadDir` stays empty

#### Scenario: Folder not writable
- **WHEN** the user runs quick mode with `--out /root/x` without permission
- **THEN** the CLI prints an error that names the folder and exits with code 1 without connecting

### Requirement: Default download folder
With no `--out` and an empty `downloadDir`, received files SHALL be saved in the Downloads folder of the system. On Linux it SHALL be `XDG_DOWNLOAD_DIR` from the environment, else from `user-dirs.dirs` in the configuration directory, else `~/Downloads`. A value that is not an absolute path, or that is the home folder itself, SHALL be skipped. On Windows it SHALL be the known folder Downloads, also when the user moved it.

#### Scenario: Linux in Portuguese
- **WHEN** `user-dirs.dirs` holds `XDG_DOWNLOAD_DIR="$HOME/Transferências"` and the environment does not set the variable
- **THEN** files are saved in `Transferências` in the home folder

#### Scenario: Linux without desktop folders
- **WHEN** neither the variable nor the file exists and `~/Downloads` is missing
- **THEN** `~/Downloads` is created and files are saved in it

#### Scenario: Moved on Windows
- **WHEN** the user moved the Downloads folder to `D:\Baixados`
- **THEN** files are saved in `D:\Baixados`

### Requirement: Settings screen
`Configurações` SHALL show `Nome de exibição`, `Pasta para downloads`, the PIX key with a key to copy it, the transfer totals with an option to reset them, and `Salvar`. `Salvar` SHALL store name and folder and return to the menu. Esc SHALL return without storing them. An empty name field SHALL say that the computer's name is used, and an empty folder field that the Downloads folder is used.

#### Scenario: Save
- **WHEN** the user changes the name and activates `Salvar`
- **THEN** the menu is shown and the next session uses the new name

#### Scenario: Leave without saving
- **WHEN** the user changes the name and presses Esc
- **THEN** the stored name is unchanged

### Requirement: Folder field validation
The folder field SHALL complete paths with Tab as the path field of the transfer screen does. `Salvar` SHALL accept an empty value or an existing folder, and store it as an absolute path. Anything else SHALL keep the screen open with an error at the field.

#### Scenario: Path of a file
- **WHEN** the user types the path of a file and activates `Salvar`
- **THEN** the error says that it is not a folder and nothing is stored

#### Scenario: Relative path
- **WHEN** the user types `downloads` in the folder `/home/ana` and that folder exists
- **THEN** `downloadDir` is stored as `/home/ana/downloads`

### Requirement: Transfer totals
The CLI SHALL add every completed file to persistent totals: files and bytes sent, files and bytes received. Failed and cancelled transfers and texts SHALL NOT count. The totals SHALL include every transfer completed before the program ended normally.

#### Scenario: Completed download
- **WHEN** a file of 10 MiB is received and the CLI is started again
- **THEN** the received totals in `Configurações` have grown by 1 file and 10 MiB

#### Scenario: Cancelled download
- **WHEN** a download is cancelled at 90%
- **THEN** the totals do not change

### Requirement: Reset totals
The reset option SHALL ask for a second Enter before it sets all four totals to zero. Esc or moving to another field SHALL drop the request.

#### Scenario: Confirmed
- **WHEN** the user presses Enter twice on the reset option
- **THEN** all four totals are zero and the screen says so

#### Scenario: Dropped
- **WHEN** the user presses Enter once and then Esc
- **THEN** the totals are unchanged and the settings screen stays open
