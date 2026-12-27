# Design

## Context

This change is number 4b. It puts an interface on the feed of `v2-web-engine` (change 4a) and lets `cmd/server` of change 1 deliver it. The house rules are in change 1, `design.md` D1. See proposal.md for the motivation.

Facts that shape the design:

- The mockup `mockups/v2/b.html` is the reference for layout and states. The words come from the catalog `internal/text`, one wording for all clients. D14 lists the differences.
- templstack renders templ on the server and binds signals in the browser. It cannot reach `File`, drag data, notifications or the feed, so scripts of our own do that. Its documentation was read at commit `921ea819d`. Structured event details are decided and not released: `rx.DetailOf(e, fallback T) T`, `Dispatch(name, value)`, Go field names as keys, at most 64 KiB. Exact signatures can still change. The maintainers announce the commit that brings them.
- templstack re-runs a list block over every row on each change (4 to 13 ms for 1,000 rows). That does not suit progress events.
- Its service worker is registered as a module at `/_templstack/serviceWorker.js` with scope `/`, after the `load` event of the page and with `updateViaCache: "none"`. Address and scope cannot be chosen, and templstack never unregisters a worker (confirmed by the maintainers).
- The v1 worker is registered at `/service-worker.js` with scope `/`, answers stored files first, and stores them under `drop-<version>`.
- Change 5 serves the same page from a local server on a random port, with the native engine behind the feed.

Claims marked [U] were not verified in the source or by a test.

## Goals / Non-Goals

**Goals:**

- One owner for each part of the page: templstack for the shell, one script for the trays.
- Scripts without markup, class names or sentences. All of these are in Go.
- An interface that change 5 reuses by giving it another feed and another store.
- A move from v1 that needs no action of the visitor.

**Non-Goals:**

- Procedures, shards, streams, forms, sessions or cookies of templstack. The page needs none.
- An offline page. Without the server nobody can pair.
- A theme switch, other languages, sharing text through the Android share target.
- Bundling or minifying scripts.

## Decisions

### D1. Packages and files

| Place | Content |
|---|---|
| `internal/web/app.templ` | Layout (head, body) and the one page |
| `internal/web/home.templ`, `waiting.templ`, `strip.templ`, `trays.templ`, `sheets.templ`, `toasts.templ` | Components of the page |
| `internal/web/shell.go` | Structs of the bridge (D3) and pure functions for templates |
| `internal/web/web.go` | `New(Config) http.Handler`: page, `/static/`, workers, `/manifest.json`, `/robots.txt`, `/qr`, addresses of v1 |
| `internal/web/headers.go`, `qr.go`, `manifest.go` | Security headers, QR code, manifest |
| `internal/web/assets/assets.go` | The file set. `js/` is change 4a, `ui/` the interface scripts (D4), `media/` font, icons, images |
| `internal/web/worker/` | `serviceWorker.js`, its module `downloads.js` (change 4a, D4) and `leaveV1.js` (D8), embedded as text |
| `internal/web/styles/` | `app.css`, `daisyui.mjs`, `daisyui-theme.mjs` |
| `internal/web/pagetest/` | Browser tests of the interface |
| `internal/downloads/` | Embedded client programs and their handler (D11) |
| `internal/text/web.go` | Texts for scripts (D5) |

`Config` holds what differs between the server and the desktop app, at run time: the entry script, the function that gives the origin of share links, the names of the client programs that exist, and whether analytics, service worker and manifest are present. `web.New` sets no security headers. `cmd/server` mounts `web.New`, `internal/downloads`, `/ws` and `/health` on one mux and wraps it with the headers. `internal/web` does not import `internal/downloads`, so the desktop app does not contain the client programs.

`web.New` answers any `Host` (`ui.HostsFunc` with a rule that is always true). The server is public, has no cookies and no user data, so a foreign name that points to it gains nothing. The desktop change wraps the handler with its own strict rule.

### D2. Two owners of the page

**Shell**, owned by templstack: header, menu, strip, home, waiting panel, sheets, messages. All screens are in the first answer. A signal of type `Session` decides with `hidden` which one shows. No screen is built by a request.

**Trays**, owned by one script: tabs, summaries, lists, empty states, and the buttons at the bottom. They stand in one element with an `id` and `Keep()`, which templstack neither binds nor changes. A parent element outside it carries the `hidden` of the shell.

The markup of the trays still comes from templ: the fixed parts stand inside the kept element, and one file row and one text row are `<template>` elements beside it in the page. The script clones a template, sets text with `textContent`, sets `hidden`, `value` and `data-state`, and nothing else. So classes are found by Tailwind, icons and labels come from Go, and foreign text cannot become markup.

The rules for the `<template>` elements come from the maintainers of templstack:

- They stand outside the kept element. Inside it they would stay for ever as the first render wrote them.
- They hold only values that are fixed for the render: classes, icons and labels of the catalog. Reactive expressions in a `<template>` do nothing.
- templstack replaces such an element as a whole when it renders the part of the page around it again. So `trayView.js` looks a template up by its `id` each time it clones one, and keeps no reference. This also covers `templstack:content` and `templstack:navigate` without a listener.

The page is marked `//templstack:server` with the reason that it is the only page. Nothing navigates to it in place, so a browser form of it has no use.

The page makes no request of templstack after its load. This matters: templstack answers a request of an older build with 412 and then reloads the page, which would end a session after each deployment. A test counts the requests to `/_templstack/` after the load.

Alternative considered: the trays as a templstack block. Rejected for the cost for each change and because it has no virtual list. The whole page as own script was rejected because sheets, menus, fields and focus are what templstack does well.

### D3. The bridge

Scripts reach signals through `CustomEvent`s on `window`, read with `DetailOf`. The shell reaches scripts through `Dispatch`. Field names are the Go field names, as templstack requires. Only `shell.js` sends or hears these events, so no other module knows the names.

| From scripts to the shell | Detail | Sent |
|---|---|---|
| `drop:session` | `Session{Ready, Screen, Link, Role, Code, ShareLink, Peer, Lan, HostAway, ServerLost, Problem, RetryAfter, Outcome}` | On each change, whole |
| `drop:counts` | `Counts{ToSend, ToSendTexts, Unfinished}` | When a number changes, at most 4 times per second |
| `drop:settings` | `Settings{Name, AutoDownload, Notify, NotifyBlocked, SetupDone, DonationDue, Developer}` | On each change |
| `drop:stats` | `Stats{SentFiles, SentSize, ReceivedFiles, ReceivedSize}`, sizes as text | When the sheet opens and on change |
| `drop:browser` | `Browser{Missing, DefaultName, InstallWay, Installed, Phone, CanNotify}`; `InstallWay` is `prompt`, `ios`, `menu` or empty | At start, on change, and again at each `resetEnd` (a desktop feed knows its default name only then) |
| `drop:toasts` | `[]Toast{Id, Kind, Text, Label}`, at most 3 | On each change |
| `drop:sheet` | `SheetRequest{Name, Text, PasteThere}` | A script needs a sheet, for example the text sheet after a paste. A long text comes as several events that the shell joins, because one detail holds at most 65,536 units; `PasteThere` makes the sheet say to paste there |

| From the shell to scripts | Detail | Effect |
|---|---|---|
| `drop:host`, `drop:join`, `drop:leave`, `drop:retry` | code for `join` | `host`; `join`; the way home (D6); `join` with the last code |
| `drop:sendText` | text | `addText` |
| `drop:saveSettings` | `Settings` | `setName`, `setAutoDownload`, store, permission question |
| `drop:resetStats`, `drop:donationClosed` | none | store |
| `drop:discardAll` | none | `remove` for the items to send |
| `drop:toastAction` | message id | Runs the action the script kept for this message |
| `drop:notice` | name of a text | Shows a message, for example after a copy |
| `drop:install`, `drop:reload`, `drop:logo` | none | Browser prompt; load again; tap for the developer mode |
| `drop:typed` | none | The user typed in the code field: the message of a failed connection disappears |
| `drop:toastHold` | `{Id, By, Held}` | A message stays while the pointer or the focus is on it |
| `drop:mismatch` | name of an event | The shell refused a detail (`DetailOf` gave the fallback): reported as an error of the page, so tests fail on it |

- `Ready` is false before the first `resetEnd` and while a session is ending. Both ways to connect are disabled then.
- `Screen` is `home`, `joining`, `waiting` or `transfer`. `Link` is `none`, `connecting`, `connected`, `reconnecting` or `ended`. `Problem` and `Outcome` are codes. Go functions turn codes into sentences.
- Whole structs instead of single changes: a missed or repeated event cannot leave the shell half updated.
- Item facts do not cross, except the three counts, which the shell needs for its questions and the home screen. Files of a zip that is not complete are in `Unfinished`, also when their content has arrived.
- `Dispatch` runs listeners before the handler goes on, so a click still counts as the user's action for file dialogs, the clipboard and the permission question.
- Copying the link, the code and the PIX key stays in the shell (`ui.CopyText`).
- Sheets are `<dialog>` elements with references of templstack. `ConfirmLeave` on the page's outer element guards closing the page while a session exists and `Counts.Unfinished` is above 0. It matters more since downloads are streamed: closing the page ends them, and they start again from the beginning. Every sheet can be closed, also the update sheet, so received texts stay reachable; the ended banner then offers the update again. A text typed into the text sheet is kept when the sheet closes, until it is sent or the user is back on the home screen.

### D4. Scripts of the interface

All in `internal/web/assets/ui/`, plain modules under the code rules of change 4a. "Pure" as there.

| Module | Job | Lines | Pure |
|---|---|---|---|
| `web.js` | Entry in the browser: creates feed, store and `host`, calls `start` | 60 | no |
| `start.js` | Connects feed, shell, trays and helpers; address of the page | 340 | no |
| `publisher.js`, `wayHome.js`, `textSender.js`, `developer.js`, `transferNotices.js`, `device.js` | Parts of the start, one concern each: what crosses the bridge and when; the steps home with `clear`; the text to send; the taps for the developer mode; the finish notification; the kind of device for the default name | 370 | no |
| `answer.js` | Classic script without imports, first in the head: tells `leaveV1.js` that this page is v2 (D8) | 10 | no |
| `sessionState.js` | Feed events to `Session`: screens, outcomes, the way home, countdown | 220 | yes |
| `shell.js` | The bridge | 160 | no |
| `trayModel.js` | Items, folders, totals, actions of a row, removal with undo | 350 | yes |
| `rowWindow.js` | Which rows are in view | 60 | yes |
| `trayView.js`, `trayList.js`, `rowTexts.js`, `trayRates.js` | Rows and summaries in the document, clicks; the rows in view; the words of a row; speeds | 890 | no |
| `format.js` | Sizes, times, filled texts, addresses in a text | 110 | yes |
| `toasts.js` | At most 3 messages, times, joined messages | 80 | yes |
| `add.js` | File inputs, drag overlay, paste, clipboard | 140 | no |
| `shared.js` | Files from the share target | 50 | no |
| `notify.js`, `install.js`, `analytics.js` | Permission and words of the notification; install prompt; visit | 130 | no |
| `store.js` | Values of the interface (D7) | 50 | no |

`rate.js` of change 4a gives speed and remaining time. `addFiles` and `addDropped` of the feed read folders and paste data.

`start({feed, store, host})` is the only thing change 5 calls. `web.js` is the only module that imports `feed.js`. `host` holds what a page does differently in a browser and in the desktop window: `pickFiles()`, `pickFolder()`, `openLink(address)`, `shareLink(code)`, `defaultName()`, `notify(title, options)` (the finish notification: through the service worker registration in a browser, with `new Notification` after 1 second without one; the desktop window always uses `new Notification`, because it registers no worker), and `newerBuild()`, which reacts to another build of the server. `web.js` computes `defaultName()` from the type of device and passes it to `createFeed`, which sends it in `hello` while the user has stored no name. The interface shows it as a hint in the empty name field. Files that are dropped or pasted go to `feed.addDropped`.

**List.** `trayModel.js` keeps items in a map and a tree of folders. Each folder holds counts and sums of everything below it. An event changes the item and its parent folders only, so a progress event costs the depth of the folder and not the number of items. The model collects the changed rows. `trayView.js` applies them once per animation frame. A hidden page gets no frames, and the model stays current without drawing.

**Rows in view.** File and folder rows have one height. Text rows, and rows whose reason needs a second line, are measured after drawing, and the model keeps their height. `rowWindow.js` turns scroll position and heights into a first and a last row, plus 10 on each side, and at most 100. The space above and below is one element each. A row that holds the focus stays in the document as one more when it leaves the view. Each row carries `aria-posinset` and `aria-setsize`.

Alternative considered: `Mostrar mais` as in the mockup. Simpler, but the document grows without a limit when a user goes through a folder of 5,000 files. `content-visibility` was rejected: it saves drawing, not elements.

**Start.** An event that is sent before templstack has bound the page reaches no handler. `templstack:ready` tells when it has, but only once, and it can come before the entry has loaded its imports. So the entry starts at once when `document.documentElement.dataset.templstack` is `ready`, and waits for the event otherwise.

Then it reads `?c=` and `?shared=1`, removes them with `history.replaceState`, subscribes to the feed, and waits for the first `resetEnd`. Until then `Ready` is false, so an early tap cannot start a session that the automatic one would collide with. After it, in this order:

1. `missing` is not empty → message, nothing else. Shared files stay stored for 24 hours.
2. In every other case shared files are added, before a session starts.
3. A code in the address, and `sessionSaved` has the same code → continue the saved role.
4. A code in the address → `join`.
5. `sessionSaved` → `host` or `join`.
6. Otherwise the home screen.

`shared.js` looks for stored files at every start and not only with `?shared=1`, because an earlier page can have been closed before it read them. The query only decides whether the message of a failed share appears when nothing is stored.

### D5. Texts

`internal/text` of change 3 is the only place with sentences. Two forms are needed:

- **Templates** use its constants and functions. templstack translates functions of the module into the browser code of a reactive expression, but only pure ones without type parameters that use constants, `switch`, concatenation and a few calls of `strings` and `strconv` (`Itoa`, not `FormatInt`, no `fmt`). `FailReason` keeps to this. `plural` and what calls it does not, so texts with a number in reactive places are functions of `web.go` that use `strconv.Itoa`.
- **Scripts** need texts that they fill in themselves, such as `98 de 240`. `web.go` holds one struct with plain strings and named places (`{done} de {total}`), singular and plural as two fields, and the words for each state and failure reason, taken from the functions the CLI uses. The layout writes it as JSON into the attribute `data-texts` of the trays. No request and no inline script are needed.

Sizes and times are formatted twice, in `format.go` and in `format.js`. `internal/text/testdata/format.json` lists values with their text, and both are tested against it. `format.go` decides: steps of 1,024, one decimal, a comma, `1,3 GB de 3,2 GB`, remaining time rounded up. The mockup counts in steps of 1,000.

One wording for all clients, decided by the owner: `dispositivo`, `Gerar um código`, `Possuo um código`. Whatever the catalog already has (states, reasons, outcomes, copy results, donation, the label for the same network) is used from there and not written a second time. `web.go` adds only what the CLI does not have.

The shared entries are neutral: they say what happened and not what to press. Advice belongs to a client. `web.go` holds the advice of the web app for some reasons, and a row shows reason and advice as two sentences:

| Reason | Advice of the web app |
|---|---|
| `space` (only a native engine) | free space and try again |
| `changed`, own item | add the file again |
| `inUse` (only a native engine) | close the other program that receives it: `Feche o outro programa que recebe o arquivo.` |

The sentences for a download in the browser that ended early belong to the web app alone, because no native client has this case. They are in `web.go` and its parts, by the reason of the feed, once for an offered and once for a finished file:

| Reason | Offered file | Finished file (second download) |
|---|---|---|
| `interrupted` | `O download foi interrompido. Se um arquivo ficou na pasta de downloads, ele está incompleto, mesmo que o navegador mostre que terminou.` | `O novo download não terminou. Se ele deixou um arquivo na pasta de downloads, esse arquivo está incompleto. O do download anterior está completo.` |
| `refused` | `O navegador não começou o download. Permita vários downloads neste site.` | the same |

They name no action, because they stay on a row that has none: after the end of the session, or when the file is no longer offered. The button `Baixar` says the rest.

Other texts that change with it: the message `O download foi interrompido.`; the limit of a window without a service worker and the refusals above it, one for a single file and one for several (`web-ui`). They ask for a normal window of an up-to-date browser, because an old browser without module workers has the limit in a normal window too; in the strip `Se um download foi interrompido, baixe de novo quando a conexão voltar.` in place of `Tudo continua de onde parou.`, which stays for the desktop app. `Salvar de novo`, `Salvar todos`, the words for the share sheet, for files that were never saved and for missing storage are removed. `Salvar` stays for the settings.

One Go test keeps sentences out of the scripts: it fails when a string literal in `assets/ui/` holds a space between two letters, except in console output.

### D6. From feed to screens

| Feed | Interface |
|---|---|
| `sessionStarted` host | `waiting`, code place empty until `code` |
| `sessionStarted` guest | `joining`. After `Tentar de novo`: `transfer` stays, `Link` `reconnecting` |
| `linkState` `connected` | `transfer`; focus to its heading; `Link` `connected` |
| `linkState` `reconnecting`, then `connecting` | `transfer`; `Link` stays `reconnecting` until `connected`. After a reload it comes directly after `sessionStarted`, without a name: the strip shows `Outro dispositivo` |
| `linkState` `connecting` with reason `away` | `joining` with `HostAway`; nothing is sent. See below |
| `linkState` `connecting` before a first link | unchanged screen, words "Conectando" in the strip |
| `linkState` `waiting` with reason | before a first link: `waiting` with a message. After one: `transfer` with the message |
| `server` `disconnected` | `ServerLost` on the waiting screen only. A working link does not need the server |

| Outcome | No link since the lists were last cleared | A link was open since then |
|---|---|---|
| `ended` by this user | home | home |
| `ended` by the peer | home with message | trays stay, `Link` `ended`, reason, way home |
| `lost` | home with message; the code field is empty when the reason is `invalid` | same, plus `Tentar de novo` for a guest when there is no reason |
| `joinFailed`, also `away` after 10 minutes | home with the reason at the code field | trays stay with the reason (after `Tentar de novo`) |
| `unreachable`, `serverUnreachable`, `noCode` | home with the reason | trays stay with the reason |
| `replaced` | home with message | trays stay with the reason |
| `updateNeeded`, `serverUnsupported` | update sheet | trays stay, update sheet |

**Host away.** Change 2 ("Host away at the first join") keeps the session, repeats `join` every 5 seconds, and reports `linkState` `connecting` with reason `away` once, at the first `away`. The interface shows it and sends nothing. `connecting` without a reason follows when a join succeeds and ends the message. Repeated `joinFailed` events with `away` change nothing on the screen. `session-feed` has to allow `away` as a reason of `connecting`.

**The way home.** `end` without a session has no effect and no answer, so the interface keeps two facts: whether a session runs (from `sessionStarted` to `sessionEnded`), and whether a link was open since the lists were last cleared.

1. The home screen is shown at once. Pending removals (see Undo) are sent.
2. If a session runs: `end`, and `Ready` is false until `sessionEnded`.
3. If a link was open since the last clearing: `clear`, and `Ready` is false until its `resetEnd`. Otherwise the lists stay.

An outcome leads home by itself only when no link was open, so it never clears anything. Without `clear` the next person would be offered the files of this session. With `clear` in every case, a wrong code would delete photos that were just shared. The second fact refers to the lists and not to the last session: after `lost`, `Tentar de novo` can fail before a link opens, and the lists still hold what belongs to the earlier peer, received texts included.

After `clear` the feed sends `reset`, the state and `resetEnd` to every listener, so the interface starts from nothing in the same way as at its start. A finished file is in the downloads folder of the browser, so nothing of it is lost with the lists.

**Newer build.** When `server` names another build than the attribute `data-build` of the page, the interface remembers it. It loads the page again at the end of the way home, if the home screen then shows no items, no failure and no countdown. Otherwise it waits for the next time, so no message is wiped away and no code is lost while it is typed.

| State | Text | Actions |
|---|---|---|
| received `available` | size; with a reason also its sentence (D5) | Baixar, Remover |
| `pulled`, `receiving`, `interrupted` | catalog; progress; catalog | Cancelar (`stop`) |
| `done` | catalog; with a reason also its sentence (D5) | Baixar de novo (`pull`) while the feed says `again`, Remover (`dismiss`) |
| `failed` | reason and advice | Tentar de novo (`pull`) while a session runs and the item is offered, Remover (`dismiss`) |
| own `offered` | catalog | Remover (`remove`) |
| `queued`, `sending`, `sent` | catalog; progress; catalog | Cancelar (`remove`) |
| `delivered`, `declined`, `failed` | catalog; catalog; reason and advice | Remover (`remove`) |
| text, either side | the text | Copiar, Remover |

All commands for items take `ids`, so one action on a folder is one command, and in the browser one zip. For this reason `Baixar` on a folder leaves out its failed files: a file that cannot be read would fail the zip each time. `Tentar de novo` appears when nothing else is offered in the folder. This holds for the desktop app too, whose files do not depend on each other; the rule is one for both. A received text becomes `done` directly after its offer; it has no state in its row and does not count as a file. The words for states are those of `SentState` and `DownloadState`. Received files that a session leaves unfinished become failed with the local reason `sessionEnded`, for which the catalog needs an entry.

A second `receivedState` with `done`, with or without `again`, changes the actions and the sentence of the row and nothing else. The number of a folder in transfer counts the files whose bytes have all arrived, because the files of a zip become `done` only with the whole zip.

During `reconnecting` a pull is allowed: change 2 keeps it as `pulled` until the peer is back. After the session has ended nothing can be pulled.

| `offerRemoved` for a row in | Result |
|---|---|
| `available` | the row goes. With a reason it stays as failed with `NoLongerOffered`, and keeps the sentence of its reason: a cut file may lie in the downloads folder |
| `pulled`, `receiving`, `interrupted` | the row stays as failed with the catalog's `NoLongerOffered` |
| `failed` | the row stays with its reason. A browser that sends a changed file sends `fail` and then `withdraw`, so this is the usual case |
| `done`, `dismissed` | does not occur: the engine keeps a finished file and only takes `again` away |

A row that stays is known to this interface only. It offers no `Tentar de novo`, `Remover` deletes it without a command, and a later `reset` does not bring it back.

**Undo.** A removal hides the row and starts a timer of 6 seconds. The command is sent when it ends or on the way home. The engine has no way back from `dismiss` and `remove`, and the button stands next to `Baixar`.

### D7. Values of the interface

The engine keeps name and automatic download. The interface keeps the rest in one JSON value under the key `interface` in `localStorage`: `setupDone`, `visits`, `donationAnchor`, `notify`, `notifyOffered`, `developer`, and the four totals. `store.js` offers `subscribe(listener)`, `save(values)`, `countFile(own, bytes)`, `resetStats()` and `closeDonation()`. It reads the stored value again before each change, so two tabs do not lose each other's counts. This is not strict: a write replaces the whole value, so a tab that is busy between its read and its write drops what another tab changed in that time. Nothing stronger is cheap in `localStorage`, and the worst loss is a count or a setting that the user sets again. When the storage is refused, the values live until the page is closed, and neither first run nor reminder is shown. The value carries `version: 1`. A stored value with a higher version comes from a newer page: it is never overwritten and counts like a refused storage.

The store is given to `start`, because the desktop app cannot use `localStorage`: its port changes with each start. Its Go side counts files and starts by itself and tells the page the results, so its store ignores `countFile`. For this reason the interface asks the store whether the reminder is due and does not calculate it.

A file counts for the statistics when it becomes `delivered` or `done` after `resetEnd`. A received one must have been `pulled` or `receiving` before, so files that the engine remembers as finished after a reload do not count again. A file that the user downloads again does, once it is complete: a `done` with a reason is a second download that ended early and does not count. An own file counts at its first `delivered`; it counts again only after it was `offered` anew in between, to another or a restarted device.

### D8. Service workers

**Own worker.** `ui.Worker{Source}` replaces the worker of templstack. It is a module and imports the lists of its build from `./serviceWorkerBuild.js`.

| Duty | How |
|---|---|
| Files | On `install`: `buildFiles` (style, generated code) and `publicFiles` (the file set without preview image and screenshots) into the store `dropWeb-<version>`. On `fetch`: a `GET` whose path is in these lists is answered from the store, else from the network. Every other request is left alone |
| Framework modules | Not stored. Their address does not change with our build, so an old worker could give an old runtime to a new page. The browser keeps them for a year anyway |
| Downloads | `GET /__download__/…`: the stream of change 4a, D4, from the module `downloads.js`; 404 for an address that is not pending. The messages `download` and `keepalive` of a page belong to it, and `claim`, with which a page that was loaded past the worker asks for it |
| Update | `skipWaiting` at the end of `install`, at a moment in which no tab has a download open: the worker needs the lock `dropDownloads` for itself, which every open download holds shared, asks for it every second, and holds it until its `activate` has ended (change 4a, D4). In Firefox a change of the worker cuts a stream and reports it as finished. A browser ends an installation that waits for some minutes and begins it again at a later load. `activate` deletes every store except its own and `dropShare`, turns navigation preload off, calls `clients.claim` |
| Share | `POST /web-share-catcher/`: each file into the store `dropShare` with name, type and time in headers, then 303 to `/?shared=1`. More than 500 files or 4 GiB together with unread ones: nothing is stored |
| Notification | `notificationclick`: close, focus the window whose id is in the data, else open `/` |
| Window id | A page asks with a message and gets the id of its window, which it puts into the notification |

The page asks for its window id when it wants to show a notification and waits at most 1 second. With an answer it calls `showNotification` of the worker's registration (`notify.js`). Without one there is no worker of ours, for example in a browser without module workers, where `leaveV1.js` may be the registered one. The page then uses `new Notification` with its own `onclick`, which calls `focus()` and closes it. Chrome on Android refuses this constructor; the page then shows nothing.

A failed share redirects to `/?shared=failed`, so the page can tell it from a good one beside older unread files. `shared.js` reads `dropShare`, makes `File` objects, calls `addFiles`, and deletes the entries. Entries older than 24 hours are deleted unread. A `Blob` read from a store stays readable after its entry was deleted: measured with 200 MiB in Chrome.

Files of the set have a hash in their address and are kept by the browser for a year in any case. The store only helps where a browser drops its own cache early, as phones do. An open page of an older build does not depend on it, see D9. Its downloads do depend on the worker, which can be that of a newer build: the messages between them are therefore fixed (change 4a, D1).

**Leaving v1.** Serving the v2 worker at the v1 address as well does not work: the browser checks that address with the type of the v1 registration (a module: SvelteKit 3.1 registers it so; older builds may have used a classic script, where `import` is a syntax error), and templstack registers its own address in any case. So `/service-worker.js` gets a separate script, `leaveV1.js`, without `import`, about 40 lines. It works as a classic script and as a module.

What happens in a browser with v1:

1. The user opens `/`. The builds of v1 from 2026-08-25 to 2026-09-24 stored the page (they rendered it at build time), and their worker answers with the stored v1 page. The builds before and after, the one in production among them, do not store it: the page comes from the network and is v2 at once, under the v1 worker, and `answer.js` keeps it from being loaded again. The browser then checks `/service-worker.js` and finds other bytes, unless the page of v2 has registered its own worker first, see "Not covered".
2. `leaveV1.js` installs with `skipWaiting`. In `activate`, inside `waitUntil`, it deletes the stores `drop-*`, calls `clients.claim`, sends each window a message with a port, and waits at most 1 second for the answers.
3. A window that did not answer shows v1. The worker calls `navigate` for it, with its own address if the path is `/`, else with `/`. It neither waits for the result nor returns it, it only catches the error. Browsers hold a navigation until `activate` has finished, so a worker that waits for `navigate` inside `waitUntil` waits for itself, and the tab hangs.
4. The page of v2 loads from the network. After its `load` event templstack registers our worker. A registration belongs to its scope, so the new address replaces `leaveV1.js` in the same registration, and `skipWaiting` with `clients.claim` puts it to work at once (v2 has no download yet at that moment). Nothing has to be unregistered.

**Who answers.** `answer.js` is the first element in the head after the character set, in every configuration, also when the page registers no worker of its own (the leaving script at the v1 address is served in every configuration too, so that switching the worker off never strands a v1 visitor): a classic `<script src>` without `defer` and without imports, so it runs before anything else of the page is loaded, also on a slow network. It sets `navigator.serviceWorker.onmessage` and answers on the port. Setting `onmessage` also starts the delivery of messages, which would otherwise wait until the document has been parsed. It is part of the versioned files, so the policy needs no inline script. A page without a service worker (`Config`) does not get it.

If a browser holds even this first script back until `activate` has finished [U], the page is loaded once more after 1 second. Nothing of it has started then, so nothing is lost.

With `/?c=4821` the v1 worker finds no stored page, because it compares the query, and the page of v2 loads at once. `answer.js` keeps this page from being loaded again.

**Not covered by the workers.** If a page of v2 registers its own worker before the browser has installed `leaveV1.js`, the browser drops the check of the v1 address, because the registration now has another script. Other open tabs with v1 are then not loaded again by a worker. This needs no share link: with a build that does not store the page it can happen at any first visit of `/` beside an open v1 tab, and in the tests with the real build of production the own worker often came first, in Chrome and in Firefox; even a leaving script that was answered first lost when the own script was fetched shortly after. The own worker has deleted the v1 stores by then, so a reload shows v2.

**What the replacement can cut (measured on 2026-12-27 with Chrome 159).** Chrome replaces the worker of v1 only when it is idle, so files on their way through it arrive: a page that is already loading or running lost nothing in 48 timed tries. A tab that is OPENED during the replacement can lose its first requests: 6 of 317 tabs got failed requests, `answer.js` and the stylesheets among them. All six started; where `answer.js` failed, the leaving script loaded the page again; two still had a failed stylesheet afterwards and were probably shown without styles until a reload.

**Blank tabs in the tests are the debugger's (measured on 2026-12-27, Chrome 159, headless, Linux, with the imitation of v1).** A tab opened 7 to 19 ms after the browser asked for `/service-worker.js` stayed blank for minutes in 17 of 550 openings with DevTools attached to it (3 percent, with and without the pause of new workers), and in 0 of 360 without any debugger, 291 of them inside that window, on two machines. So the leaving script is not changed for it. Not measured: Android, a visible Chrome, the real build of v1, and what in DevTools causes it. The move tests can meet it: a move test that hangs blank is run again alone before it counts.

**Stylesheet that did not arrive.** Before it starts, a page whose stylesheet has no readable rules is loaded again, once: a mark in `sessionStorage` prevents a second time and goes when a page starts with all stylesheets. Without `sessionStorage` it starts as it is. A failed stylesheet is not a missing `sheet`: Chrome keeps one whose rules cannot be read, Firefox one without rules (measured). Chrome and Firefox run the page's modules only after all stylesheets have ended; WebKit's source does not make them wait, so the page waits for `load` when one is missing. This also serves an ordinary visit on a bad network; if the network is gone at that reload, the visitor sees the browser's error page instead of a page without styles.

**Open page of v1.** Such a tab notices the move by itself. Every build of v1 asks `/_app/version.json` at intervals (30 seconds in the build of production) and shows its own notice "Nova versão disponível" with the button "Recarregar" when the version differs from its build; v2 answers that address with `{"version":"v2"}` (requirement "Addresses of v1"). The button loads the page again, which is then v2; in the builds since 2026-08-24 it first sends "KILL" to the worker, which the worker of v2 ignores, and waits 1.5 seconds. Without this answer v1 got the error page there and never noticed. Limit: v1 loads the code of that notice only when it is needed, v2 does not have the file and the stores of v1 are gone, so it comes from the browser's HTTP cache, where the v1 worker's installation put it for a year. A browser that dropped it (phones do) shows no notice, and the tab stays on v1 until its user loads it again. Accepted.

Alternative considered: the own worker asks the pages as `leaveV1.js` does and loads the silent ones again. Rejected: it becomes active only after it has fetched its files, seconds after the page started, when a session can already run; a page of v2 whose thread is busy for a second would be loaded again and lose it (shown in Chrome with a blocked page). `leaveV1.js` asks at the very start of a visit, where nothing can be lost.

In a browser that has no module workers, step 4 fails and `leaveV1.js` stays. It answers no requests, so everything works except the share target, which exists only in Chromium, and received files are kept in memory with the limit of change 4a, D5.

`/service-worker.js` is served without an end date. While v1 answers from its store, no page of v2 loads, so the browser's own check of this address is the only way to reach such a visitor, and nobody can tell when the last one has returned.

An open v1 tab with a running transfer loses it when another tab triggers the move. Accepted: it happens once for each browser.

Alternatives considered: `Clear-Site-Data` on the page never reaches a browser whose worker answers from its store. Serving nothing at the v1 address does not work either: a browser keeps its worker when the check for a new one fails.

### D9. Routes and headers

| Route | Answer | Cache |
|---|---|---|
| `GET /` | page | `private, no-cache`, set by templstack |
| `/_templstack/…` | runtime, style, worker | hashed: a year; worker: `no-cache` |
| `/static/<hash>/…` | scripts, font, icons, images | a year, `immutable` |
| `GET /manifest.json`, `/robots.txt`, `/service-worker.js` | as named | `no-cache` |
| `GET /qr?c=NNNN` | SVG | `no-store` |
| `GET /downloads/{file}` | client program | `no-cache` with `ETag` |
| `GET /share`, `/share/` | 302 to `/` | `no-store` |
| `POST /web-share-catcher/` | 303 to `/?shared=failed`; the body is read and dropped, at most 100 MiB and with a read deadline, because Chrome reports a reset connection when the server answers a large post without reading it | `no-store` |
| `/__download__/…` | 404; only a service worker answers this address | `no-store` |
| `GET /worker/downloads.js` | the module that the service worker imports, only where the page registers a worker | `no-cache` |
| `/ws`, `/health` | change 1 | change 1 |
| other | error page of the route tree, 404 | `no-store` |

**Relative imports.** `ui.Files` puts one hash over all files of the set into the path: `/static/<hash>/js/feed.js`. `import "../js/feed.js"` stays inside this directory. This is stronger than a build identifier in the path: the address changes exactly when a file changes. In development templstack uses plain addresses with `no-cache`.

All modules are imported statically, so an open page needs no file later, when the server may have another build.

**Policy:**

```
default-src 'none'; script-src 'self' [G]; style-src 'self'; img-src 'self' data: [G]; font-src 'self';
connect-src 'self' <ws origin> https://api.ipify.org [G]; worker-src 'self'; frame-src 'self'; manifest-src 'self';
base-uri 'none'; form-action 'self'; frame-ancestors 'none'
```

- `[G]` stands for the hosts that Google names for Analytics without advertising features, and is present only when analytics is on: scripts from `www.googletagmanager.com`; images from it and `*.google-analytics.com`; connections to both and to `*.google.com`.
- The WebSocket origin is written out (`wss://` and the host of the request), because older Safari versions do not count it as `'self'` [U]. A host with characters outside letters, digits, `.`, `-`, `:`, `[` and `]` is left out.
- Nothing needs `'unsafe-inline'`: templstack runs under `script-src 'self'` and `style-src 'self'` as documented, our scripts set styles through the style object, and templates write no `style` attribute.
- `frame-src 'self'` is for the hidden iframe that begins a download: without it Chrome and Firefox block the iframe (measured). `frame-ancestors 'none'` stays, because the answer of the service worker carries no policy. The desktop app needs no frame, and its policy does not change.
- Downloads from object URLs (without a service worker) and WebRTC are not covered by any directive here.
- No Trusted Types: the script of Google Analytics is not written for them. Our scripts use no HTML sink, which a Go test checks (`innerHTML`, `insertAdjacentHTML`, `outerHTML`, `document.write`).
- `Strict-Transport-Security` is left to Cloudflare, where TLS ends.

The headers are set by one wrapper before the inner handler runs. It passes the same `ResponseWriter` on, because the WebSocket needs to take over the connection.

**Origin.** One function returns scheme and host of the request, with `https` when TLS or `X-Forwarded-Proto: https` is present. The page gets it as `ShareLink` base, `/qr` uses the same function, so both links are equal. A client that lies about these headers changes only its own QR code. No configuration is needed.

### D10. QR code

`rsc.io/qr` v0.2.0: pure Go, no dependencies, by an author of Go, 57 KB of source, BSD licence. It gives the size and the colour of each module. `qr.go` writes one `<path>` with a run for each row, about 30 lines. The library uses one fixed mask. This is allowed by the standard; a test decodes the code of all lengths of origin we use.

The last release is from 2018. The standard has not changed since, and the code is small enough to copy if it ever breaks.

Alternatives considered: `skip2/go-qrcode` has no releases and brings PNG drawing. An own encoder is about 300 lines of error correction with nothing to gain. A script in the browser would add code to every page load for one screen.

### D11. Client programs

`internal/downloads` embeds its directory `files/`. Git holds only a `README.md` there, so the package compiles without any program. The handler knows the four names, answers through `http.ServeContent`, and uses the build identifier as `ETag`. `Available()` returns the names that are present, and the install sheet lists these.

`scripts/build-clients.sh <dir>` is the one place that knows which program becomes which file. It builds `cmd/drop` and `cmd/desktop` for both systems when the directory exists, with `-H windowsgui` for the desktop app on Windows, and stops on the first error. The Dockerfile and `make clients` call it.

`.gitignore` lists `internal/downloads/files/*` with an exception for the `README.md`.

### D12. Build and development

**Committed:** `*_templ.go`, `routes_templstack.go`, `styles_templstack.css` and `.go`, `daisyui.mjs`, `daisyui-theme.mjs`, the font, icons and images. **Not committed:** `.templstack/`, `.templstack-*.tmp`, client programs, `bin/`.

So the image build is `go build` alone. Alternative considered: `templstack generate` and the Tailwind program as a stage of the Dockerfile. Rejected: templstack is made for committed output, and the stage would add a download of 100 MB and a source of failure to each deployment. The price is a file that somebody forgot to generate; `make vet` finds it.

```dockerfile
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG BUILD_SHA=dev
ENV CGO_ENABLED=0 BUILD_SHA=$BUILD_SHA
RUN scripts/build-clients.sh internal/downloads/files
RUN go build -trimpath -ldflags "-s -w -X drop/internal/build.Version=$BUILD_SHA" -o /server ./cmd/server

FROM scratch
COPY --from=build /server /server
ENV PORT=4321 DROP_CLIENT_IP_HEADER=CF-Connecting-IP
EXPOSE 4321
CMD ["/server"]
```

- `.dockerignore` lists what may enter: `go.mod`, `go.sum`, `cmd`, `internal`, `scripts/build-clients.sh`. Client programs of a local build stay out.
- No CA certificates and no time zones are needed: the server opens no connection.
- `DROP_CLIENT_IP_HEADER` is in the image because the workflow changes only the image of the service. A variable in the stack would need a step by hand before the first rollout, and without it all users would share one address and one rate limit.
- `.gitea/workflows/deploy.yml` fits as it is.
- `scripts/build-clients.sh` is written for POSIX `sh`. The Alpine image has neither bash nor Git.
- `go mod download` runs without credentials. The public Go proxy answered for `github.com/yspoof/templstack` at commit `107f278ec850` on 2026-12-25. Task 1.1 checks the pinned commit in an empty container. If the module becomes private, the way out is `go mod vendor` with the directory `vendor/` in the repository: neither the workflow nor the runner needs a secret then. A build secret for the Go proxy settings would work too, but it changes the workflow and needs Git in the build image.

| Target | Does |
|---|---|
| `make generate` | `go tool templstack generate internal/web` |
| `make vet` | as before, plus generating again; fails when a generated file differs afterwards from before |
| `make clients` | `scripts/build-clients.sh internal/downloads/files` |
| `make dev` | `go tool templstack dev ./cmd/server` on port 4321, no time limit |
| `make test-web` | target of change 4a, plus `internal/web/pagetest` |

All go through `scripts/run.sh`. The Tailwind program is downloaded at the first `make generate` on a computer, with a checked hash. In development templstack refuses host names that are not local; `TEMPLSTACK_DEV_HOSTS` adds the name of a tunnel, which `README.md` explains.

### D13. Styles, font, analytics

- daisyUI components: `btn`, `menu`, `input`, `toggle`, `radio`, `progress`, `badge`, `loading`, `alert`. Sheets are plain `<dialog>` elements with utility classes (from the bottom on a phone, centred otherwise), not daisyUI's `modal`. The themes `light` and `dark` get the colours of the mockup. Its extra tones (muted text, control borders, soft backgrounds) are theme variables beside them. `dark --prefersdark` follows the system.
- One breakpoint, 900 pixels, as `wide:`.
- Font: Open Sans as one variable `woff2` with weights 400 to 700 and the Latin subset. The file of v1 has weight 400 only, and the mockup uses 600 and 700. Text is shown in the system font until it is loaded.
- Icons: one SVG sprite in the set, from the paths of the mockup.
- `analytics.js` loads `gtag.js` after the code was removed from the address, and sets `page_location` to the origin and `page_title` to `Drop`. Google's "enhanced measurement" sends the address of clicked links and names of downloaded files by itself. A link in a received text is content, so it has to be off in the settings of the Analytics property. The page cannot do this. The owner switches it off, and the check after the rollout confirms it. The same holds for the detection of "user-provided data", which looks for e-mail addresses on the page; the script also denies `ad_storage`, `ad_user_data` and `ad_personalization` before `config`.

### D14. Differences from the mockup

| Mockup | Here | Reason |
|---|---|---|
| `aparelho`, `Criar um código`, `Desconectar`, `Tirar da lista`, names of states | Words of the catalog: `dispositivo`, `Gerar um código`, `Sair da sessão`, `Remover`, the states of the CLI | Owner's decision: one wording for all clients |
| State `Cancelado` | A cancelled download is an offer again, a cancelled own item leaves the list | That is what `stop` and `remove` do |
| `Oferecer de novo` | Not present | A failed own item stays offered, and the receiver can pull it again. A declined one returns with the next device |
| Icon of the other device (phone or computer) | One neutral icon | The protocol does not carry the kind of a peer |
| Text shown in 2 lines | Complete text, shortened after 12 lines with `Mostrar tudo` | From mockup A, as the owner asked. A text can have 16 KiB |
| `Mostrar mais` | Only rows in view are drawn | D4 |
| No way to download again | `Baixar de novo` | A deleted file comes again from the other device while it still offers it |
| Question about unsaved files when leaving | None | A finished file is in the downloads folder already |
| Everything disappears after a disconnect | Trays stay when the other side ended | Received texts would be lost |
| Name of up to 32 characters | 40 | Limit of change 1 |
| Tabs of a phone show the count of finished files | While something runs, the tab shows the speed; the count and the bytes are in the summary of the open tray | The tab has room for one short line |
| `1,3 de 3,2 GB`, steps of 1,000 | `1,3 GB de 3,2 GB`, steps of 1,024 | `internal/text` already writes it so for the CLI |
| Reminder after 10 uses | 25 opens | Owner's decision |
| No notification setting | Added to `Configurações` | New feature |
| Home without items | A line above the two halves when items wait | Shared files |
| Badge of 13 pixels | 14 | Readable text |

### D15. Tests

- **Go, without a browser:** pages through `ui/uitest` (texts, labels, all screens present, `data-texts`), routes, headers and policy, QR code, manifest, downloads with ranges, addresses of v1. Colours: the contrast of the theme pairs is computed from the values in `app.css`.
- **Pure modules:** the harness of change 4a runs `sessionState`, `trayModel`, `rowWindow`, `format` and `toasts` in headless Chrome.
- **Interface with a scripted feed:** `web.New` with another entry script, which gives `start` a feed that the test drives. This covers every state of the mockup without a network, 5,000 items, and an engine without browser parts.
- **Speed:** `Emulation.setCPUThrottlingRate` 4, and the processor time of each task of the main thread from a trace of Chrome. The rule is no task above 100 ms of processor time while a folder of 5,000 files is opened and scrolled and progress arrives, and at most 100 rows plus the focused one in the document at every moment. The page is loaded again before each try, so the first opening is what counts; a failed try is repeated once; a try in which no task was observed fails. Wall time is only logged, because it depends on the load of the computer. This misses time that the main thread spends blocked on other threads.
- **End to end:** the real server, the browser engine, and a Go engine as the peer: host, join by link and code, both directions, text, folder, `Baixar todos`, cancel, reconnect, leaving, reload, `Baixar de novo`, a download cancelled in the browser. The page runs with its real service worker and its real policy, and the files are read from the download folder of the browser.
- **Move from v1:** `testdata/v1/` holds a page and a worker with the install, activate and fetch code of v1. One profile and one origin: first the old files, then the new server. One case holds back every script of v2 except `answer.js` for 10 seconds.
- **Sizes:** 380 by 800 and 1280 by 800 for all flows, 320 by 568 for layout. Chrome's accessibility tree is read for names of controls.
- Pictures of all mockup states in both schemes are written to `.tmp/shots/` for a check by eye.

The browser tests need `DROP_WEB_TESTS=1`, as in change 4a.

## Risks / Trade-offs

- [templstack changes often and has no releases] → One pinned commit for library and tool. The page uses signals, handlers, references, `Keep`, `Dispatch`, `DetailOf`, `ui.Files` and the worker, nothing else.
- [The structured details are not released yet, and their signatures can change] → All code that uses them is in `shell.go`, `shell.js` and the handlers of the templates. This work starts when the commit is announced. The groups 1 to 3 of the tasks use the newest commit of the main branch, and the pin is raised once.
- [The move from v1 cannot be repeated once it went wrong for a visitor] → Tested with the real v1 build before the first push to `main`, in Chrome, Firefox and Safari. `leaveV1.js` can be changed later, because it is served with `no-cache`.
- [Files that change at any place get a new address for the whole set, about 300 KB] → Accepted: one deployment means one download of this size.
- [A streamed download ends with the page, the link or the worker, and starts again from 0] → The page asks before it is closed, says on phones to keep the screen open, and says in the row what happened. See change 4a, "Risks / Trade-offs".
- [A new version waits for its worker while a tab downloads] → Accepted: only the stored files of the build and the share target are of the older version until then, and pages come from the network.
- [Browser and system decide about hidden pages on phones, so the notification is not reliable there] → The page says to keep the screen open during a transfer on a phone. iOS shows notifications only for installed apps.
- [Analytics hosts may change, and the policy then blocks a request] → Only the measurement is affected.
- [The same texts exist as functions and as templates with places] → Both are in one package, and the reasons come from one function.
- [A visitor of v1 loses statistics and name] → Same decision as for the CLI in change 3.
- [All screens are in the first answer, so the markup is larger than for one screen] → Text compresses well at the proxy, and no step needs a request.
- [The v1 desktop app is a window that loads the production address] → After the rollout it shows v2 as a web page, and the desktop app of change 5 is offered under `Instalar o Drop`.
- [Any website can post a form with files to the share address, because the worker cannot tell it from a share of the system] → The files are stored on this device only, at most 500 and 4 GiB, and deleted after 24 hours. The home screen shows them before anything is sent, and one action discards them. They reach another device only after the user connected to one.
- [Files added this way could be overlooked and sent to the next device] → The number stands above the two ways to connect, and `Enviando` lists each file by name.

## Migration Plan

v2 goes to `main` when all five changes are done, so the production image always holds all four client programs. Images for development and tests are built without the missing ones.

1. Before the merge: build the image locally, start it, run the check list of group 9 in tasks.md, and test the move with the real v1 build on the same address.
2. The Swarm service has one replica (confirmed by the owner). Check once that its update order is `stop-first`, the default of Swarm.
3. The owner switches off "enhanced measurement" and the collection of "user-provided data" in the Analytics property. The second one scans the page for e-mail addresses, and a received text is on the page.
4. Merge into `main`. The workflow builds and rolls out.
5. Checks after the rollout: `/health` shows the commit, all four downloads answer, and neither a click on a link in a received text nor a received text with an e-mail address causes a request to the analytics service.
6. v1 clients: browsers move by themselves. The v1 CLI and the v1 desktop app get `unsupported` or show the web page; the download links point to v2.

**Back to v1:** the workflow with the last v1 commit, or `docker service update` with its image. Browsers that moved have the v2 worker at another address and no v1 store, so they load the v1 page from the network, and v1 registers its worker again. The stores `dropWeb-*` are deleted by the v1 worker.

## Open Questions

- The exact number of rows and pixels at which a text is shortened. It changes one constant and is settled by looking at the pictures.
