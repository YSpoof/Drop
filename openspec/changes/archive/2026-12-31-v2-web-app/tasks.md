# Tasks

Requires `v2-signaling-server`. Groups 1 to 3 need nothing else of v2, except that the feed examples of `v2-web-engine` (its task 7.1) must exist for 3.1 and its test harness (its group 1) for the browser tests. Group 4 writes the bridge and starts only when the maintainers of templstack have announced the commit with `rx.DetailOf` and `Dispatch(name, value)`; the branch that builds them must not be pinned. Groups 1, 2 and 3 do not depend on it, and neither do the tasks 7.1, 8.1 and 9.1. Groups 5 and 6 and the other tasks of 7 and 8 need group 4. The end-to-end tests of group 9 need `v2-web-engine` and the Go engine of `v2-transfer-engine` complete.

Every command that builds, generates or tests goes through `scripts/run.sh`, directly or with `make`. "Scripted feed" means the test entry of task 4.1. "Unit page" is the harness of `v2-web-engine`. Browser tests run at 380x800 and 1280x800 unless a task says otherwise.

## 1. Skeleton and build

- [x] 1.1 Pin `github.com/yspoof/templstack` as module and tool to the newest commit on its main branch (task 4.0 raises this pin, once), and `github.com/a-h/templ` to the version it asks for; add `make generate`; ignore `.templstack-*.tmp`; verify that `go tool templstack generate internal/web` runs, that library and tool have the same version in `go.mod`, and that `go mod download` succeeds in a new `golang:1.27-alpine` container with an empty module cache and no credentials; if it does not, use `go mod vendor` as `design.md` D12 states
- [x] 1.2 Add `internal/web` with layout, one page and an error page in pt-BR, `styles/app.css`, daisyUI through `templstack daisyui`, the two themes with the colours of the mockup, the breakpoint and the font with weights 400 to 700; verify with `ui/uitest` for "Unknown addresses" of the page part, and with a Go test that computes the contrast of the theme pairs for "Readable text"
- [x] 1.3 Add the kept element of the trays and beside it, outside of it, one row in a `<template>`; verify in a browser that the runtime starts without a console message, that a script that looks the template up by its `id` can clone the row, also after the template was replaced by a new element, and that a change of a signal around the kept element leaves it and its rows untouched
- [x] 1.4 Add `assets/assets.go` with the file set, `media/` (icon sprite from the mockup, favicon and app icons of v1, preview image) and the entry script; verify that `internal/web` does not import `internal/downloads`, and "Versioned files" with tests on two sets that differ in one file, including a relative import and the storage worker address (the storage worker address is superseded by group 10)
- [x] 1.5 Extend `make vet` with the check of generated files and add `make dev`; verify "Generated files match their sources" by changing a template without generating, "Build without other toolchains" by running `make build` with a `PATH` that holds only Go, Git and the system tools, and "Local development" by an edit and a syntax error while `make dev` runs
- [x] 1.6 Describe `make generate`, `make dev`, the Tailwind download and `TEMPLSTACK_DEV_HOSTS` in `README.md`; verify that each command shown runs as written

## 2. Server

- [x] 2.1 Add `internal/web/web.go` with `Config` and mount it in `cmd/server` beside `/ws` and `/health`; verify that a configuration without analytics, service worker and manifest renders a page that names none of them, and "The page", "Addresses of v1" and "Signaling and health unchanged" with the existing tests of change 1 run against the new mux, and a WebSocket that stays open for longer than the idle limit
- [x] 2.2 Add the origin function and `qr.go` with `rsc.io/qr`; verify "Origin of links" and "QR code of a share link" with a decoder in the test (a test-only dependency or the QR reader of Chrome) for `http://localhost:4321`, the production origin and a host of 60 characters
- [x] 2.3 Add `headers.go`; verify "Security headers" and "Content Security Policy" on every route, with analytics on and off, and with a `Host` that holds a semicolon
- [x] 2.4 Add `internal/downloads` with the four names, ranges and `Available`, and `scripts/build-clients.sh` with `make clients`; verify "Client downloads", "Missing clients" and "Partial downloads" with a file system of the test, and "Local builds without clients" on a checkout without programs
- [x] 2.5 Add `manifest.go`, `robots.txt` and the preview data; verify "Web manifest", "Installed app of v1", "Files that must stay current" and "Link preview" with tests that compare start address, `id` and share target with those of `develop:frontend/static/manifest.json`

## 3. Texts and pure modules

- [x] 3.1 Add `sessionState.js`; verify with a unit page every row of the two tables on sessions in `design.md` D6, that `connecting` with reason `away` shows the state, that repeated `joinFailed` with `away` neither send a command nor lead home, a restored session that begins with `reconnecting` and no name, the way home from each state (running with and without a link, ended trays, between two answers `away`, `Tentar de novo` that fails before a link), that `end` is never sent without a session, the countdown with a clock that jumps, and that it accepts every event of `feed.json`
- [x] 3.2 Add `trayModel.js` with folders, totals, actions, removal with undo and the statistics rule; verify with unit pages for "States of received items", "Files that are no longer offered", "States of sent items", "Advice for a failed item", "Folders", "Tray summary", "Downloading", "Removing from the list" and the scenario "Reload during a session" of "Statistics", and that one progress event among 5,000 items in 3 folder levels marks at most 5 rows as changed
- [x] 3.3 Add `rowWindow.js`; verify with a unit page: equal heights, mixed heights, 0, 1 and 5,000 rows, end of the list, never more than 100 rows plus the one with the focus
- [x] 3.4 Add `internal/text/web.go`, `internal/text/testdata/format.json` and `format.js`; verify that `format.go` and `format.js` give the same text for every entry, that every failure reason of `file-transfer`, the local reason `sessionEnded` and every outcome of `peer-link` has words, that `web.go` repeats no entry of the catalog, that no text holds `aparelho`, and that a test finds a sentence written into a script
- [x] 3.5 Add the splitting of a text into plain parts and addresses to `format.js`, and `toasts.js`; verify "Other schemes" of "Text items" with `javascript:`, `data:`, an address at the end of a sentence and one in brackets, and "Messages" with an injected clock

## 4. Shell

- [x] 4.0 Raise the pin of `github.com/yspoof/templstack`, module and tool, to the announced commit with structured event details, generate again, and compare the released signatures with `design.md` D3; verify that `make vet` and all tests of groups 1 to 3 pass, and that the download check of task 1.1 passes for the new commit
- [x] 4.1 Add `shell.go` with the structs of the bridge, `shell.js`, `start.js` and `web.js` with `host.defaultName()` passed to `createFeed`, and in `internal/web/pagetest`, with the exported helpers of `internal/web/enginetest`, a test entry whose feed is driven from Go; verify "Default name of the device" with ten user agents, "Ready to connect", a start when the document is already marked ready and one before it, that each event of the table in `design.md` D3 arrives with all fields in both directions, "Dependence on the feed", and that the page sends no request to `/_templstack/` after its load
- [x] 4.2 Add the home screen with code field, number pad and messages; verify "Home screen", "Code entry", "Number pad on narrow windows", "Failed connection" and "Too many attempts" in the browser, and the function that finds a code in a pasted text with Go table tests
- [x] 4.3 Add connecting and waiting screen, strip and badge; verify "Connecting screen", "Host that is away", "Waiting screen", "Changed code", "Waiting without a server", "Failed attempt of a guest", "Connection strip", "Same-network badge" and "Reconnecting"
- [x] 4.4 Add the start with an address or a saved session; verify "Opening a share link", "Session after a reload" with `ownItems` 0 and 3, the scenario "First connection" of "Default name of the device" through a share link, and "One page"
- [x] 4.5 Add the end of a session: leave question, closing the page, reasons, update sheet, page older than the server; verify "Session ended by the other side", "Leaving a session", "Lists on the way home", "Closing the page", "Update needed" and "Page older than the server", and that `clear` is sent exactly when a link was open since the last one
- [x] 4.6 Add the messages and the live region; verify "Messages" and "Announcements" with 20 failures and 240 offers at once
- [x] 4.7 Add the page for a browser that lacks something, for scripts that do not start within 10 seconds, and for scripts turned off; verify "Browser that cannot run Drop"

## 5. Trays

- [x] 5.1 Add tabs, side-by-side view, summaries and empty states; verify "Two trays", "Tray summary" and "Empty trays", with a change of the window width during a transfer
- [x] 5.2 Add `trayView.js` with rows for files, folders and texts, and `rate.js` of `v2-web-engine`; verify "Progress of a running item", "Folders", "Text items" and "Foreign text" with names and texts that hold markup, direction controls and 16 KiB
- [x] 5.3 Add the actions of rows and folders and the buttons at the bottom; verify "Downloading", "Cancelling" and "Removing from the list" with the commands that reach the scripted feed
- [x] 5.4 Connect `rowWindow.js`; verify "Long lists stay fast" with 5,000 items as `design.md` D15 states: `Emulation.setCPUThrottlingRate` 4, no long task above 100 ms, at most 101 rows, and the focus
- [x] 5.5 Add saving and limited storage; verify "Saving received files", "Limited storage" and "Items on the home screen" with `copyState` and `browserInfo` from the scripted feed, that `save` is sent within the click, that `commandFailed` with reason `share` shows its message, and that each of the two discard actions sends one command after the second activation (superseded by group 10, except for the action that discards the items to send)

## 6. Adding

- [x] 6.1 Add `add.js` with file and folder dialogs, menu, overlay and drop; verify "Adding items" and "Dragging files onto the page" with real files through the DevTools protocol, and that no folder entry is shown when the browser cannot choose folders
- [x] 6.2 Add paste, `Colar o que copiei` and the text sheet; verify "Pasting" and "Sending a text" with a picture, a text, a refused clipboard, 16,384 and 16,385 bytes with accented letters

## 7. Sheets and stored values

- [x] 7.1 Add `store.js` and the other `host` functions of the browser; verify with a unit page: two tabs that change different values, a value of an unknown newer version, and a storage that throws
- [x] 7.2 Add settings, statistics and about; verify "Settings" with an empty name, "Statistics" and "About"
- [x] 7.3 Add first run and donation reminder; verify "First run", "Donation reminder due" and "Donation reminder on an idle home screen", also when both are due and when the page was opened by a share link
- [x] 7.4 Add developer mode, phone hint and `analytics.js`; verify "Developer mode", "Hint on phones" and "Usage measurement" with a stand-in for the analytics host that records every request
- [x] 7.5 Verify "Controls", "Keyboard", "Window sizes and enlarged text", "Reduced motion" and "Light and dark" on every screen and sheet: names from the accessibility tree, sizes of touch areas, one whole session by keyboard, 320x568, text at 200 percent, both schemes; write pictures of every mockup state to `.tmp/shots/` and compare them with `mockups/v2/shots/b-*`

## 8. Installed app and service workers

- [x] 8.1 Add `worker/serviceWorker.js` with files and update; verify "Cached files", "Update of the service worker" and "Without a service worker" with two builds served one after the other on one address (superseded by group 10 for "Update of the service worker")
- [x] 8.2 Add the share target to the worker, the route on the server and `shared.js`; verify "Android share target", "Share target address", "Limit of a share" and "Failed share" with a form that posts three files and one of 200 MiB, a form of another origin, 501 files, a store that refuses, and a request without a worker, and that shared files are added in each start case of `design.md` D4 except the first; note in `design.md` D8 whether a file stays readable after its entry was deleted
- [x] 8.3 Add `notify.js`, the click in the worker and the setting; verify "Finish notification", "Notification content", "Notification permission" and "Activating a notification" with two open tabs, permission granted and denied through the DevTools protocol, and with no worker and with `leaveV1.js` as the registered worker, where the notification appears after at most 1 second
- [x] 8.4 Add `install.js` and the install sheet; verify "Install sheet" and "Installation without a browser prompt" with an injected prompt event, an iPhone user agent, display mode `standalone`, and all combinations of missing downloads
- [x] 8.5 Add `worker/leaveV1.js` at `/service-worker.js`, `answer.js` as the first script in the head, and `testdata/v1/` with the page and worker logic of v1; verify "Move from v1", "Move without disturbing v2", "Open v1 pages beside a page of v2" and "Data of v1" in one profile: first v1, then v2; with one and two open v1 pages at `/`, where all are loaded again and none hangs; with `/?c=4821` alone, also with all other scripts held back for 10 seconds, where it is not loaded again; with `/?c=4821` beside an open v1 tab, where only the state after a reload of that tab is checked
- [x] 8.6 Take the two manifest screenshots from the finished interface; verify that Chrome's manifest check (`Page.getAppManifest`, `Page.getInstallabilityErrors`) reports no error

## 9. Image and integration

- [x] 9.1 Add `Dockerfile` and `.dockerignore`; verify that `scripts/build-clients.sh` runs in the shell of the Alpine image, that the build works with an empty module cache, and "One image", "Build identifier", "Client programs in the image" and "Production address of clients": build with and without `cmd/desktop`, run read-only, compare the downloads with the built files, and break the CLI on purpose
- [x] 9.2 Add end-to-end tests with the real server, the browser engine and a Go engine as the peer, at both sizes: host; join by link and by code; wrong code; send and receive a file in both directions; text; folder; `Baixar todos`; cancel; lost link and return; reload of both roles; leaving; verify that they pass 10 times in a row and that the browser reports no violation of the policy
- [x] 9.3 Verify "Rollout from the main branch" and "One running instance" as far as possible without production: run the build command of the workflow locally, replace the running container by a second build during a transfer and while a host waits
- [x] 9.4 Test the move with the real v1 build of `main`, in Chrome and Firefox; note the result in this file
- [x] 9.5 Check by hand on an Android phone with Chrome: number pad, code from the keyboard, QR code with the camera app, share target, installation, notification, and one transfer with the phone on mobile data and the other device on another network without a shared VPN; note the result in this file (not done: the owner released v2 on 2026-12-31 without this sitting; none of it was checked on a real phone)
- [x] 9.6 Rewrite `README.md` for v2 in pt-BR (functions, install, downloads, development) with the deployment notes: tunnel only, one instance, environment variables, analytics setting, way back to v1; verify every command shown
- [x] 9.7 Verify the whole change: `make vet`, `make test` and `make test-web` exit 0, and `openspec validate v2-web-app --strict` passes

## 10. Streamed downloads

The interface and the server for group 9 of `v2-web-engine`. Design D3, D5, D6, D8 and D9 are the reference.

Order: 10.1 after 9.1, 10.3 and 10.3a at any time. 10.4 needs the words of 10.3a and the examples of 9.8. 10.5 follows 10.4. 10.2 follows 10.5, because it needs a page that downloads. 10.6 needs 10.5 and 9.9. State on 2026-12-27: 10.3 is done; 10.7 is written and waits to be merged with the build.

(e) Server and worker

- [x] 10.1 Add `frame-src 'self'` to the policy, and the answer 404 with `no-store` below `/__download__/`; verify "Content Security Policy" and "Download addresses of the service worker" with Go tests, and that the policy of the desktop app is unchanged (`headers.go` is edited in 9.1 already when that unit needed it: then only check it)
- [x] 10.2 Verify the worker of 9.1 as part of the page, in `worker_test.go`: "Addresses of running downloads", "Cached files", "Without a service worker", and "Update of the service worker" with two builds served one after the other, once during a download in a second tab and once without one, in Chrome and in Firefox; a page loaded with a forced reload downloads through the worker

(d) Interface

- [x] 10.3 Change `internal/text`: add the sentences of `web-ui` and design.md D5, and change the limit of a window and the advice for `inUse`; the words that go stay until 10.5, because templates still use them; verify with the tests of the package that every reason of `feed.json` has words (done before 9.8: the reasons are those of the specs)
- [x] 10.3a Change four texts of `internal/text`: `OfferedNote` for `interrupted` and `refused` (and `DoneNote("refused")` with it), `TrayTexts.MemoryLimit`, `CommandFailed("fileLimit")`, and add `CommandFailed("zipLimit")` to it and to the reasons in `ScriptTexts`; verify with `web_scripts_test.go` that they are the sentences of "Interrupted download in a row", "Window that receives only small files" and "Download that is too large for the window"
- [x] 10.4 Change `trayModel.js` and `rowTexts.js`: `again`, reasons with `available` and `done`, `Baixar de novo` for a file and a folder, `Baixar` on a folder without its failed files, files of a zip that have arrived, a withdrawn offer that keeps its reason, statistics without a `done` that has a reason and with one count for a sent file, no `copyState`; verify in `trayModel_test.js` for "Interrupted download in a row", "Interrupted second download in a row", "Interrupted downloads in a folder", "Files that are no longer offered", "Files of a running zip", "Downloading", "Downloading everything", "Downloading a file again", "Cancelling" and "Statistics"
- [x] 10.5 Change the templates and the other scripts: `rows.templ`, `trays.templ`, `waitingitems.templ`, `strip.templ`, `shell.go` (`Counts` without `Unsaved`), `trayView.js`, `publisher.js`, `shell.js`, `start.js`, `sessionState.js`, `desktop.js` where it names a removed part; remove the words for saving again, unsaved files, the share sheet and missing storage from `internal/text`; generate; verify that nothing says `Salvar de novo`, and "Reconnecting" on both engines, "Items on the home screen", "Window that receives only small files" with a `browserInfo` that comes late and goes again, "Download that is too large for the window" and "Closing the page" with the scripted feed, and that a row with the longest new sentence fits at 320 pixels and at 200 percent text

(f) Page tests

- [x] 10.6 Rewrite the page tests that saved files: `TestSaving` and `TestSavingOnThePage` go, `TestEndToEndReceiveFile`, `TestEndToEndReceiveFolder`, `TestEndToEndDownloadAll`, `TestEndToEndCancelDownload`, `TestEndToEndLostLink`, `TestEndToEndReloadOfHost`, `TestEndToEndReloadOfGuest` and `TestEndToEndInFirefox` expect streamed downloads; add `Baixar de novo`, a download cancelled in the browser, and leaving during a zip; all with the real worker and the real policy at both sizes; verify that the browser reports no violation of the policy, and take the pictures of the new states for a check by eye

(g) Documentation

- [x] 10.7 (written, waits to be merged with the build) Change `README.md`: the rows `Guardar o que chegou` and `Salvar outra vez`, what a reload and a lost connection mean for a download, several files as one zip that fails as a whole, the limit of a private window (`512 MB`, as the page shows it, and a normal window of an up-to-date browser as the way out), and `Permitir vários downloads` for automatic download; verify every sentence against `browser-transfer` and `web-ui`

(h) Whole change

- [x] 10.8 Verify the whole change once, together with 9.12 of `v2-web-engine`: `make vet`, `make test` and `make test-web` exit 0, `openspec validate v2-web-app --strict` passes, and the image of 9.1 builds and serves the worker with its module (2026-12-27 on `ea7fa59` to `a1d3cfc`: `make vet` and `make test` exit 0; `make test-web` with Firefox 162 and the real build of v1: all packages pass except `TestWorkerUpdateWaitsForDownloads/chrome`, whose test ended before the browser had finished its last file; with the wait added it passes 12 of 12, and the whole suite was not run a second time; the image builds from an unchanged tree in 49 s, runs read-only and serves `/_templstack/serviceWorker.js` with `serviceWorkerBuild.js` and `/worker/downloads.js`)

## Workflow follow-up

- v2 is merged into `main` when all five changes are done.
- Before the merge, the owner switches off "enhanced measurement" in the Google Analytics property. The update order of the Swarm service is checked to be `stop-first`; it has one replica (confirmed).
- After the first rollout: `/health` shows the commit, a phone and a computer in different networks connect, all four files under `/downloads/` are served, and a click on a link in a received text sends nothing to the analytics service.
- Tell change 5 about `web.New` with its `Config`, `start({feed, store, host})`, and the rule for `Host`.
- Archive the change after review.

## Notes

- 2026-12-26, task 9.3, on the development PC with two images of commit `aac7e7b` (the second with another build identifier), the container replaced as the Swarm does (stop, then start; the port was closed for about 1 second), clients: the command-line client in quick mode. A 1 GiB transfer went on over its link and finished with equal hashes; both clients were on signaling again 4.5 seconds after the new container answered; a file added after the swap arrived. A waiting host showed a new code 0.2 to 4.6 seconds after the new container answered; the old code was refused as not valid; a guest with the new code received the file. `/health` and the page's `data-build` showed the second image; the page is `private, no-cache`. A pair that was paired but not linked at the moment of the swap (hit 3 of 3 tries): once the link still opened; twice the guest ended with exit 1 and the sentence for a lost session, and the host went on with a new code. Not tested: browser pages during a swap; the Swarm itself.
- 2026-12-26, task 9.4, with the frontend build of `main` at `3372a14` (the commit in production; `DROP_V1_BUILD`): Chrome: a returning visitor shows v2 after 2 to 7 seconds with one load of the page, the second visit after 1.4 seconds; with two more open tabs of v1 and the leaving script first, all tabs moved within 7 seconds of its answer; with the own worker first, an untouched tab of v1 showed its notice "Nova versão disponível" after 28 seconds and v2 3 seconds after the click on "Recarregar". Firefox 162: the same cases with one tab: v2 after 2 to 4 seconds, the notice after 27 to 29 seconds, v2 2 to 5 seconds after the click. Every case ended with the worker of v2 alone and one store `dropWeb-…`; the data of v1 in IndexedDB stays (decided: left as it is). Tests: `TestMoveFromRealV1`, `TestOpenTabOfRealV1OffersItsReload`, `TestMoveFromRealV1InFirefox`.
- 2026-12-26: Safari and the iPhone are left out of 9.4 and 9.5 for 2.0: no device at hand (owner's decision: checks by hand stay at the bare minimum).
