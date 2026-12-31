# cli-session Specification

## Purpose

Starts, pairs, keeps and ends a Drop session from a terminal, either in the interactive screens or in quick mode, which prints lines and can be used in scripts.

## Requirements

### Requirement: Launch arguments
The CLI SHALL accept the flags `--quick`, `--host`, `--code <code>`, `--out <folder>`, `--help` and `--version`, and any number of paths. Flags SHALL be accepted before, between and after paths, and a flag value as the next argument or after `=`. Every argument after `--` SHALL be a path. Any other argument that starts with `-` SHALL be an error.

#### Scenario: Flags after paths
- **WHEN** the user runs `drop --quick --host ./a.txt --out /tmp/out`
- **THEN** the only path is `./a.txt` and the download folder of this run is `/tmp/out`

#### Scenario: Single-dash flag
- **WHEN** the user runs `drop -host`
- **THEN** the CLI prints an error that names `-host` and the usage text to stderr, and exits with code 1

#### Scenario: Path that starts with a dash
- **WHEN** the user runs `drop --quick --host -- -notes.txt`
- **THEN** `-notes.txt` is a path

### Requirement: Argument validation
The CLI SHALL check all arguments before it connects. It SHALL exit with code 1 and an error on stderr when `--host` and `--code` are both given, when `--quick` is given without either, when the code is not 4 decimal digits, or when a path does not exist or is neither a regular file nor a folder.

#### Scenario: Quick mode without a role
- **WHEN** the user runs `drop --quick ./a.txt`
- **THEN** the CLI prints an error and the usage text to stderr and exits with code 1 without connecting

#### Scenario: Missing path
- **WHEN** the user runs `drop --quick --host ./missing.txt` and the file does not exist
- **THEN** the CLI prints an error that names the path and exits with code 1 without connecting

#### Scenario: Code with a leading zero
- **WHEN** the user runs `drop --code 0042`
- **THEN** the CLI joins code `0042`

### Requirement: Help and version
`--help` SHALL print the usage text in pt-BR to stdout and exit with code 0. `--version` SHALL print one line with the build identifier to stdout and exit with code 0. Neither SHALL start a session or write the configuration file.

#### Scenario: Help
- **WHEN** the user runs `drop --help`
- **THEN** stdout lists every flag, says that `--out` replaces the configured folder or the Downloads folder for this run, and the exit code is 0

#### Scenario: Version
- **WHEN** a CLI built with identifier `3372a14` runs with `--version`
- **THEN** stdout is one line that contains `3372a14` and the exit code is 0

### Requirement: Language
Every text the CLI shows SHALL be in Brazilian Portuguese, including errors, transfer states and usage. Flag names and the name `Drop` SHALL stay as they are. There SHALL be no language option.

#### Scenario: Engine error
- **WHEN** a transfer fails because the file changed while it was being sent
- **THEN** the reason shown is a sentence in Brazilian Portuguese

### Requirement: Mode selection
Without `--quick` the CLI SHALL run the interactive screens, also when other flags or paths are given. When stdin or stdout is not a terminal, interactive mode SHALL exit with code 1 and an error that suggests `--quick`.

#### Scenario: Host flag without quick
- **WHEN** the user runs `drop --host` in a terminal
- **THEN** the waiting screen opens without the menu

#### Scenario: Output is a pipe
- **WHEN** the user runs `drop --host | cat`
- **THEN** the CLI exits with code 1 and the error mentions `--quick`

### Requirement: Menu
Interactive mode without `--host` or `--code` SHALL open a menu with `Gerar um código`, `Possuo um código` and `Configurações`. When paths were given on the command line and not yet offered, the menu SHALL show how many. `q` or Ctrl+C in the menu SHALL exit with code 0.

#### Scenario: Start with paths only
- **WHEN** the user runs `drop ./a.txt ./b.txt`
- **THEN** the menu opens and states that 2 items will be sent

#### Scenario: Settings and back
- **WHEN** the user opens `Configurações` and leaves it
- **THEN** the menu is shown again

### Requirement: Code entry
`Possuo um código` SHALL ask for the 4-digit code and SHALL accept only decimal digits, 4 at most. Enter SHALL join when 4 digits are typed and show an error otherwise. Esc SHALL return to the menu; while a join is in progress, Esc SHALL cancel it and return to the code field with the code kept.

#### Scenario: Incomplete code
- **WHEN** the user types `12` and presses Enter
- **THEN** an error is shown and the CLI does not connect

#### Scenario: Pasted code
- **WHEN** the user pastes ` 4821 ` with a trailing line break
- **THEN** the field holds `4821`

### Requirement: Failed join
When a join fails, the CLI SHALL say why, with a different text for a wrong code, a busy host, too many attempts, and a host that stayed away for 10 minutes. The text for too many attempts SHALL state the seconds to wait. Interactive mode SHALL show the reason on the code entry, with the code kept for editing. Quick mode SHALL print it to stderr and exit with code 1.

#### Scenario: Wrong code in the interactive mode
- **WHEN** the user joins `4821` and no host holds it
- **THEN** the code entry shows that the code is not valid and still holds `4821`

#### Scenario: Too many attempts
- **WHEN** the server refuses a join with `retryAfter` 60
- **THEN** the text says to wait 60 seconds

#### Scenario: Quick mode
- **WHEN** `drop --quick --code 4821` fails because the host is busy
- **THEN** the CLI prints the reason to stderr and exits with code 1

### Requirement: Host temporarily away
A join answered with `away` SHALL NOT count as a failure: the host is disconnected and may return, and the engine keeps trying. Interactive mode SHALL stay on the joining view and say that the host is away and that the CLI keeps trying. Quick mode SHALL print that line once and keep running.

#### Scenario: Host returns
- **WHEN** the user joins `4821` while its host is disconnected, and the host returns after 20 seconds
- **THEN** the CLI shows that the host is away, keeps trying, and opens the transfer screen once the devices are connected

#### Scenario: Host stays away
- **WHEN** the host does not return within 10 minutes
- **THEN** the join fails with the text for a host that stayed away

### Requirement: Waiting screen
While a host waits, the CLI SHALL show the code, the share link and the connection state. `c` SHALL copy the code and `C` the share link, and the screen SHALL say whether the copy worked. When the peer is connected the transfer screen SHALL open. Esc or `q` SHALL give the code up and return to the menu.

#### Scenario: Copy the link
- **WHEN** the host presses `C` while code `4821` is shown
- **THEN** the clipboard holds the share link for `4821` and the screen confirms it

#### Scenario: No code yet
- **WHEN** the host presses `c` before the server assigned a code
- **THEN** nothing is copied

#### Scenario: Code given up
- **WHEN** the host leaves the waiting screen with Esc and another device then joins with its code
- **THEN** the join fails because the code is not valid

#### Scenario: Code replaced
- **WHEN** the server restarts while the host waits and assigns another code
- **THEN** the screen shows the new code and link

### Requirement: Share link
The share link SHALL be `<origin>/?c=<code>`. `<origin>` SHALL be the scheme and host of the signaling server address, with `https` for `wss` and `http` for `ws`, and with the port when the address states one that is not the default of the scheme.

#### Scenario: Default server
- **WHEN** the signaling address is `wss://drop.lzart.com.br/ws` and the code is `4821`
- **THEN** the link is `https://drop.lzart.com.br/?c=4821`

#### Scenario: Local server
- **WHEN** the signaling address is `ws://127.0.0.1:4321/ws` and the code is `0042`
- **THEN** the link is `http://127.0.0.1:4321/?c=0042`

### Requirement: Signaling server address
The CLI SHALL connect to `wss://drop.lzart.com.br/ws` unless the environment variable `DROP_WS_URL` holds another address. An address whose scheme is not `ws` or `wss`, or that has no host, SHALL be an error with exit code 1. No flag SHALL set the address.

#### Scenario: Variable set
- **WHEN** `DROP_WS_URL` is `ws://127.0.0.1:4321/ws`
- **THEN** the CLI connects to that address

#### Scenario: Invalid address
- **WHEN** `DROP_WS_URL` is `drop.example`
- **THEN** the CLI prints an error that names the variable and exits with code 1

### Requirement: Clipboard
The CLI SHALL copy through the first tool that works among `wl-copy`, `xclip` and `xsel` on Linux, and through `clip.exe` on Windows. Characters outside ASCII SHALL arrive unchanged. A tool that does not finish within 5 seconds SHALL count as failed. A failed copy SHALL show an error and SHALL NOT end the session.

#### Scenario: No tool installed
- **WHEN** the user copies the code on a Linux system with none of the tools
- **THEN** the screen says that no clipboard tool was found and the session continues

#### Scenario: Accented text
- **WHEN** the user copies the received text `Olá, João` on Windows
- **THEN** pasting gives `Olá, João`

### Requirement: Command-line paths
The paths given on the command line SHALL be offered in the first session of this run that connects. A later session of the same run SHALL start with nothing to send. Files SHALL be offered once. A folder SHALL have its existing contents offered and then be watched for new and changed files until the session ends.

#### Scenario: Folder argument
- **WHEN** the user runs `drop --host ./photos`, a peer connects, and later `b.jpg` is created in the folder
- **THEN** the files already in the folder are offered first and `b.jpg` is offered after its creation

#### Scenario: Wrong code first
- **WHEN** the user starts with a path, a join fails, and a second join connects
- **THEN** the path is offered in the second session

#### Scenario: Second session with another person
- **WHEN** the user leaves a session that connected and hosts again from the menu
- **THEN** the new peer is not offered the command-line paths

### Requirement: Reconnection as the user sees it
When an established connection is lost, the CLI SHALL stay in the session, show that it is reconnecting, and continue the interrupted transfers without user action once the peer is back. The loss itself SHALL NOT end the program or return to the menu.

#### Scenario: Peer drops during a download
- **WHEN** the connection is lost at 40% of a download and returns 30 seconds later
- **THEN** the CLI shows the reconnecting state, then the connected state, and the download continues without a key press

#### Scenario: Quick mode
- **WHEN** the connection is lost in quick mode
- **THEN** the CLI prints one line when it is lost and one line when it is back, and keeps running

#### Scenario: Another device takes the place
- **WHEN** the host is reconnecting and another device joins with its code
- **THEN** the CLI shows the name of the new peer, and the offers of the earlier peer are gone

### Requirement: Reconnection given up
A host SHALL wait for its peer until the user leaves. When a guest cannot return to the session, because its code no longer exists or 10 minutes passed, interactive mode SHALL say so and keep the transfer screen open until the user leaves, and quick mode SHALL print it to stderr and exit with code 1.

#### Scenario: Host never returns
- **WHEN** `drop --quick --code 4821` lost its connection 10 minutes ago and the host did not return
- **THEN** the CLI prints an `erro:` line and exits with code 1

#### Scenario: Interactive guest
- **WHEN** a guest in interactive mode cannot return to the session
- **THEN** finished downloads and received texts are still shown, and `q` returns to the menu

### Requirement: Failed first connection
When the two devices pair but the direct connection cannot be established, a host SHALL return to waiting with the same code and say that the connection failed. A guest SHALL see the reason on the code entry in interactive mode, and exit with code 1 in quick mode.

#### Scenario: Host in quick mode
- **WHEN** a guest pairs with `drop --quick --host ./a.txt` and the direct connection fails
- **THEN** the CLI prints the failure and keeps waiting for a peer

#### Scenario: Guest in quick mode
- **WHEN** `drop --quick --code 4821` pairs and the direct connection fails
- **THEN** the CLI prints the failure to stderr and exits with code 1

#### Scenario: Host taken by another device
- **WHEN** `drop --quick --code 4821` pairs and the host turns to another device before the connection was established
- **THEN** the CLI prints an `erro:` line that says that the connection could not be established and exits with code 1

### Requirement: Server not reachable
When the signaling server cannot be reached at the start of a session, interactive mode SHALL return to the menu with the reason, and quick mode SHALL print it and exit with code 1. When the server is lost after a session started, the CLI SHALL keep trying to reach it.

#### Scenario: No network at the start
- **WHEN** the user picks `Gerar um código` without a network
- **THEN** the menu is shown with the reason

#### Scenario: Server restarts while the host waits
- **WHEN** the signaling server is down for 1 minute while the host waits
- **THEN** the waiting screen shows that it is reconnecting and shows a code again when the server is back

### Requirement: Peer ends the session
When the peer ends the session, interactive mode SHALL say so and keep the transfer screen open, with finished items and received texts still readable, until the user leaves. Quick mode SHALL print it and exit.

#### Scenario: Interactive mode
- **WHEN** the peer leaves after sending a text and a file
- **THEN** the screen says that the peer ended the session and the text can still be opened and copied

#### Scenario: Quick receiver
- **WHEN** `drop --quick --code 4821` received its files and the peer ends the session
- **THEN** the CLI exits with code 0

### Requirement: Leaving a session
`q` on the transfer screen SHALL end the session and return to the menu. Ctrl+C on any session screen SHALL exit the program with code 0 after a confirmation. When a transfer is running or waiting to start in either direction, `q` SHALL also ask for confirmation.

#### Scenario: q during a transfer
- **WHEN** a download is running and the user presses `q`
- **THEN** a confirmation is shown and the download continues behind it

#### Scenario: q with nothing running
- **WHEN** no transfer is running or waiting and the user presses `q`
- **THEN** the session ends and the menu is shown

#### Scenario: Session started by a flag
- **WHEN** the user started with `drop --host` and leaves the session with `q`
- **THEN** the menu is shown

### Requirement: Confirmation
The confirmation SHALL cover the screen, name the number of transfers that will stop, and leave the session running. The key that opened it, pressed again, SHALL confirm. Esc SHALL close it. Ctrl+C SHALL always confirm leaving the program. Other keys SHALL do nothing.

#### Scenario: Continue
- **WHEN** the confirmation is open and the user presses Esc
- **THEN** the previous screen is shown as it was

#### Scenario: Confirm
- **WHEN** the user presses Ctrl+C twice on the transfer screen
- **THEN** the program exits with code 0 and prints no error

### Requirement: Terminal restored
However the program ends, including by an internal failure, the terminal SHALL be left in the state it had before: normal screen, visible cursor, and typed characters echoed. Errors SHALL be printed after that.

#### Scenario: Internal failure
- **WHEN** the program fails while an interactive screen is open
- **THEN** the shell prompt works normally and the error is readable above it

### Requirement: Quick mode output
Quick mode SHALL print one line per event and SHALL NOT use the alternate screen: the code and link of a host, the peer's name, the start of each upload, the end of each transfer, failures with their reason, and connection changes. Every line SHALL start at the left margin. Errors, copy results and the update notice SHALL go to stderr, all other lines to stdout.

#### Scenario: Host sends a file
- **WHEN** `drop --quick --host ./a.txt` delivers its file
- **THEN** stdout holds, in order, lines with the code, the peer's name, the start of `a.txt` and its completion

#### Scenario: Received file
- **WHEN** quick mode receives `photos/a.jpg` and saves it under another name because the name was taken
- **THEN** the line shows the name it was saved as and its size

### Requirement: Quick mode downloads
Quick mode SHALL download every offered file at once without asking. A received text SHALL be printed to stdout in full, below a line that names it as a text from the peer.

#### Scenario: Text received
- **WHEN** the peer sends a text of two lines to a CLI in quick mode
- **THEN** both lines are printed

### Requirement: Quick mode keys
When stdin is a terminal, quick mode SHALL read single keys: `c` and `C` copy the code and the link while hosting. The first Ctrl+C SHALL print a line that asks to press Ctrl+C again to leave. A second Ctrl+C SHALL leave with code 0, and any other key SHALL cancel the request. When stdin is not a terminal, SIGINT and SIGTERM SHALL end the session at once with code 0.

#### Scenario: Ctrl+C once
- **WHEN** the user presses Ctrl+C once and then Esc in quick mode
- **THEN** the session continues

#### Scenario: Interrupt in a script
- **WHEN** quick mode runs with stdin from `/dev/null` and receives SIGINT
- **THEN** it ends the session and exits with code 0 without asking

### Requirement: Quick mode completion
Quick mode started with files and no folder SHALL exit by itself when every file was confirmed or declined by the peer or failed, and no download is running or waiting. A file that changed while it was sent SHALL count only once its new version ended. With a folder or with no paths it SHALL keep running until the user leaves or the peer ends the session.

#### Scenario: Download still running
- **WHEN** the last file of `drop --quick --host ./a.txt` is confirmed while a download from the peer is at 50%
- **THEN** the CLI exits only after that download ended

#### Scenario: Folder and file
- **WHEN** `drop --quick --host ./a.txt ./photos` delivered `a.txt` and all files of `photos`
- **THEN** the CLI keeps running and watches `photos`

#### Scenario: Peer has not downloaded yet
- **WHEN** the peer sees the offered file and has not downloaded it, or stopped the download
- **THEN** the CLI keeps running

#### Scenario: Peer declines
- **WHEN** the peer removes the only offered file from its list without downloading it
- **THEN** the CLI prints that the file was declined and exits with code 1

#### Scenario: Peer has no space left
- **WHEN** the only file fails because the peer's disk is full
- **THEN** the CLI prints the reason and exits with code 1

#### Scenario: In use by another Drop at the peer
- **WHEN** the only file cannot be received because another Drop program of the peer is receiving it
- **THEN** the CLI prints this reason, counts the file as not delivered and exits with code 1

#### Scenario: File cannot be read
- **WHEN** the only file from the command line cannot be read when it is to be offered
- **THEN** the CLI prints the reason and exits with code 1

### Requirement: Quick mode and interrupted downloads
Quick mode SHALL NOT exit by itself while the session is reconnecting and a download is interrupted. An interrupted download SHALL count as failed when the session ends before it continued, or when the peer returns and no longer offers the file.

#### Scenario: Loss after the own files were delivered
- **WHEN** `drop --quick --host ./a.txt` delivered its file and the connection is lost at 50% of a download
- **THEN** the CLI waits for the peer, finishes the download after the peer returned, and exits with code 0

#### Scenario: Peer does not return
- **WHEN** a guest in quick mode has an interrupted download and the reconnection is given up
- **THEN** the download is printed as failed and the exit code is 1

#### Scenario: File no longer offered
- **WHEN** the peer returns without offering the interrupted file and all own files were delivered
- **THEN** the download is printed as failed and the CLI exits with code 1

### Requirement: Exit codes
The exit code SHALL be 0 when the program did what was asked or the user chose to leave, and 1 for every error. Quick mode SHALL exit with code 1 when it ends by itself or by the peer and a file from the command line, given directly or in a folder, was not delivered, or a download failed and was not received later. A declined file SHALL count as not delivered. Every exit with code 1 SHALL print a line that starts with `erro:` to stderr.

#### Scenario: Peer leaves before the end
- **WHEN** `drop --quick --host ./a.txt` is at 50% and the peer ends the session
- **THEN** the CLI prints an `erro:` line and exits with code 1

#### Scenario: Declined file in a folder
- **WHEN** the peer declines one file of `drop --quick --host ./photos`, downloads the others and ends the session
- **THEN** the exit code is 1

#### Scenario: Failed download
- **WHEN** a download fails in quick mode because the disk is full and the peer then ends the session
- **THEN** the exit code is 1

### Requirement: Update notice
When the native client release number the server announces is greater than the CLI's own, the CLI SHALL show that a newer version is available, with the link `<origin>/downloads/Drop-cli-linux_x64` or `<origin>/downloads/Drop-cli-win_x64.exe` for its platform. Interactive mode SHALL show it on the waiting screen and in the menu, quick mode as one line. The notice SHALL NOT stop or delay the session.

#### Scenario: Newer release
- **WHEN** a CLI with release number 3 connects in quick mode to a server that announces 4
- **THEN** the notice with the download link for its platform is printed once

#### Scenario: Same release, other build
- **WHEN** a CLI with release number 4 connects to a server of another build that announces 4
- **THEN** no notice is shown

#### Scenario: Older server
- **WHEN** a CLI with release number 5 connects to a server that announces 4
- **THEN** no notice is shown

### Requirement: Unsupported client
When the server answers that the client's protocol version is not supported, the CLI SHALL say that it must be updated, show the download link for its platform, and exit with code 1.

#### Scenario: Old client in interactive mode
- **WHEN** the user picks `Gerar um código` and the server answers `unsupported`
- **THEN** the interactive screens close, and the error and the link are printed to the normal terminal

### Requirement: Peer with another version
When the peer speaks another version of the peer protocol, the CLI SHALL say which of the two devices must be updated, with the download link when it is this one. A host SHALL then return to waiting with the same code. A guest SHALL end the session: interactive mode SHALL show the text in the menu, and quick mode SHALL print it to stderr and exit with code 1.

#### Scenario: Guest is older
- **WHEN** `drop --quick --code 4821` connects to a host that reports a higher version
- **THEN** the CLI prints an `erro:` line that says that this device must be updated, with the download link for its platform, and exits with code 1

#### Scenario: Host meets an older guest
- **WHEN** a guest with a lower version joins `drop --quick --host ./a.txt`
- **THEN** the CLI prints that the other device must be updated and keeps waiting with the same code

#### Scenario: Host is older
- **WHEN** a guest with a higher version joins a host in interactive mode
- **THEN** the waiting screen says that this device must be updated, shows the download link, and still shows the same code

### Requirement: Session taken over or without a code
When another copy of this client took its place on the server, and when the server has no free code for a host, the session SHALL end with a text of its own for each case. Interactive mode SHALL return to the menu and show the text there; when a peer was connected before, it SHALL keep the transfer screen open with the text in the status line. Quick mode SHALL print an `erro:` line and exit with code 1. The CLI SHALL NOT connect again by itself.

#### Scenario: Another copy took over
- **WHEN** the server reports to a CLI in quick mode that another copy took its place
- **THEN** the CLI prints an `erro:` line that says so and exits with code 1

#### Scenario: Taken over after a connection
- **WHEN** another copy takes the place of an interactive CLI that received a text
- **THEN** the transfer screen stays open with the reason in the status line, the text can still be copied, and `q` returns to the menu

#### Scenario: Taken over before a connection
- **WHEN** another copy takes the place of an interactive CLI that was never connected to a peer
- **THEN** the menu is shown with the reason

#### Scenario: No free code
- **WHEN** the user picks `Gerar um código` and the server has no free code
- **THEN** the menu is shown with a text that says that no code is free now

### Requirement: Foreign text is never interpreted
Names, paths and texts from the peer, and file names of this computer, SHALL be shown without any effect on the terminal. Control characters, and characters that change the writing direction, SHALL be left out. Only line breaks and tabs of a received text SHALL be kept as layout.

#### Scenario: Escape sequence in a file name
- **WHEN** a peer offers a file whose name contains an escape sequence that clears the screen
- **THEN** the screen is not cleared and the name is shown without the escape character

#### Scenario: Reversed extension
- **WHEN** a file name contains a right-to-left override before `fdp.exe`
- **THEN** the name is shown with its real order of characters

#### Scenario: Device name of the peer
- **WHEN** the peer's device name contains a right-to-left override
- **THEN** the header and the lines of quick mode show the name without it
