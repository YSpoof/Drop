# Design

## Context

This change is number 5, the last one. The house rules are in change 1, `design.md` D1. The engine and its events are in change 2, D12. The feed between engine and page is `session-feed` of change 4a. The page is `web-ui` of change 4b. Changes 1 to 4b must be implemented first; D15 says which parts can be built before 4b exists. See proposal.md for the motivation.

When this document was written, changes 4a and 4b had their documents but no code. D14 lists the parts of them that this change builds on.

Measured in a spike (branch `orch/v2/droppath-spike`, `spike/droppath/`) with Chrome 159 on Linux, headless and in a window on a virtual X11 display:

- `DOM.getFileInfo` over the DevTools pipe returns the real path of dropped files, of files in dropped folders, of the dropped folder itself, and of files in a file input. No flag or permission beyond the pipe is needed.
- For files from file system handles and for `File` objects made by a script it returns an empty string, not an error.
- After a reload the identifiers of the old objects fail.
- The drops were simulated with `Input.dispatchDragEvent`. No real mouse drop was made.

Much of the code exists in SoundSync, a project of the same owner. Nothing in its Windows part has ever run on Windows (`soundSyncV3/docs/windows.md`).

## Goals / Non-Goals

**Goals:**

- One mechanism, the DevTools pipe, for the secret, the navigation, dropped paths, closing, crashes and orphans.
- The engine never depends on the page. A page can be lost and loaded again at any moment.
- One page and one list code for the web and the desktop. Only the module that carries the feed differs.
- Everything testable on Linux without a display, except what the system draws.

**Non-Goals:**

- A webview library, a tray icon, an installer, automatic update, signing, macOS, ARM.
- Sending dropped content that has no path through the local server.
- Keeping the lists of a session across a restart. Only unfinished files continue.
- Marking received files on Windows as coming from the internet. It would belong to the engine, because it concerns the CLI too.

## Decisions

### D1. Packages and files

| File | Content | Lines |
|---|---|---|
| `cmd/desktop/main.go`, `winres/`, `rsrc_windows_amd64.syso` | Calls `desktop.Run`, resources | 40 |
| `internal/desktop/app.go` | `Run(ctx, Options) int`: order of start and end, owns all parts | 400 |
| `internal/desktop/start.go`, `system_linux.go`, `system_windows.go` | The start steps and what they take from the system | 250 |
| `internal/desktop/fallback.go` | The fallback in the default browser: tickets, the tab's presence, its end | 150 |
| `internal/desktop/page.go` | The handler of the page: `web.New` with the configuration of D14 | 30 |
| `internal/desktop/server.go` | Listener, routes, checks, headers, tickets | 220 |
| `internal/desktop/owner_linux.go`, `owner_windows.go` | User of the program behind a connection | 150 |
| `internal/desktop/state.go` | Mirror of the engine state, snapshot, `transfersEnded` | 550 |
| `internal/desktop/feed.go` | WebSocket, queue of the page, commands, workers | 630 |
| `internal/desktop/engine.go` | Engine and session of the app: start, end, `clear`, `hello`, totals | 320 |
| `internal/desktop/messages.go` | Structs of all events and commands, decoding, checks | 450 |
| `internal/desktop/files.go` | Adding paths, dropped batches, added folders, download folder and its `Sink` | 260 |
| `internal/publicip` (shared with the CLI, exists) | Public IPv4 address | 0 |
| `internal/desktop/open_linux.go`, `open_windows.go` | Show in folder, open a folder, open a link, message box | 160 |
| `internal/desktop/menu_linux.go` | Entry in the applications menu (Linux only; Windows has none) | 120 |
| `internal/desktop/window/` | `find_*.go`, `process_*.go`, `crash_linux.go`, `pipe.go`, `window.go`, `guard.go`, `raise_*.go` | 850 |
| `internal/desktop/dialog/` | `dialog_linux.go`, `dialog_windows.go` | 280 |
| `internal/desktop/instance/` | `instance.go`, `foreground_windows.go`. The lock is `internal/filelock` | 170 |

`window`, `dialog` and `instance` know nothing about Drop's engine, server or page. `app.go` connects them.

Code to start from. It is copied and cut down, not imported.

**Rule for copied code.** SoundSync is under the GPL and Drop under the MIT license. The owner allows the use of SoundSync's code here under the MIT license, limited to files that he wrote himself. Nothing that came from another project under the GPL may be copied. Before a file is copied, its comments and history are read for a foreign source. `crashbudget.go` takes its numbers from such a project and stays out: the counter of D4 is written anew. No code of the owner's project `vpn` is used.

| From | Use here |
|---|---|
| `spike/droppath/cdp.go`, `probe.go`, `page.html` (branch `orch/v2/droppath-spike`) | Reading paths, simulated drops in tests |
| `soundSyncV3/internal/browser/cdp.go` | `pipe.go`: calls, events, frames above 4 MiB, a browser that stops reading |
| `soundSyncV3/internal/browser/chrome_linux.go`, `crashpad_linux.go`, `chrome_windows.go`, `chrome_paths.go` | Lookup, process group, crash reporter, job object, inherited handles for the pipe |
| `soundSyncV3/internal/browser/instance.go`, `window.go`, `guard.go` | Finding the window's target, cookie, raising, blocked navigation |
| `soundSyncV3/internal/portal/portal_linux.go`, `portal_windows.go`, and the fake portal of its tests | Dialogs, the parent window on Windows |
| `soundSyncV3/internal/platform/lock_activate.go`, `lock_windows.go` | Socket of the single instance, `AllowSetForegroundWindow` |
| `soundSyncV3/internal/web/security.go` | Order of the request checks and headers |
| `soundSyncV3/cmd/soundsync/winres/` | Manifest and resource description, with the texts and the icon of Drop |

### D2. Start and end

Start, in this order. A failure of steps 1 to 5 and of the first load in step 7 is a fatal error with a native message.

1. Read the arguments. `--version` prints and ends.
2. Check the server address.
3. Take the lock of the data directory, or hand the paths to the running app (D5). Then serve second starts (their paths are kept until the engine exists) and open the configuration (`internal/config`): only the app that holds the lock reads it, so it never starts with the totals of an app that is just ending.
4. Listen on `127.0.0.1:0` and draw the secret.
5. Find and start a browser (D3), or use the fallback.
6. Create the engine and add the paths of the arguments. A download folder that cannot be used is no fatal error. The engine always exists; while the folder cannot be used, its `Sink` answers every item with a write error, and `host` and `join` are refused with reason `folder`. Files can be added all the same.
7. Set the cookie, load the page, count the start for the donation reminder.

End, whatever the cause (window, `quit`, SIGTERM or SIGINT, too many crashes):

1. Close the socket of the single instance, so that a new start waits for the lock.
2. Cancel an open dialog. Send `quitting` to the page.
3. End the session: `bye`, `leave`, `unhost`, at most 2 seconds.
4. Close the engine, and wait for engines that `clear` is still closing (D7). This flushes the unfinished files and records their durable count.
5. Write the totals.
6. `Browser.close`, and after 2 seconds end the process group (Linux) or the job object (Windows).
7. Close the server, release the lock, exit.

**Limit.** These steps have 8 seconds together, counted from the cause. Closing the engine waits for a final step that cannot be cancelled, and on a network drive that is gone it would wait for ever. When the time is over, the app writes the totals it has, ends the process group or the job object of the browser, releases the lock and exits with the code it would have had. `Run` returns and leaves the blocked goroutines behind; `main` then ends the process. What was recorded for an unfinished file stays valid, because the count is written only after the bytes were flushed.

The lock is released by a call and not left to the end of the process: a process with a thread that hangs in the file system can stay for a while after its exit.

8 seconds are less than the 10 that a second start waits (D5).

The browser is closed after the engine, because the user already sees no window and the received bytes matter more. In a normal case the whole end takes less than one second.

### D3. Browser start

The browser gets these arguments and no others:

| Argument | Purpose |
|---|---|
| `--app=data:text/html,Drop` | Window without tabs. The address holds no secret, and the app loads the page over the pipe |
| `--user-data-dir=<data>/browser/<kind>` | Own profile. Chrome accepts the pipe only with one |
| `--remote-debugging-pipe` | The pipe. Descriptors 3 and 4 on Linux |
| `--remote-debugging-io-pipes=<r>,<w>` | The same as inherited handles, on Windows |
| `--no-first-run`, `--no-default-browser-check` | No welcome page, no question |
| `--hide-crash-restore-bubble` | No offer to restore pages after a kill |
| `--window-size=1024,768` | Only when the profile is new, because it overrides the saved size |
| `--class=br.com.lzart.drop` | Class of the window on X11, and its app id on Wayland from Chromium 160 on |

`<kind>` is `chrome`, `chromium` or `edge`: a profile written by one of them is not safe to open with another or older one.

A candidate is probed with `Browser.getVersion` within 10 seconds, and needs version 119, the oldest one that change 4a supports. The probe also decides about cases that cannot be known before: a snap or Flatpak that does not pass the pipe on, or a policy of an administrator that turns debugging off.

Before the start, on Linux, a browser of an earlier run that still holds the profile is ended: `SingletonLock` names its process, and its arguments must contain our profile directory. This is safe because the lock of the single instance is held. Without it, a new browser would hand over to the old one and exit.

**Crash reporter, on Linux.** Chrome's crash reporter needs two rules of its own, or "Own browser profile" and "Drop ends first" do not hold:

- It ignores `--user-data-dir` and writes into the folder of the user's own Chrome. The browser is therefore started with `CHROME_CONFIG_HOME=<profile>` and `BREAKPAD_DUMP_LOCATION=<profile>/Crash Reports`.
- Its process (`crashpad_handler`) leaves the process group and the session of the browser, so ending the group misses it. After the browser has ended, and before one is started, every such process of this user whose `--database` is inside our profile is ended. It is held by a process descriptor while its arguments are read, so that a reused number is never hit.

On Windows the crash handler is in the job object like every other process of the browser.

Alternatives considered: `--app=http://127.0.0.1:<port>` without the pipe. It is less code, but it puts a secret into the arguments, cannot read dropped paths and cannot tell a closed window from a handover. A webview library needs cgo or a system library on Linux.

### D4. Life of the window

`window.go` finds the page target with the address `data:text/html,Drop` and attaches to it. The number of targets says nothing: Edge can open a welcome page beside it. Other pages that exist at this moment are closed. What it then sees has these results:

| Seen | Meaning | Action |
|---|---|---|
| The target detaches, or the browser exits with code 0 | Window closed | End (D2) |
| `Target.targetCrashed` | Page crashed | Set the cookie, reload, at most 3 times in 10 minutes. After that a message and the end |
| The pipe ends without a detached target, and the browser exits with another code or by a signal within 2 seconds | Browser crashed | Start the same browser again, once in each run |
| The pipe ends without a detached target, and the browser still runs after 2 seconds | Browser hangs or gave up the pipe | End its process group or job object, then as after a crash |
| The new start after a crash fails, or the browser crashes a second time | No window possible | A message and the end. No other browser and no fallback: the session would move to a place the user does not expect |
| Nothing for the pipe, but a new document of the same target | Reload | Nothing. The page connects again and gets the state |

The end of the target does not depend on the end of the process. Edge can keep running in the background after its last window (startup boost).

When Drop dies, Chrome closes itself because the pipe breaks. On Windows the job object ends the browser as well. When Chrome hangs at this moment, the next start ends it (D3).

`Page.enable` is not called. It is not needed for loading, reloading and raising, and a client with that domain enabled takes part in the browser's own question before closing (`beforeunload`).

Every document request of the browser is held with `Fetch` and allowed only for the origin of the local server. Pages opened by the page are closed. Downloads of the browser are denied.

Raising: a minimized window gets the state `normal`, then `Page.bringToFront`. On Windows also `SetForegroundWindow` on the browser's window, which the second process has allowed with `AllowSetForegroundWindow`.

**Fallback.** The default browser opens `http://127.0.0.1:<port>/open/<ticket>`. What is lost: dropped and pasted files, knowing at once that the tab was closed, bringing it to the front, reopening after a crash, and the notification without a question. The ticket appears in the arguments of the opener for a moment, where other users can read it. It is of no use to them, because their connections are refused (D6). Closing is only the silence of the WebSocket, so the app waits 10 seconds, or 60 while transfers run.

### D5. Single instance

The lock file `desktop.lock` (locked with `internal/filelock`), the socket `desktop.sock`, the log and the browser profiles are in the data directory: `$XDG_DATA_HOME/Drop` or `~/.local/share/Drop` on Linux, `%LocalAppData%\Drop` on Windows. The lock therefore protects exactly the profiles beside it.

The second start sends one line and waits for one line:

```
{"v":1,"paths":["L2hvbWUvYW5hL2EudHh0"]}
{"ok":true}
```

Paths are absolute and in Base64, because a path on Linux can hold bytes that are not UTF-8. A line has at most 4 MiB. The answer comes after the paths are in the list.

The second start tries the lock and the socket in turn, every 100 ms for at most 10 seconds. This covers an app that is closing and one that has the lock but no socket yet. A request that was sent is not sent again: the rest of the time it waits for the answer.

The socket has mode 0600 in a directory with mode 0700. On Windows the access list of `%LocalAppData%` protects it. An address of a socket holds 107 bytes. When the path is longer, there is no socket, and a second start says after 10 seconds that Drop is already open.

Alternative considered: a file with port and secret, and a request to the local server. It would add an address that takes paths, which D6 rules out.

### D6. Local server

`net.Listen("tcp4", "127.0.0.1:0")`. Not `localhost`: another user could listen on `[::1]` with the same port.

| Address | Purpose |
|---|---|
| `GET /`, the versioned files, `/_templstack/`, `/qr` | From `web.New` of change 4b |
| `GET /feed` | WebSocket of the feed |
| `GET /open/<ticket>` | First load in the default browser |

`/feed` and not `/ws`: `/ws` is the signaling protocol on the public server, and one page code that knows both should never reach the wrong one.

Checks of every request, in this order: user of the connection (403), `Host` (403), method (405), `Origin` and `Sec-Fetch-Site` (403), cookie (401). Each one closes a different hole:

- The user stops other users of the computer. Cookie, ticket, `Host` and `Origin` do not: a browser sends the cookie of `127.0.0.1` to every port, so a server of another user can collect it as soon as our browser visits that port, and a program can write any header it likes.

- `Host` stops a foreign name that resolves to this computer.
- `Origin` stops pages on other local ports. A cookie knows no port, so such a page counts as the same site and the browser adds our cookie. `Sec-Fetch-Site: same-site` marks its plain GET requests.
- The cookie stops programs of the same user that only guess the port.

**User of a connection.** It is looked up once for each accepted connection, at its first request, and holds as long as the connection.

- Linux: the row in `/proc/net/tcp` whose local address is the client's address and port and whose remote address is ours. Chrome can use an IPv6 socket for an IPv4 address, so `/proc/net/tcp6` is read too, for `::ffff:127.0.0.1`. The row holds the user number.
- Windows: the row of `GetExtendedTcpTable` with these addresses gives the process, and its token gives the user, which is compared by security identifier.
- The table can change while it is read. A missing row is looked for 3 times within 100 ms. A client that is not found, or whose user cannot be read, is refused. The log names the reason, and the number of the user when it is known.

The cookie is named `drop_<port>`, with `HttpOnly` and `SameSite=Strict`, 32 random bytes in hexadecimal. In the window it is set with `Network.setCookie`, in the fallback by the answer to the ticket, which then redirects to `/`.

The policy: `default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self' ws://127.0.0.1:<port>; base-uri 'none'; form-action 'self'; frame-ancestors 'none'`. Also `X-Content-Type-Options`, `Referrer-Policy: no-referrer`, `Cross-Origin-Resource-Policy: same-origin` and `Cache-Control: no-store` except for versioned files. `server.go` sets these headers itself. The page needs no address on the internet, because the public address is requested by Go.

### D7. The native feed

`session-feed` has more than the events of change 2: the state on attaching, `sessionStarted`, `settings`, `transfersEnded`, `commandFailed` and `clear`. `state.go` and `feed.go` add these.

`state.go` keeps what a new page must know: the last `settings`, session events and desktop events, and for each item in order its first event, its last state and, in the states that "Progress on attaching" of `session-feed` names, its last progress. One goroutine, the loop of `feed.go`, owns the state together with the queue of the connected page, and there is no lock. The event function of the engine hands each event to the loop, which changes the state and appends to the queue. Attaching is a step of the same loop: it writes the snapshot into a new queue and makes it the current one. So no event is lost or doubled between the snapshot and the events after it.

The event function of the engine never waits for the feed's loop to finish a step: it hands the event over through an unbounded queue. Otherwise a command that the loop sends to the engine could wait for the engine's loop while that loop waits for the feed.

One goroutine writes the queue to the WebSocket. A `progress` event replaces an earlier one of the same item that is still in the queue, as in the CLI. A write that takes longer than 10 seconds closes the connection, and the page starts over with a snapshot. Incoming messages have at most 4 MiB, enough for a `pull` with 100,000 identifiers.

- `clear` creates a new engine with a new `sessionId`, then, in one step of the feed's loop, puts the new engine and an empty state in place, and appends a full snapshot from `reset` to `resetEnd` to the queue of the page. The empty state has no session events, no items and no folders. The old engine is closed in the background, outside the loop, because closing can wait for a disk. Events carry the number of their engine. Those of an old one change nothing, except that a file it still finishes counts in the totals. The end of the app waits for these engines within its limit (D2).
- `sessionStarted` makes the state forget the `server`, `code`, `linkState` and `sessionEnded` before it.
- An `addedProblem` that arrives while no page is connected is kept and sent once, directly after the next `resetEnd`. This concerns the paths of the first start, which are added before the page is loaded, and those of a second start during a reload. At most 100 are kept, the first ones. `session-feed` forbids only to repeat such an event.
- `dismiss` goes to the engine for every item, also a finished one: change 2 hides it, tells the peer nothing and keeps the file. `state.go` drops an item when the engine reports `dismissed`.
- `transfersEnded` is computed from the state with the quiet time of 1 second. The clock is a parameter. A lost link sets own files back to `offered`; until the session ends or they are pulled again they count as interrupted, not as finished. At the end of a session the engine reports unfinished downloads as `failed` with reason `sessionEnded` before `SessionEnded`; they and the interrupted own files count as failed.
- Each file has a mark "moved", set by `sending` for an own file and by `pulled` or `receiving` for a received one. `delivered` or `done` counts the file only when the mark is set, and clears it. A peer that restarted confirms files it still holds: they go from `offered` to `delivered` without the mark and do not count again. A file whose confirmation was lost with the link also passes through `offered`, but still has the mark and counts. Texts, which are `done` directly after their offer, never count.

**Where commands run.** The goroutine that reads the WebSocket never waits, or one slow disk would block `stop` and `end`.

| Commands | Where |
|---|---|
| Engine and session: `addText`, `remove`, `pull`, `stop`, `dismiss`, `clear`, `end`, `setAutoDownload` | Handed over at once. They do not wait for the network or a disk |
| `setName`, `setPageValue`, `resetStats`, `closeReminder` | Changed in memory at once, written by the worker |
| `host`, `join` | The state changes to "starting" at once, so a second one gets reason `state`. The check of the download folder runs in a goroutine of its own with a limit of 5 seconds, and then the session starts. `end` cancels it |
| `pickFiles`, `pickFolder`, `pickDownloadDir` | One goroutine for the open dialog. A second dialog gets `busy` at once |
| `dropped`, `showInFolder`, `openDownloads`, `resetDownloadDir`, `setMenuEntry`, `openLink` | One worker, in order. Each call over the pipe has 10 seconds, every other job 10 seconds in total. A job that does not return is left behind and answered with `system` |
| Writing of the configuration (settings, page values, totals) | A second worker of its own, in order, 10 seconds for each write, so a disk that hangs never delays what the user asks the system to do, and a slow drop never delays a save. A write that fails is logged and not answered: the value already applies in memory, and a refused command must change nothing |

The loop never writes the log itself: a warning is handed to a goroutine, because the log file can be on the disk that hangs. A page that is more than 262,144 messages behind is disconnected. A problem with an added file that was queued for a page but not written when the page left goes back to the kept problems (at most 100), so it is sent once to the next page.

Dialogs are not in the worker, because a dialog can stay open for minutes and nothing could be dropped or shown in this time.

Alternative considered: asking the engine for its state. Change 2 decided that events carry everything, and a second way to read the state would need its own rules.

### D8. Messages that only the desktop app has

| Command | Effect |
|---|---|
| `pickFiles`, `pickFolder` | Native dialog, then items appear |
| `dropped {batch, count}` | Go reads the paths of the objects the page keeps, answers `dropResult` |
| `showInFolder {id}`, `openDownloads` | File manager |
| `pickDownloadDir`, `resetDownloadDir` | Download folder, only without a session |
| `setMenuEntry {on}` | Entry in the applications menu, Linux only |
| `openLink {url}` | `http`, `https`, or `mailto` with a recipient only, in the default program |
| `resetStats`, `closeReminder` | Totals, donation reminder |
| `setPageValue {key, value}` | A value the page wants to keep |
| `raise` | Brings the window to the front, after a click on a notification |
| `quit` | Ends the app |

| Event | When |
|---|---|
| `desktopInfo {platform, window, version, computerName, siteOrigin, downloadDir, downloadDirSet, downloadDirOk, menuEntry, updateLink}` | First after `reset`, and after each change |
| `pageValues {values}` | On connecting |
| `stats {uploadFiles, uploadBytes, downloadFiles, downloadBytes}` | On connecting and after changes |
| `desktopFolder {addedId, name, removed}` | A folder was added or was removed |
| `reminder` | The donation reminder is due |
| `dropResult {batch, refused}` | A batch was read. Not repeated on connecting |
| `detached`, `quitting` | Another page took over; the app ends |

The snapshot in full, in this order: `reset`, `desktopInfo`, `pageValues`, `stats`, `settings`, `sessionStarted`, `server`, `code`, `linkState`, `sessionEnded` (each only when it exists), `desktopFolder` for each added folder, for each item its first event, state and (in the states named above) progress, `reminder` when due, `resetEnd`.

Why these exist:

- **`pageValues` and `stats`.** The port, and with it the origin of the page, differs at each start. Everything in `localStorage` would be lost: first run, notification setting, developer mode, statistics. Go counts the statistics itself, because files also finish while no page is connected.
- **`desktopFolder`.** An empty folder that is watched causes no `ownItem`, so the user could neither see nor remove it. The event needs no field for a folder that the system cannot watch: the engine then scans it every 2 seconds and reports `addedProblem` with reason `watch` (change 2, D10). On Windows it always scans. New files are followed in every case, so the mark stays and the page shows no message for `watch`.
- **`openLink`.** In the application window a link with a new tab would open in Drop's own browser profile, not in the browser of the user. A `mailto` address with `?` is refused, because some mail programs attach a local file that such an address names.
- **`raise`.** `window.focus()` may not restore a minimized application window. The command uses the way of a second start (D4). In the default browser it does nothing, and the page calls `window.focus()`.

`internal/desktop/testdata/feed.json` holds one example of each. The shared messages are checked against `internal/web/enginetest/testdata/feed.json` of change 4a.

### D9. Dropped files

1. The page's `drop` handler puts `dataTransfer.files` into `globalThis.dropBatches`, a `Map` from number to array, at most 500 in each entry. A dropped folder is one entry of this list, with its own path. The page does not look into folders.
2. It sends `dropped {batch, count}`.
3. Go evaluates `dropBatches.get(<batch>)` over the pipe, gets the elements with `Runtime.getProperties`, and calls `DOM.getFileInfo` for each. Then it releases the objects.
4. A path that is not empty and leads to a file or a folder goes to the engine. The positions of the others are in `dropResult`.
5. The page deletes the batch and names the refused objects, whose names it knows.

The text of the evaluated expression contains only a number that Go has decoded, so the page cannot inject anything. A page under foreign control gains nothing either: a `File` made by a script has no path. Only an action of the user creates one that has.

This order also covers a reload: the objects are gone, the calls fail, and what was added stays.

`DOM.getFileInfo` is marked as experimental. If a version of Chrome drops it, every object is refused with a message, the buttons keep working, and the integration test fails with the new version.

Alternatives considered: `getAsFileSystemHandle` gives no path. Sending the content through the local server was decided against: no watching, no resume after a restart, a second reader for every file.

### D10. Native dialogs

- Windows: `github.com/ncruces/zenity`, which uses `IFileOpenDialog` without cgo, with several files and folders. The parent is the visible window of class `Chrome_WidgetWin_` of the browser process that we started.
- Linux: the `FileChooser` portal over D-Bus with `github.com/godbus/dbus/v5`, with `multiple` for files and `directory` for folders. The parent is empty, because on Wayland only the owner of a window can name it. The dialog can therefore open behind the window.
- Linux without a portal: the same zenity package, which runs `qarma`, `zenity` or `matedialog`.

Paths from the portal are URIs and are decoded with `net/url`. `github.com/rymdport/portal` is not used: it decodes `+` as a space.

`dialog` offers `Files`, `Folder` and `Message`. `desktop` calls them through a struct of functions in `Options`, which the tests replace. No interface is needed.

### D11. Opening things

| | Linux | Windows |
|---|---|---|
| Show a file | `org.freedesktop.FileManager1.ShowItems` over D-Bus, else `xdg-open` on its folder | `explorer.exe /select,"<path>"` with a raw command line. Its exit code says nothing |
| Folder, link | `xdg-open` | `windows.ShellExecute` |

A received file itself is never opened: it could be a program from the peer. The app keeps the absolute path of each finished file when it is stored, so a later change of the download folder does not matter.

### D12. Configuration, texts, reminder, update

`internal/config` gets a typed member for the key that it has only kept so far:

```json
"desktop": {"visitCount": 0, "donationReminderAnchor": 0, "autoDownload": false, "pageValues": {}}
```

- Name, download folder and totals are the shared values at the top level.
- The reminder rule of the CLI (`visitCount` and `donationReminderAnchor`) becomes a function on `Program`, which both use.
- The function for the download link gets the program as a parameter: `Drop-…` beside `Drop-cli-…`.
- Totals are written at most once per second and at the end.

The session calls a function of the app for its `hello` before each connection to the server. The function asks for the public IPv4 address, with a limit of 3 seconds, so that the address of a new network is used. It also returns the name that is stored at this moment, or the name of the computer when none is stored. `setName` therefore only stores the name, and is no command of the engine.

Titles of dialogs, fatal errors and the menu entry are new strings in `internal/text`. All clients use one wording from this catalog, for example `dispositivo` and `Gerar um código`. The page and the app write no sentence of their own.

### D13. Packaging

- `make build-desktop` calls the same script as the image and builds both files with `CGO_ENABLED=0`, `-trimpath` and the build identifier. Windows also gets `-H windowsgui`.
- `go tool go-winres` turns `cmd/desktop/winres/` into `rsrc_windows_amd64.syso`, which is committed. The manifest asks for no administrator rights, long paths, UTF-8, per-monitor scaling and Common Controls 6.
- The menu entry is `~/.local/share/applications/br.com.lzart.drop.desktop` with `Exec="<path>" %F`, quoted as the specification of desktop entries asks, and an icon below `~/.local/share/icons/hicolor/`. `StartupWMClass` is the name that the browser gives the window (measured on 2026-12-27 in KDE Plasma 6 with KWin 6.8.4, on Wayland and through XWayland): Chrome, Chromium and Edge name an app window `<constant>-<host>_<path of the first address>-<profile directory>`, with `msedge` for Edge and `chrome` for the others; for Drop that is `chrome-_text_html,Drop-Default` or `msedge-_text_html,Drop-Default`. With Chrome and Edge 159 this is the app id on Wayland, because `--class` is ignored there; Chromium 160 to 162 use `br.com.lzart.drop`. On X11 the instance is `text_html,Drop` and the class `br.com.lzart.drop`. Plasma matches a window by `StartupWMClass`, then by the entry's file name: so the entry holds the long name and keeps the file name `br.com.lzart.drop.desktop`, by which the newer versions and X11 match. `window.Identifier` derives the name from the first address and the profile directory of the window; an entry with another value is written again at the start. A run without a window of its own (the page in the default browser) writes a new entry without `StartupWMClass` and leaves that of an existing entry as it is, also when it writes the entry again for a moved program: rewriting would discard what the user changed in it. GNOME and a native X11 session were not measured.
- `desktop.log` is written with `log/slog`, and crash output of Go goes there too. A Windows program has no console, so this file is the only trace of a failure on a computer of a user.
- A program built with `-H windowsgui` has no output in the console that started it. For `--version`, and when a fatal error is written to standard error, the app calls `AttachConsole(ATTACH_PARENT_PROCESS)`, writes to `CONOUT$` and lets go of the console. Output that is already redirected to a file or a pipe is used as it is. The app is not attached while it runs, because closing the console would then end it. The console shows its next prompt before the text, since it does not wait for such a program.
- The executables are not signed. SmartScreen warns, and Smart App Control blocks them without an exception. The download page and `README.md` say so.

`scripts/build-clients.sh` of change 4b builds the same files for the image, and it takes every client whose source exists. v2 goes live only when all five changes are done, so the first image of v2 contains the app.

### D14. The page, and what this change needs from the others

Change 4b prepares the reuse. This change passes other values and does not fork the page:

| Seam of change 4b | Used here |
|---|---|
| `web.New(Config)` | Entry script `desktop.js`, origin of the public site for share link and QR code, no client programs, no analytics, no service worker, no manifest |
| No headers, any `Host` | `server.go` wraps the handler with the checks and headers of D6 |
| `start({feed, store, host})` | `desktop.js` creates all three over one WebSocket |
| `feed`: `subscribe`, `send`, `addFiles`, `addDropped` | `addDropped` fills a batch (D9). `addFiles` gets files without a path (a picture from the clipboard) and treats them as "Pasted files" says |
| `store`: `subscribe`, `save`, `countFile`, `resetStats`, `closeDonation` | Values from `pageValues`, `stats` and `reminder`. `save` sends `setPageValue` for each changed value. `countFile` does nothing |
| `host`: `pickFiles`, `pickFolder`, `openLink`, `shareLink`, `newerBuild` | The commands of the same name, the link with `siteOrigin`, and nothing for `newerBuild` |
| `host.defaultName()` | `computerName` of `desktopInfo` |
| `host.notify(title, options)` | `new Notification(title, options)`. The page of the web app shows notifications through its service worker, and this page has none. A click closes the notification and sends `raise` |

`desktopFeed.js` adds what only the page can know, none of it on the wire: the events `connectionLost` (the socket has been away for 3 seconds; ended by the next `reset`) and `appEnded` (away for 60 seconds: the page stops trying); `commandFailed` with reason `system` for a command given while the app is known to be away or after `detached` or `quitting` (commands of a shorter interruption are held and sent after the next `resetEnd`); and `names` in `dropResult`, the names of the refused objects, which the page knows from its batch. A later listener gets the state rebuilt in the page, because the app sends a snapshot only per connection.

The switch happens at run time, through `Config`. A build tag would need two sets of generated files, and both variants could not be tested in one run.

This change adds to `internal/web`, after change 4b is done: `assets/ui/desktop.js` and `desktopFeed.js` (about 250 lines), the rows for the download folder and the menu entry in the settings, `Mostrar na pasta`, folders with the mark `Acompanhando`, the notice of the fallback, the update notice, and messages for `dropResult`, `detached` and `quitting`. They are shown because of `desktopInfo`, as the browser parts are shown because of `browserInfo`. The menu item `Instalar o Drop` is left out, and the update sheet offers the link to the app instead of a reload. The setting for notifications is on when `pageValues` has no value for it and the window is the app's own.

Nothing is needed for a changed download folder: the engine takes its `Sink` from outside. `files.go` gives it a `Sink` that passes everything to the file sink of the current folder and changes it only without a session, when no item is open. For a folder that cannot be used it answers with a write error. `Engine.Close` ends an engine; it has to leave unfinished files flushed and unlocked, which task 8.2 checks.

What this change depends on, by name:

| Change | Part |
|---|---|
| 2 | The function for the signaling `hello`, called for each connection attempt; `AddedProblem` with the reasons `read`, `name` and `watch`; `dismiss` of a `done` item; `LinkState` `connecting` with `Reason` `away`; `ReceivedState` `failed` with `Reason` `sessionEnded`; `Engine.Close`; `internal/filelock` |
| 3 | `internal/config` keeps the key `desktop`. The download link gets the program as a parameter here |
| 4a | `session-feed` with `ids` as a list, the snapshot after `clear`, and `feed.json`. The native feed passes on `reason` `away` of `linkState` `connecting` and `addedProblem` `watch` with the meaning of change 2 |
| 4b | `web.New(Config)`, `start({feed, store, host})` with `host.defaultName()` and `host.notify()`, and `scripts/build-clients.sh` |

### D15. Order of work

Can be built after changes 1 to 3, without the page of 4b: `window`, `instance`, `dialog`, `server.go` with a test page, `state.go`, `feed.go`, `files.go`, `open_*`, `menu_*`, packaging. The messages also need `internal/web/enginetest/testdata/feed.json`, which task 7.1 of change 4a creates. The fallback comes after the feed, because its end depends on the WebSocket. The integration tests of these parts use a small test page that records the events. After 4b come the variant of the page and the end-to-end test through the real page.

### D16. Tests

- **Unit:** lookup with a fake `PATH`, environment and registry function; arguments; crash budget; order of the request checks, one case for each refusal; the user of a connection with sample tables and a lookup function that the test replaces, because a test cannot become another user; the protocol of the single instance; quoting of the menu entry; dialogs on a private D-Bus with a fake portal; state and snapshot with scripted engine events; message examples.
- **With Chrome:** `Run` is the whole program behind `main`, called in the test process, as in the CLI. `Options` replace the directories, the browser list, additional arguments (`--headless`), the server address, the address service, the dialogs, the openers, the `Sink` of the download folder and the limit for the end. A second Go engine with its own directories is the peer, over a test signaling server. The test drives the page over the same pipe.
- **As a process:** the test binary starts itself as the app, for exit codes, a second start, SIGTERM and SIGKILL.
- Every command goes through `scripts/run.sh`. `make test-desktop` runs the package with `-m 2G -t 512 -s 600` and `DROP_DESKTOP_TESTS=1`; without this variable the tests that need Chrome are skipped, because `make test` has 1 GB. Chrome starts with `DBUS_SESSION_BUS_ADDRESS=disabled:`, otherwise it leaves the limits of the runner. Profiles are below `$GOTMPDIR`.
- For Windows only `go build` and `go vet` run here. The executable is never started on the development computer, where it would run under Wine.

## Risks / Trade-offs

Not verified, with the check that settles each. The checks are the tasks of group 9.

| Risk | Check |
|---|---|
| A real mouse drop gives no path, or a temporary one, on Wayland, on X11 or from a sandboxed file manager | Drop two files and a folder from the file manager on both, and on Windows; read the paths in `Enviando` and the watched mark |
| Files pasted from a file manager give no path | Copy two files in the file manager, paste them into the window |
| The pipe, the job object or the inherited handles fail on Windows | Start, close the window, end the process in the Task Manager, with Chrome and with Edge |
| Edge with startup boost keeps the app or the profile busy | Close the window, start again at once |
| Chrome does not save size and position, because of the address of the window | Resize, move, close, start again. If it fails: `Browser.getWindowBounds` before the end cannot help, since the window is gone, so the bounds would have to be read every few seconds |
| The application identifier differs from the menu entry, so the panel shows the icon of Chrome | Read it with the tools of the compositor on GNOME and KDE, Wayland and X11 |
| `beforeunload` shows no question, or the window hangs, with a DevTools client attached | Close the window during a download, once with "stay" and once with "leave" |
| Raising is refused | Minimize, start again from the file manager: GNOME and KDE on Wayland, Windows |
| Granting the notification over the pipe has no effect in a window | Minimize during a download, wait for the end |
| Chromium as a snap cannot use a profile below a hidden directory, or loses the pipe | Ubuntu with only the snap. Expected: the fallback opens within 10 seconds |
| The user of a connection cannot be read on Windows, because the browser's network process is sandboxed or security software stands between the two | Start with Chrome and with Edge, once with the usual security software; the log names a refused connection |
| A policy that turns remote debugging off, or a browser that exists only as a Flatpak, does not lead to the fallback | Start with each. Expected: the fallback within 10 seconds for each installed browser |
| The app hangs when the network drive with the download folder disappears | Cut the drive during a download and close the window. Expected: the process ends within 9 seconds |
| `AttachConsole` shows nothing in one of the consoles of Windows | `--version` in the command prompt, in PowerShell and redirected to a file |
| The dialog opens behind the window on Linux | Open it from a maximized window on GNOME and KDE |
| `Runtime.getProperties` on a batch of 500 objects is slow or too large for one message | Covered by the integration test with 500 files |

- [Chrome can change or remove `DOM.getFileInfo` or the pipe] → Refused drops with a message, or the fallback. The tests run with the installed Chrome, so an update shows it early.
- [On Windows a logoff can end the process before the unfinished files are flushed] → At most 64 MiB of each running file are sent again.
- [A CLI and the desktop app run at the same time with one `deviceId` and one download folder] → Rule `inUse` of change 2.
- [Up to five browsers with about 24 seconds each (the probe and the take-over of the window) could delay the first window] → Only browsers that hang cost the time. One that is missing or exits costs nothing.
- [A browser that freezes sends nothing] → There is no heartbeat, because it could end a browser that is only slow. A freeze is noticed when a call gets no answer: at the next load after a crash, or at `raise`; the pipe is then ended and a new browser starts.
- [A page under foreign control could start an external program through a link with another scheme, for example `mailto:` with an attachment, because Chrome handles such links itself and the pipe offers no switch for them] → Accepted: the page is our own, the policy of the local server allows no foreign script, and the window itself never leaves the local page.
- [A system that hides `/proc/net/tcp` refuses every connection] → The first load fails with a message, and the log says why. Serving without the check would open the app to other users.
- [When the time for the end is over, the totals of a file that was just being finished are missing, and its last bytes since the last record are sent again] → Accepted.
- [Another program of the same user can read the cookie from the browser profile or the memory of the app] → Out of scope. It can read the files of the user anyway.
- [A user who opens Drop by accident while transfers run in the fallback gets a second tab] → The older one becomes idle and says so.
- [The app and its page always have the same build, but the server can be newer] → `welcome.clientVersion` and `serverUnsupported` tell the user.

## Migration Plan

v2 goes live only when all five changes are done. The app is then published with the same image as the page and the CLI. The v1 app loads the public page, so from this day it shows the web app without its extra functions. It has no update notice of its own; its users find the new app through `Instalar o Drop`. Going back means an image without `cmd/desktop`: the two downloads then answer 404.
