# desktop-window Specification

## Purpose

Shows the desktop app in a window of the browser that the user already has, and defines when the app starts, comes to the front, recovers and ends.

## Requirements

### Requirement: Browser lookup
The app SHALL use an installed browser and SHALL NOT download one. On Linux it SHALL try, from `PATH`, `google-chrome`, `google-chrome-stable`, `chromium`, `chromium-browser` and `microsoft-edge-stable`, in this order. On Windows it SHALL try Chrome, Chromium and then Edge, each first at its registered application path and then in the usual installation folders. Two names of one program SHALL be tried once.

#### Scenario: Chrome and Edge on Windows
- **WHEN** Chrome and Edge are both installed
- **THEN** the window is a Chrome window

#### Scenario: Only Edge
- **WHEN** Edge is the only one of these browsers on the computer
- **THEN** the window is an Edge window

#### Scenario: Two names of one program
- **WHEN** `google-chrome` and `google-chrome-stable` lead to the same file and it is not usable
- **THEN** the app tries it once and goes on with `chromium`

### Requirement: Usable browser
A browser SHALL count as usable only when it answers on the control pipe within 10 seconds after its start and is version 119 or newer. Otherwise the app SHALL end the browser it started and try the next one. A browser that exits before it answers SHALL count as not usable at once.

#### Scenario: Browser without a control pipe
- **WHEN** the first browser starts and does not answer for 10 seconds
- **THEN** it is ended, no window of it stays open, and the next browser is tried

#### Scenario: Old browser
- **WHEN** the first browser reports version 110
- **THEN** the app tries the next one

### Requirement: Own browser profile
The browser SHALL run with a profile that belongs to Drop, in the data directory of the user, one for each kind of browser. The app SHALL NOT read or change the user's own browser profile or its folder, and neither SHALL the crash reporter of the browser it starts. On Linux the directory SHALL be readable by its owner only.

#### Scenario: Browser of the user is open
- **WHEN** the user has Chrome open with their own profile and starts Drop
- **THEN** Drop opens in a window of its own, and closing it leaves the user's Chrome windows open

#### Scenario: Page crashes
- **WHEN** a page or the browser of Drop crashes and a crash report is written
- **THEN** the report is in Drop's profile, and nothing changes in the folder of the user's own Chrome

### Requirement: Nothing secret in the arguments
The command line of the browser SHALL NOT contain the address of the local server, its port or the secret. The app SHALL give them to the browser through the control pipe.

#### Scenario: Another user lists the processes
- **WHEN** another user of the computer reads the arguments of all processes
- **THEN** they learn neither the port nor the secret of the local server

### Requirement: Application window
The page SHALL open in a window without tabs and without an address bar, 1024 by 768 at the first start. The browser SHALL show no welcome page, no question about the default browser and no offer to restore pages.

#### Scenario: First start
- **WHEN** the app is started for the first time
- **THEN** one window with the start page of Drop appears, and nothing else

#### Scenario: After a power loss
- **WHEN** the computer lost power while Drop was open and the app is started again
- **THEN** the window shows no offer to restore pages

### Requirement: Window stays on the local page
The window SHALL load documents only from the local server. Another page opened from it SHALL be closed at once. A link that the user activates SHALL open in the default browser of the system.

#### Scenario: Link in a received text
- **WHEN** the user activates the link `https://example.com` in a received text
- **THEN** the default browser opens it and the Drop window does not change

#### Scenario: Navigation to a file
- **WHEN** the page tries to load `file:///etc/passwd` or `https://example.com` in the window
- **THEN** the load is blocked and the page stays

### Requirement: Closing the window ends the app
When the user closes the window, the app SHALL end the session as the user's intention, store what it received, end the browser it started, and exit with code 0 within 9 seconds. It SHALL do so also when processes of the browser keep running or a disk does not answer. There SHALL be no tray icon and no background mode.

#### Scenario: Closed during a transfer
- **WHEN** the user closes the window while a file is being received
- **THEN** the peer receives `bye`, the received bytes are kept for a later start, and the process ends

#### Scenario: Network drive is gone
- **WHEN** the last step of storing a file hangs because the network drive disappeared, and the user closes the window
- **THEN** the process ends within 9 seconds, and the bytes recorded for unfinished files can be used at a later start

#### Scenario: Edge stays in the background
- **WHEN** Edge keeps processes running after its last window was closed
- **THEN** the app exits all the same, and no process of Drop's profile remains

### Requirement: Question before closing
While an item is running or waiting to be transferred, closing the window SHALL first ask for confirmation, as far as the browser shows such a question. Without such items the window SHALL close at once.

#### Scenario: Download is running
- **WHEN** the user clicked in the page before, a download is running, and the user closes the window
- **THEN** the browser asks, and staying on the page changes nothing

#### Scenario: Nothing is running
- **WHEN** the user closes the window while all items are finished
- **THEN** it closes without a question

### Requirement: Reload and crash of the page
A reload or a crash of the page SHALL NOT end the session, a transfer or the app. The app SHALL load a crashed page again, at most 3 times within 10 minutes. At the next crash it SHALL show a native error message and end as if the window had been closed.

#### Scenario: Reload during a transfer
- **WHEN** the user reloads the page while a file is being received
- **THEN** the transfer goes on, and the page shows it with its current progress

#### Scenario: Page crashes
- **WHEN** the page crashes during a transfer
- **THEN** it is loaded again without user action and the transfer was not interrupted

### Requirement: Crash of the browser
When the browser ends with an error although the window was not closed, or stops answering to the app, the app SHALL end what is left of it and open the window again in the same browser, once in each run. When the browser ends without an error, the app SHALL end as if the window had been closed. When the new window cannot be opened, or at the second crash, it SHALL show a native error message first.

#### Scenario: New start fails
- **WHEN** the browser crashed because it is being updated and cannot be started again
- **THEN** a message appears and the app ends in order, without opening another browser

#### Scenario: Browser killed
- **WHEN** the browser process is killed during a transfer
- **THEN** a new window opens, shows the running transfer, and the peer noticed nothing

### Requirement: Drop ends first
When the app ends in any way, also when it is killed, its browser window SHALL close and no process of the browser, its crash handler included, SHALL keep the profile. What a killed app left behind SHALL be ended at the next start at the latest.

#### Scenario: App killed
- **WHEN** the process of the app is killed and the app is started again 5 seconds later
- **THEN** the old window is gone and the new one opens

### Requirement: One running app
For each user only one desktop app SHALL run at a time. A second start SHALL hand its paths to the running app and exit with code 0 without a window of its own. The running app SHALL add the paths to the list of items to send, and SHALL raise its window. The CLI SHALL be free to run at the same time.

#### Scenario: Files opened with Drop
- **WHEN** Drop is running and the user opens two files with it in the file manager
- **THEN** the two files appear in the running window and no second window opens

#### Scenario: Started from the menu again
- **WHEN** Drop is running with its window minimized and the user starts it again
- **THEN** the window is restored and the second process exits with code 0

#### Scenario: Relative path
- **WHEN** a second start in `/home/ana` gets the argument `foto.jpg`
- **THEN** the running app adds `/home/ana/foto.jpg`

### Requirement: Raising the window
The app SHALL restore a minimized window and ask the system to bring it to the front. When the system refuses that, the app SHALL leave the page as it is, so that at least the mark of the system for a window that wants attention appears.

#### Scenario: System refuses the focus
- **WHEN** the desktop does not allow a program to take the focus
- **THEN** the window is not closed and not reopened, and the state of the page is unchanged

### Requirement: Start while the app is closing
A start while an earlier Drop is still closing SHALL wait up to 10 seconds for it to end, and SHALL then open normally with its own paths. When the running app neither ends nor answers in this time, the second start SHALL show a native error message and exit with code 1.

#### Scenario: Closed and started at once
- **WHEN** the user closes the window and starts Drop again one second later
- **THEN** a new window opens after the first process has ended

#### Scenario: Running app does not answer
- **WHEN** the running app is frozen
- **THEN** after 10 seconds the second start shows that Drop is already open and does not answer

### Requirement: Fallback in the default browser
When no browser is usable, the app SHALL open the page in the default browser. The page SHALL say that Drop works better with Chrome, Chromium or Edge and that the tab has to stay open, and SHALL have a button `Sair do Drop`. Choosing files, folders and the download folder SHALL work there. Dropped and pasted files SHALL be refused, because the app cannot learn their path.

#### Scenario: Only Firefox installed
- **WHEN** Firefox is the only browser and the user starts Drop
- **THEN** the page opens in Firefox with the notice, and a file chosen with the button is sent

#### Scenario: File dropped there
- **WHEN** the user drops a file on the page in the default browser
- **THEN** nothing is added and the message names the button to choose files

### Requirement: Address of the fallback
The app SHALL open the default browser with an address that holds a ticket. The ticket SHALL work once and for 30 seconds, and SHALL give the tab access to the local server. When no page connects within 60 seconds after the first opening, the app SHALL show a native error message and exit with code 1.

#### Scenario: Ticket used twice
- **WHEN** the address with the ticket is loaded a second time
- **THEN** the server refuses it

### Requirement: End of the fallback
In the default browser the app SHALL end 10 seconds after the page lost its connection, or after 60 seconds when an item is running or waiting to be transferred. A page that returns in this time SHALL go on. After a second start opened a new tab, the app SHALL wait 60 seconds for its page. When the app ends, a page that is still open SHALL say that Drop has ended and that the tab can be closed.

#### Scenario: Tab closed
- **WHEN** the user closes the tab with no transfer running
- **THEN** the app ends the session and exits about 10 seconds later

#### Scenario: Tab reloaded
- **WHEN** the user reloads the tab
- **THEN** the app keeps running and the page shows the current state

#### Scenario: Quit button
- **WHEN** the user activates `Sair do Drop`
- **THEN** the session ends, the page says that Drop has ended, and the process exits

### Requirement: Second start with the fallback
When a second start reaches an app that shows its page in the default browser, the app SHALL open the page there again with a new ticket. The newest page SHALL be the active one, and an older one SHALL say that Drop is open in another tab.

#### Scenario: Lost tab
- **WHEN** the user cannot find the tab and starts Drop again
- **THEN** a new tab shows the current state, and the old one says that Drop is open elsewhere

### Requirement: No way to show a page
When neither a usable browser nor the default browser can be opened, the app SHALL show a native error message that asks the user to install Google Chrome, Chromium or Microsoft Edge, and exit with code 1.

#### Scenario: No browser at all
- **WHEN** no browser is installed
- **THEN** the message appears and the process ends
