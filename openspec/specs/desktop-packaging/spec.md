# desktop-packaging Specification

## Purpose

Defines what the user downloads and starts, how the app appears in the system, how it reports an error without a page, and what it tells about new releases and donations.

## Requirements

### Requirement: One file for each system
The app SHALL be published as `Drop-linux_x64` and `Drop-win_x64.exe`, each one executable file that needs no installation, no other file and no library beside those of the system. Both SHALL be built on Linux without a C compiler. They SHALL be separate from the executables of the CLI.

#### Scenario: Fresh computer
- **WHEN** a user downloads the file to a computer with Chrome, makes it executable on Linux, and starts it
- **THEN** the window of Drop opens

#### Scenario: Static file on Linux
- **WHEN** `Drop-linux_x64` is inspected
- **THEN** it is linked statically

### Requirement: Windows program
On Windows the app SHALL start without a console window. The file SHALL carry the icon of Drop, a description and a version. Paths longer than 260 characters and letters outside ASCII SHALL work, and dialogs SHALL be sharp on scaled displays.

#### Scenario: Started from the Explorer
- **WHEN** the user double-clicks `Drop-win_x64.exe`
- **THEN** only the window of Drop appears, and the file shows the icon of Drop

### Requirement: Version
`--version` SHALL print one line with the build identifier to stdout and exit with code 0, without a window and without writing a file. On Windows the line SHALL appear in the console from which the app was started, or in the file or pipe to which the output goes. The page SHALL show the same identifier in `Sobre`.

#### Scenario: Windows console
- **WHEN** the user runs `Drop-win_x64.exe --version` in PowerShell
- **THEN** the identifier appears in this console

#### Scenario: Print the version
- **WHEN** the user runs `Drop-linux_x64 --version` while Drop is running
- **THEN** the identifier is printed and the running window is not raised

### Requirement: Fatal errors
When the app cannot start or has to end because of an error, it SHALL show a native message in pt-BR that says what happened and what to do, write the same text to stderr, and exit with code 1. When no native message can be shown, the text on stderr SHALL be enough.

#### Scenario: Wrong server address
- **WHEN** `DROP_WS_URL` holds `ftp://x` and the app is started from the file manager
- **THEN** a message names the variable and the value, and the process ends

### Requirement: Log file
The app SHALL write a log to `desktop.log` in its data directory and keep the log of the run before. The log SHALL hold the versions of the app and the browser, starts, ends and errors. It SHALL NOT hold the secret, a ticket, a session code, a received text or the name of a transferred file.

#### Scenario: Window did not open
- **WHEN** a browser does not answer and the next one is used
- **THEN** the log names both browsers and the reason

### Requirement: Entry in the applications menu
On Linux the settings SHALL offer `Adicionar ao menu`. Only when the user activates it, the app SHALL write an entry and an icon for the current user. The entry SHALL start the executable from where it is and accept files. When the entry exists, the settings SHALL say so and offer to remove it with a control of its own, which deletes both files. On Windows the settings SHALL NOT offer it.

#### Scenario: Never asked
- **WHEN** the user starts and uses the app without touching this setting
- **THEN** no file is written outside the configuration, data and download folders

#### Scenario: Added
- **WHEN** the user activates `Adicionar ao menu`
- **THEN** Drop appears in the applications menu with its icon, and the file manager offers it for files

#### Scenario: Path with spaces
- **WHEN** the executable is in `/home/ana/Meus programas/`
- **THEN** the entry starts it

### Requirement: Menu entry and the window
The entry SHALL carry the name that the browser gives the app's window, so that the desktop shows the window under the name and icon of Drop. An entry of Drop with another name SHALL be written again at the start. Activating `Adicionar ao menu` again SHALL NOT remove the entry: the controls SHALL keep their places when the entry is added or removed, and the focus SHALL move to the text that says so, never to the control that removes.

#### Scenario: Window on Wayland
- **WHEN** the entry exists and the app's window is open in Chrome on Wayland
- **THEN** the panel shows the window with the name and the icon of Drop

#### Scenario: Second click
- **WHEN** the user activates `Adicionar ao menu` and then clicks the same place again
- **THEN** the entry is still there

### Requirement: Moved executable
When the entry in the menu exists and names another path than that of the running executable, the app SHALL correct it at start. When the user deleted the entry, the app SHALL NOT write it again.

#### Scenario: Moved
- **WHEN** the user moves the executable to another folder and starts it there
- **THEN** the entry in the menu starts it from the new folder

### Requirement: Update notice
When `clientVersion` of the signaling server is greater than the number built into the app, the page SHALL show that a new version exists, with a link to the file for this system on the public site. The notice SHALL NOT interrupt a session. The app SHALL NOT download or replace itself. When the server no longer supports the app, the page SHALL say so with the same link.

#### Scenario: New release
- **WHEN** the server announces `clientVersion` 4 and the app was built with 3 on Linux
- **THEN** the page shows the notice with the link `https://drop.lzart.com.br/downloads/Drop-linux_x64`

#### Scenario: Older server
- **WHEN** the server announces a smaller number
- **THEN** no notice is shown

### Requirement: No installation offers
The page in the desktop app SHALL show neither the dialog to install Drop nor a prompt of the browser to install the page. It SHALL register no service worker and accept no files shared by the system.

#### Scenario: Start page
- **WHEN** the start page is shown in the desktop app
- **THEN** it has no action to install Drop

### Requirement: Notice at the end of transfers
When all transfers have ended while the application window is not visible or not the active window, the app SHALL show the notification that the public page shows for a hidden page, and SHALL NOT ask for permission there. The setting for it SHALL be on there until the user turns it off. In the default browser the rules of the public page SHALL apply.

#### Scenario: Window minimized
- **WHEN** the window is minimized and the last download ends
- **THEN** a notification appears, although the user was never asked

#### Scenario: Window visible but not active
- **WHEN** the window is visible, another window is active and the last download ends
- **THEN** a notification appears

#### Scenario: Click
- **WHEN** the user clicks the notification
- **THEN** it disappears and the window of Drop is restored and raised

### Requirement: Donation reminder
The app SHALL count its starts that show a page, apart from those of the CLI. The reminder SHALL be due when the count is at least 25 above its value at the last closing, and SHALL stay due until it is closed. While it is due the app SHALL send `reminder {}`, and the page SHALL show it on the start page only. `closeReminder` SHALL end it. A second start that ends at once SHALL NOT count.

#### Scenario: Due
- **WHEN** the app is started for the 25th time
- **THEN** the start page shows the reminder

#### Scenario: Session from the 25th start
- **WHEN** the reminder becomes due and the page shows a running session after a reload
- **THEN** the reminder waits until the start page is shown

#### Scenario: Own count
- **WHEN** the CLI was started 24 times and the desktop app once
- **THEN** neither of them shows the reminder

### Requirement: Language
Every text of the app outside the page SHALL be in Brazilian Portuguese: titles of dialogs, error messages and the entry in the menu. They SHALL come from the catalog that all Drop clients share and SHALL use its words.

#### Scenario: Folder dialog
- **WHEN** the dialog for the download folder opens
- **THEN** its title is in Brazilian Portuguese
