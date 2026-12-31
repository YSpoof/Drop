# web-pwa Specification

## Purpose

Makes the web app installable, lets Android share files to it, tells the user when transfers have finished in the background, and moves visitors of v1 to v2 without their help.

## Requirements

### Requirement: Web manifest
The page SHALL link a web manifest at `/manifest.json` with name `Drop`, language `pt-BR`, display mode `standalone`, icons of 192 and 512 pixels in a normal and a maskable form, one narrow and one wide screenshot, and the share target. Text in the manifest SHALL come from the shared text catalog.

#### Scenario: Installable
- **WHEN** Chrome on Android or on a computer opens the page over HTTPS
- **THEN** it offers to install Drop as an app

### Requirement: Installed app of v1
An installed v1 app SHALL become the v2 app without a second installation. For this the manifest SHALL keep the address `/manifest.json`, the start address `/?utm_medium=PWA&utm_source=launcher` and an `id` equal to that start address.

#### Scenario: App from v1
- **WHEN** a user with the installed v1 app opens it after the update
- **THEN** v2 opens in the same app window, and the browser does not offer to install a second app

### Requirement: Install sheet
`Instalar o Drop` SHALL offer to install the page as an app, and the desktop app and the CLI for Windows and Linux as downloads. A download SHALL be listed only when the server has the file. When no desktop app and no CLI is available, the sheet SHALL show only the installation of the page.

#### Scenario: CLI only
- **WHEN** the server has the CLI and not the desktop app and the user opens the sheet
- **THEN** it shows the installation of the page and the CLI for Windows and Linux, and no desktop app

#### Scenario: Install
- **WHEN** the browser has offered an installation and the user activates `Instalar`
- **THEN** the browser shows its own installation dialog

### Requirement: Installation without a browser prompt
When the browser offers no installation dialog, the sheet SHALL explain the way in that browser: on iOS the share button and `Adicionar à Tela de Início`, elsewhere the browser's menu. Where the app knows no way that works, as in the built-in browser of another app or in Firefox on a computer, the sheet SHALL show no way to install the page. When the page already runs as an installed app, the sheet SHALL NOT offer to install the page.

#### Scenario: iPhone
- **WHEN** a user opens the sheet in Safari on an iPhone
- **THEN** it shows the two steps with the share button, and no `Instalar` button

#### Scenario: Browser inside another app
- **WHEN** a user opens the sheet in the built-in browser of a social app
- **THEN** the sheet shows the downloads only

#### Scenario: Already installed
- **WHEN** the page runs in the installed app
- **THEN** the sheet shows the downloads only

### Requirement: Cached files
The service worker SHALL store the versioned scripts, styles, fonts, icons and images of its build when it is installed, and SHALL answer requests for them from this store. It SHALL take part in no other request except the share target and the addresses of running downloads: the page, `/ws`, `/qr`, `/downloads/` and foreign addresses SHALL go to the network as without a worker.

#### Scenario: Page load after a deployment
- **WHEN** a new build is deployed and a user with the worker of the old build loads the page
- **THEN** the page and its files are those of the new build

#### Scenario: Server not reachable
- **WHEN** the server is down and a user opens the page
- **THEN** the browser shows its own error page, not a stored page of Drop

#### Scenario: Client download
- **WHEN** a user downloads the CLI
- **THEN** the service worker neither answers nor stores the request

### Requirement: Addresses of running downloads
The service worker SHALL answer a request below `/__download__/` with the content that a page of Drop receives, as `browser-transfer` states, once for each address and as an attachment. It SHALL answer any other request there with status 404, and SHALL NOT send it to the server.

#### Scenario: Address used twice
- **WHEN** the address of a download is opened again after the browser fetched it
- **THEN** the answer is 404, and the running download is not disturbed

#### Scenario: Client download of the server
- **WHEN** a user downloads the CLI from `/downloads/` while a received file is downloaded
- **THEN** the service worker takes no part in the first and serves the second

### Requirement: Update of the service worker
A new service worker SHALL become active without waiting for open pages to close, but only while no page of Drop, in any tab, has a running download, and SHALL then delete the stores of all earlier versions, those of v1 included. It SHALL keep shared files that no page has read yet. An open page SHALL NOT be reloaded by this, and SHALL keep working.

#### Scenario: Update during a download
- **WHEN** a new worker is installed while a page downloads a received file
- **THEN** the download completes with the old worker, and the new one becomes active after it, at the latest when a page of Drop is loaded again

#### Scenario: Update without a download
- **WHEN** a new worker is installed while an open page only sends a file
- **THEN** it becomes active at once, the transfer continues, and the page is not reloaded

#### Scenario: Old stores
- **WHEN** the worker of build B becomes active in a browser that holds the store of build A
- **THEN** only the store of build B and unread shared files remain

### Requirement: Without a service worker
Without service worker support, or when it cannot be registered, everything except the share target and the notification on Android SHALL work, with the limit for received files that `browser-transfer` states. A browser that has notifications without a service worker SHALL still show them.

#### Scenario: Private window
- **WHEN** a browser refuses service workers in a private window
- **THEN** a user can host, connect, send, and receive a file of 100 MiB

### Requirement: Android share target
When a user shares one or more files to the installed app, the service worker SHALL store them on the device, with name and type, before it opens the page. It SHALL NOT send them to the server. The page SHALL then add them to the items to send, whatever else it starts with, and delete the stored copies once they are added.

#### Scenario: Photos from the gallery
- **WHEN** a user shares three photos to Drop from the gallery
- **THEN** Drop opens, shows that three files are ready to send, and offers them to the next device that connects

#### Scenario: Large video
- **WHEN** a user shares a video of 1 GiB
- **THEN** no request to the server carries its content

#### Scenario: Page closed before it read them
- **WHEN** the page is closed before it added the shared files and is opened again within 24 hours
- **THEN** the files are added then, and no copy remains stored

#### Scenario: Session continues at the same time
- **WHEN** files are shared while the tab holds a session, and the page starts by continuing that session
- **THEN** the files are added and offered in that session

### Requirement: Limit of a share
The service worker SHALL store at most 500 files and 4 GiB of shared files at a time, unread ones included, and SHALL treat a larger share as failed without storing any of it. Shared files SHALL never be sent before the user connected to a device, and SHALL be shown to the user before that.

#### Scenario: Form of another website
- **WHEN** another website makes the browser post 600 files to the share address
- **THEN** none of them is stored, and Drop opens with the message of a failed share

#### Scenario: Files the user did not choose
- **WHEN** another website posts one file to the share address
- **THEN** the home screen shows that 1 file is ready to send, and the user can discard it

### Requirement: Share target address
The share target SHALL keep the address `/web-share-catcher/` of v1, because Android updates the manifest of an installed app only some time after a change. After storing the files the worker SHALL lead to `/?shared=1`, and after a share that was not stored the worker or the server SHALL lead to `/?shared=failed`. The page SHALL remove this query from its address.

#### Scenario: Manifest not updated yet
- **WHEN** a user shares a file from an installed app that still has the manifest of v1, and the worker of v2 is active
- **THEN** the file arrives in v2

#### Scenario: Reload after a share
- **WHEN** the user reloads the page after shared files were added
- **THEN** the page does not say again that files were shared

### Requirement: Failed share
When the files of a share could not be stored, or a share reaches the server because no worker is active, the page SHALL open and ask the user to share again. The server SHALL answer such a request with a redirect without storing its content.

#### Scenario: No space left
- **WHEN** the device has no space for the shared files
- **THEN** the page opens and says that the files did not arrive and to share them again

#### Scenario: Worker missing
- **WHEN** a share request reaches the server
- **THEN** the server answers 303 to `/?shared=failed`, and the page shows the same message

### Requirement: Finish notification
When notifications are on and the feed sends `transfersEnded` while the page is hidden, the app SHALL show one system notification with the numbers of that event: how many files arrived, how many were delivered and how many failed. It SHALL show none while the page is visible, while transfers that continue by themselves wait for a lost connection, or when all three numbers are 0. A later notification SHALL replace the earlier one.

#### Scenario: Large download in the background
- **WHEN** a user starts the download of 12 files, switches to another tab, and all 12 arrive
- **THEN** one notification says that 12 files arrived

#### Scenario: Page visible
- **WHEN** all transfers end while the page is visible
- **THEN** no system notification appears

#### Scenario: Connection lost
- **WHEN** the connection drops while the page is hidden and a file is half sent
- **THEN** no notification says that the transfers have finished

#### Scenario: Download interrupted
- **WHEN** the connection drops while the page is hidden and the browser engine was receiving one file
- **THEN** the notification says that 1 file failed, because its download does not continue by itself

### Requirement: Notification content
A notification SHALL NOT contain the names of files, the content of texts, the name of the other device or the code.

#### Scenario: Locked phone
- **WHEN** a notification appears on a locked screen
- **THEN** it shows only that transfers have finished and the counts

### Requirement: Notification permission
The app SHALL ask for the browser's permission only after a user turned notifications on: in `Configurações`, or by `Ativar` in a message that is shown at most once per browser when the first transfer starts. The offer SHALL NOT appear when permission was already given or refused, or when the browser has no notifications. A refused permission SHALL turn the setting off and explain how to allow it.

#### Scenario: First transfer
- **WHEN** the first transfer in a browser starts
- **THEN** a message offers a notification at the end, and the browser asks for permission only after `Ativar`

#### Scenario: Hosting needs no permission
- **WHEN** a user who never decided about notifications creates a code
- **THEN** the code appears without a permission question

#### Scenario: Refused
- **WHEN** the user turns the setting on and refuses in the browser's question
- **THEN** the setting is off again and the page says that the browser blocks notifications

### Requirement: Activating a notification
Activating the notification SHALL close it and bring the page that caused it to the front, or open Drop when that page is gone.

#### Scenario: Tab still open
- **WHEN** the user activates the notification while the tab is open in the background
- **THEN** that tab comes to the front and no new tab opens

#### Scenario: Browser without a usable service worker
- **WHEN** no service worker answers within 1 second at the end of the transfers
- **THEN** the page shows the notification itself, and activating it brings the page to the front

### Requirement: Move from v1
The server SHALL serve at `/service-worker.js`, the address of the v1 service worker, a worker that deletes every store whose name begins with `drop-`, takes over the open pages, and loads the pages of v1 again. It SHALL answer no requests, and SHALL become active without waiting for these pages to load. The page of v2 SHALL then register its own worker, which replaces this one.

#### Scenario: Returning visitor
- **WHEN** a browser that holds the v1 worker and its cached pages opens Drop after the update
- **THEN** within 10 seconds, without a user action, the page of v2 is shown, and the next visit shows v2 at once

#### Scenario: Stores of v1
- **WHEN** the move is complete
- **THEN** no store whose name begins with `drop-` exists, and one service worker is registered

#### Scenario: Visitor after a long time
- **WHEN** a browser with the v1 worker opens Drop a year after the update
- **THEN** it moves to v2 in the same way

### Requirement: Address of the v1 worker
The server SHALL serve this worker at `/service-worker.js` in every version of Drop, without an end date, because it is the only address at which a browser that still shows the stored v1 looks for something new. The address SHALL NOT be used for anything else.

#### Scenario: Later version
- **WHEN** a version of Drop released two years after v2 is deployed, and a browser that last opened v1 loads the page
- **THEN** it finds the worker at `/service-worker.js` and moves to the current version

### Requirement: Open v1 pages beside a page of v2
When a page of v2 registers its worker before the worker at the address of v1 was installed, open pages of v1 MAY stay as they are until they are loaded again. They SHALL then show v2. The worker of v2 SHALL NOT load a page again by itself. The site SHALL give such a page the means to notice the move, see "Addresses of v1": v1 then shows its own notice of a new version, whose button loads the site again.

#### Scenario: Two tabs
- **WHEN** a tab with v1 is open, a second tab opens `/?c=4821` and registers the worker of v2 first, and the user later reloads the first tab
- **THEN** the first tab shows v2 after the reload

#### Scenario: Open tab offers its reload
- **WHEN** a tab with v1 stays open, a second tab opens `/`, gets v2 from the network and registers the worker of v2 first
- **THEN** the second tab is not loaded again, the first tab shows the notice of v1 about a new version at its next check, and after a tap on its button it shows v2

### Requirement: Move without disturbing v2
The worker at the address of v1 SHALL ask each open page whether it is v2, and SHALL NOT load a page again that answers. A page of v2 SHALL be able to answer before any of its other scripts has loaded.

#### Scenario: Share link in a browser with v1
- **WHEN** a browser with the v1 worker opens `/?c=4821`, which v1 never stored, and the page of v2 begins to connect
- **THEN** the page is not reloaded and the connection continues

#### Scenario: Slow network
- **WHEN** the same page needs 10 seconds to load its other scripts
- **THEN** it is not loaded again in the meantime

### Requirement: Stylesheet that did not arrive
A page whose stylesheet failed to load SHALL be loaded again once before it starts, with the same address. When the stylesheet fails again, the page SHALL start without it and SHALL NOT be loaded again. A page that has started SHALL never be loaded again by this rule.

#### Scenario: Tab opened while the worker of v1 is replaced
- **WHEN** a tab is opened in that moment and its stylesheets fail while its scripts arrive
- **THEN** the page is loaded again once and shows v2 with its styles

#### Scenario: Stylesheet that keeps failing
- **WHEN** a stylesheet fails at the first load and at the second
- **THEN** the page starts without it after the second load, and no third load follows

### Requirement: Data of v1
The app SHALL NOT read settings, statistics or the visit count that v1 stored in the browser, and SHALL NOT fail because of them.

#### Scenario: v1 user
- **WHEN** a user of v1 opens v2 for the first time
- **THEN** the first-run steps are shown and the statistics start at zero
