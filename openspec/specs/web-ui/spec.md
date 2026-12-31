# web-ui Specification

## Purpose

Defines what a user sees and can do in the Drop web app: pairing by code, link or QR code, the two trays of sent and received items, the secondary sheets, and the rules for texts and accessibility. The same interface runs on the browser engine and, in the desktop app, on the native one.

## Requirements

### Requirement: One page
The app SHALL be one page. Moving between home, connecting, waiting and transfer SHALL load no document, so that a running session is never lost by using the interface. Exactly one of these screens SHALL be visible at a time, and the home screen SHALL be the first.

#### Scenario: From home to transfer
- **WHEN** a user creates a code, another device joins, and both exchange a file
- **THEN** the browser has loaded one document

### Requirement: Dependence on the feed
The interface SHALL learn about sessions and items only from events of `session-feed`, and SHALL act on them only through its commands and its function for adding files. It SHALL work with every engine that provides this feed. After `reset` it SHALL discard what it shows and build it again from the events that follow. Only rows that the feed has already reported as removed MAY be missing afterwards.

#### Scenario: Feed attached again
- **WHEN** the feed sends `reset`, the current state and `resetEnd` during a transfer
- **THEN** the page shows the same items and states as before, each once

#### Scenario: Engine without browser parts
- **WHEN** no `browserInfo` arrives between `reset` and `resetEnd`
- **THEN** the page shows no action to download a finished file again, and everything else works

### Requirement: Home screen
The home screen SHALL offer two ways to connect: `Gerar um código`, and `Possuo um código` with a field for the code of the other device. It SHALL give access to the menu with `Configurações`, `Estatísticas`, `Instalar o Drop` and `Sobre e doações`.

#### Scenario: Create a code
- **WHEN** the user activates `Gerar um código`
- **THEN** the waiting screen opens and shows a code as soon as the server has given one

### Requirement: Ready to connect
Both ways to connect SHALL be disabled until the first `resetEnd` of the feed, and while a session that the user has left is still ending. A share link or a saved session SHALL start before the user can use them.

#### Scenario: Fast tap while the page starts
- **WHEN** a user opens `/?c=4821` and taps `Gerar um código` before the feed has sent its first `resetEnd`
- **THEN** nothing is hosted, and the page joins `4821`

#### Scenario: New code right after leaving
- **WHEN** a user leaves a session and wants to generate a code while the old session is still ending
- **THEN** the button works as soon as the old session has ended, and no command is refused

### Requirement: Code entry
The code field SHALL accept 4 digits, ignore every other character, and connect by itself at the fourth digit. It SHALL be one input that opens the numeric keyboard of a phone and offers one-time code filling. Pasting a text that is a code, with or without spaces, or a share link SHALL fill in the code.

#### Scenario: Typing
- **WHEN** the user types `4`, `8`, `2`, `1`
- **THEN** the app joins `4821` without a further action

#### Scenario: Pasted link
- **WHEN** the user pastes `https://drop.example/?c=4821` into the field
- **THEN** the app joins `4821`

#### Scenario: Other characters
- **WHEN** the user types `4a8`
- **THEN** the field shows `48` and the app joins nothing

### Requirement: Number pad on narrow windows
In a window narrower than 900 pixels the home screen SHALL show keys for the digits and for deleting, which act on the code field without opening the keyboard of the phone.

#### Scenario: Pad
- **WHEN** the user taps four digits on the pad
- **THEN** the app joins that code, and the phone keyboard did not open

### Requirement: Opening a share link
When the page is opened as `/?c=<code>` with 4 digits, it SHALL join that code without a further action. It SHALL remove the code from the address before any other script of a third party runs. A `c` that is not 4 digits SHALL lead to the home screen without a message.

#### Scenario: Link from the other device
- **WHEN** a user opens `/?c=4821` while the host waits
- **THEN** the page connects, and its address is `/`

#### Scenario: Broken link
- **WHEN** a user opens `/?c=48`
- **THEN** the home screen is shown

### Requirement: Session after a reload
When the feed reports `sessionSaved`, the page SHALL continue that session by itself. A share link with another code SHALL win over the saved session. When `ownItems` is above 0, the page SHALL say that this many files must be chosen again. While the feed reports `reconnecting` and has not named the other device yet, the page SHALL show the transfer screen with `Outro dispositivo` in place of the name.

#### Scenario: Host reloads
- **WHEN** the user reloads the page of the host of `4821` during a session
- **THEN** the page hosts again with `4821` and the other device reconnects

#### Scenario: Files lost by the reload
- **WHEN** `sessionSaved` carries `ownItems` 3
- **THEN** the page says that 3 files must be chosen again, once

#### Scenario: Own link opened by the host
- **WHEN** the tab that hosts `4821` opens `/?c=4821`
- **THEN** it continues as host of `4821` and does not join itself

### Requirement: Connecting screen
While a guest connects, the page SHALL show that it is connecting, the code, and `Cancelar`, which leads to the home screen at once.

#### Scenario: Cancel
- **WHEN** the user activates `Cancelar` while the page connects
- **THEN** the home screen is shown and the attempt has ended

### Requirement: Failed connection
When a first connection fails, the home screen SHALL show the reason next to the code field, in words that say what to do: unknown code, device busy with another one, no direct connection between the two devices, server not reachable, or no free code. The typed code SHALL stay visible for an unknown code. The message SHALL disappear at the next input.

#### Scenario: Unknown code
- **WHEN** the user joins `7305` and no host holds it
- **THEN** the home screen says that `7305` was not found and to check the numbers on the other device

#### Scenario: No direct path
- **WHEN** the session ends with outcome `unreachable`
- **THEN** the message says that the two devices could not connect directly and suggests the same network

### Requirement: Too many attempts
When joining is refused with `rateLimited`, the page SHALL show the remaining seconds, count them down in real time, and accept no code until they have passed.

#### Scenario: Countdown
- **WHEN** the server answers with `retryAfter` 48
- **THEN** the field is disabled and shows 48 seconds, and it accepts a code again after 48 seconds, also when the page was hidden meanwhile

### Requirement: Host that is away
While the feed reports `connecting` with reason `away`, the page SHALL stay on the connecting screen and say that the other device left for a moment and that the connection continues by itself. The page SHALL send no `join` of its own, because the engine repeats it. `Cancelar` SHALL end the session.

#### Scenario: Host returns
- **WHEN** a user opens the link while the host's phone is locked, and the phone is unlocked 1 minute later
- **THEN** the page connects within 10 seconds after the host is back, without a user action

#### Scenario: Host does not return
- **WHEN** the session ends as `joinFailed` with reason `away`
- **THEN** the home screen says that the other device did not come back, and no further join is sent

### Requirement: Waiting screen
A waiting host SHALL see the code in large digits, a QR code of the share link, `Copiar link` and `Copiar código`, and SHALL be able to add items. `Sair` SHALL give up the code and lead to the home screen.

#### Scenario: Copy the link
- **WHEN** the user activates `Copiar link` with code `4821`
- **THEN** the clipboard holds `<origin>/?c=4821` and the page confirms it

#### Scenario: Copy refused
- **WHEN** the browser refuses the clipboard
- **THEN** the page says that it could not copy and shows no confirmation

### Requirement: Changed code
When a waiting host gets another code, the page SHALL replace code, QR code and link, and SHALL say that the code changed.

#### Scenario: Server restarted
- **WHEN** the server restarts while a host waits with `4821` and gives it `0937`
- **THEN** the page shows `0937` with its QR code and a message that the code is new

### Requirement: Waiting without a server
While a waiting host has no connection to the server, the page SHALL say so and that it is trying again, because nobody can join then. The message SHALL disappear when the connection is back.

#### Scenario: Wi-Fi off
- **WHEN** the network of a waiting host fails for 20 seconds
- **THEN** the page shows the message during that time and the code again afterwards

### Requirement: Failed attempt of a guest
When a guest does not reach a waiting host, the host SHALL stay on the waiting screen with its code and see a message: that the devices could not connect directly, that the other device needs an update, or that it left.

#### Scenario: Guest behind a blocked network
- **WHEN** the feed reports `waiting` with reason `unreachable`
- **THEN** the code stays on the screen and a message says that a device tried to connect and could not

### Requirement: Connection strip
On the waiting, connecting and transfer screens a strip SHALL show this device, the other device and the line between them. The line SHALL be solid only while the link works. The name of the other device SHALL be shown as soon as it is known. The state SHALL also be given in words, not by colour or line style alone.

#### Scenario: Connected
- **WHEN** the link to `Galaxy de Ana` opens
- **THEN** the strip shows a solid line and `Galaxy de Ana`

### Requirement: Same-network badge
While the link works and the feed reports `lan` true, the strip SHALL show the label that all Drop clients use for the same network.

#### Scenario: Different networks
- **WHEN** the feed reports `lan` false
- **THEN** no badge is shown

### Requirement: Reconnecting
From `reconnecting` until the link is back, the page SHALL show the transfer screen with one message: that the connection dropped, that it is trying again, and what happens to the transfers. With the browser engine this SHALL be `Se um download foi interrompido, baixe de novo quando a conexão voltar.`, with a native engine `Tudo continua de onde parou.` Items that continue SHALL be shown as waiting for the other device, without speed or remaining time.

#### Scenario: Short loss
- **WHEN** the feed reports `reconnecting`, `connecting` and `connected`
- **THEN** the message appears once, without the steps in between, and disappears when the link is back

### Requirement: Hint on phones
On a phone the page SHALL say once per session, when the first transfer starts, to keep this screen open until it has finished, because a phone can stop a page in the background.

#### Scenario: First transfer on a phone
- **WHEN** the first transfer of a session starts on a phone
- **THEN** the hint appears, and it does not appear for later transfers of the session

#### Scenario: Computer
- **WHEN** a transfer starts on a computer
- **THEN** the hint does not appear

### Requirement: No way back to a code that is gone
When a guest's session ends as `lost` with reason `invalid`, the code no longer leads to its host. The page SHALL NOT offer to join that code again: no `Tentar de novo` after a link was open, and an empty code field on the home screen when no link was open.

#### Scenario: Code that is gone after a link
- **WHEN** a guest's session ends as `lost` with reason `invalid` after a link was open
- **THEN** the page says that the connection was lost and offers the way home, but no `Tentar de novo`

#### Scenario: Code that is gone before a link
- **WHEN** a guest's session ends as `lost` with reason `invalid` before any link was open
- **THEN** the home screen says that the code stopped being valid, and its code field is empty

### Requirement: Session ended by the other side
When a session ends after a link was open and not by this user, the page SHALL stay on the transfer screen with all items, say why it ended, and offer the way home. A guest whose session ended as `lost` without a reason SHALL also get `Tentar de novo`, which joins the same code. Received texts and finished files SHALL stay usable. Nothing can be downloaded any more.

#### Scenario: Peer ends the session
- **WHEN** the other user ends the session
- **THEN** the page says that the other device ended the connection, and a received text can still be copied

#### Scenario: Opened in another tab
- **WHEN** the session ends as `replaced`
- **THEN** the page says that the session continues in another tab

#### Scenario: Second attempt fails
- **WHEN** the user activates `Tentar de novo` and the code no longer exists
- **THEN** the page says so and stays on the transfer screen with all items

### Requirement: Leaving a session
`Sair da sessão` SHALL lead to the home screen at once, also when the session has already ended. A running session SHALL be ended first. When transfers are running or waiting, the page SHALL ask before and name how many.

#### Scenario: Running transfers
- **WHEN** the user activates `Sair da sessão` while 3 files have not finished
- **THEN** the page asks and names 3 files, and the transfers go on until the user confirms

#### Scenario: Nothing running
- **WHEN** the user activates `Sair da sessão` and nothing is running
- **THEN** the home screen is shown at once

#### Scenario: Session already over
- **WHEN** the other user ended the session and this user activates the way home
- **THEN** the home screen is shown at once

### Requirement: Lists on the way home
The way to the home screen SHALL clear both lists when a link was open since the lists were last cleared, so that the next device is not offered the files of this session. When no link was open since then, it SHALL keep the items that the user wants to send.

#### Scenario: After a session
- **WHEN** a user leaves a session in which a link was open, and connects to another device
- **THEN** that device is offered none of the files of the first session

#### Scenario: Shared photos and a wrong code
- **WHEN** three photos were shared to Drop and the user types a code that does not exist
- **THEN** the home screen still says that 3 files are ready to send

#### Scenario: Cancelled while connecting
- **WHEN** a user with files to send activates `Cancelar` before the first link opened
- **THEN** the files are still ready to send

### Requirement: Closing the page
While transfers are running or waiting, the page SHALL let the browser ask before the page is closed or reloaded.

#### Scenario: Tab closed by mistake
- **WHEN** the user closes the tab during a transfer after having used the page
- **THEN** the browser asks for confirmation

#### Scenario: Last bytes still on the way to the disk
- **WHEN** all content of a file has arrived and the browser has not taken the last of it yet
- **THEN** the file still counts as running, and the browser asks

### Requirement: Update needed
When the session ends as `updateNeeded` or `serverUnsupported`, a sheet SHALL say that the two sides have different versions, and SHALL offer `Atualizar agora`, which loads the page again from the server. It SHALL say to update Drop on the other device when the message returns.

#### Scenario: Old page
- **WHEN** a page of an earlier version gets `serverUnsupported` and the user activates `Atualizar agora`
- **THEN** the page of the current version is loaded

### Requirement: Page older than the server
When the server reported another build than that of the page during a session, the page SHALL load itself again when the user returns to the home screen. It SHALL NOT do this during a session, while the home screen shows items, a failure or a countdown, or while the user types a code. It SHALL then wait for the next return to the home screen.

#### Scenario: Deployment during a session
- **WHEN** a new version was deployed during a session and the user leaves the session
- **THEN** the home screen that appears is that of the new version

#### Scenario: Failure on the home screen
- **WHEN** a new version was deployed and a join fails because the code does not exist
- **THEN** the reason stays visible and the page is not loaded again

### Requirement: Two trays
The transfer screen SHALL show own items in `Enviando` and received items in `Recebendo`. In a window of 900 pixels or more both SHALL be visible side by side. In a narrower window they SHALL be two tabs that always show the state of both. The first offer SHALL open `Recebendo` unless the user has already chosen a tab.

#### Scenario: Phone
- **WHEN** a transfer runs in each direction on a phone and `Recebendo` is open
- **THEN** the tab `Enviando` shows its speed and progress

#### Scenario: Window made wider
- **WHEN** a user widens the window from 600 to 1200 pixels during a transfer
- **THEN** both trays are visible, and no item, selection or running transfer is lost

### Requirement: Tray summary
Each tray SHALL show how many of its files are finished and how many there are, the bytes transferred, and, while something runs, the total speed and progress. Texts SHALL NOT count as files. Offers that nobody pulled SHALL NOT count in the progress.

#### Scenario: Mixed tray
- **WHEN** `Recebendo` holds 97 finished files, 143 waiting ones, 8 offers and one text
- **THEN** it shows `97 de 248 prontos`, and its progress refers to 240 files

### Requirement: Empty trays
An empty `Enviando` SHALL say what can be sent and how to add it. An empty `Recebendo` SHALL say that what the other device sends appears there.

#### Scenario: Just connected
- **WHEN** two devices have connected and nobody has added anything
- **THEN** both trays show their hint and no list

### Requirement: States of received items
A received file SHALL show its name, size and state in the words of the shared catalog: available, `na fila`, running, `esperando quem envia voltar` while a native engine reports `interrupted`, `concluído`, or `falhou` with the reason. A file that was pulled while there is no link SHALL be shown as `na fila`.

#### Scenario: No space
- **WHEN** a native engine reports a download as failed with reason `space`
- **THEN** its row shows the reason of the catalog and offers `Tentar de novo`

#### Scenario: Session ended during a download
- **WHEN** a session ends while a file is being received
- **THEN** its row is failed and says that the session ended, and offers no action to download

### Requirement: Interrupted download in a row
An offered file with a reason SHALL say below its state what happened, and SHALL offer `Baixar` while a session runs. The sentence SHALL be true without a session too. For `interrupted`: `O download foi interrompido. Se um arquivo ficou na pasta de downloads, ele está incompleto, mesmo que o navegador mostre que terminou.` For `refused`: `O navegador não começou o download. Permita vários downloads neste site.`

#### Scenario: Link lost during a download
- **WHEN** the browser engine loses the link while a file is received
- **THEN** the row is an offer that says that the download was interrupted, and no row says `concluído`

#### Scenario: Session over
- **WHEN** the session ends after a download was interrupted
- **THEN** the row keeps its sentence, offers no `Baixar`, and asks for nothing that needs a session

#### Scenario: Cut file that the browser shows as finished
- **WHEN** the service worker stopped during a download, and the browser lists the cut file as finished
- **THEN** the row says that a file in the downloads folder is incomplete, whatever the browser shows

### Requirement: Interrupted second download in a row
A finished file with the reason `interrupted` SHALL stay `concluído` and SHALL say `O novo download não terminou. Se ele deixou um arquivo na pasta de downloads, esse arquivo está incompleto. O do download anterior está completo.` With `refused` it SHALL show the sentence of an offered file.

#### Scenario: Second download cancelled
- **WHEN** a user downloads a finished file again and cancels it in the browser
- **THEN** the row says `concluído`, that the new download did not finish, and that the earlier file is whole

### Requirement: Interrupted downloads in a folder
A folder that holds offered or finished files with a reason SHALL show one sentence: that of `refused` if it occurs, else that of an interrupted offered file, else that of a finished one. When downloads are interrupted, one message SHALL say `O download foi interrompido.`, once for a zip and once for all that end together.

#### Scenario: Folder interrupted
- **WHEN** the link is lost while a folder of 240 files is downloaded
- **THEN** the row of the folder is an offer that says that the download was interrupted, and one message appears

#### Scenario: Second download of a folder cut
- **WHEN** a finished folder is downloaded again and the user cancels it in the browser
- **THEN** its row says `concluído`, that the new download did not finish, and that the earlier one is whole

### Requirement: Files of a running zip
While several files are received as one zip, none of them SHALL be shown as `concluído` before the whole zip is complete. The row of their folder SHALL count the files that have arrived completely, and the summary of the tray SHALL count only finished files.

#### Scenario: Half of a folder
- **WHEN** 98 of 240 files of a zip have arrived
- **THEN** the row of the folder shows `98 de 240`, and the tray says that none of these files is ready

### Requirement: Files that are no longer offered
An offer that is withdrawn before it was pulled SHALL disappear. A waiting, running or interrupted download that is withdrawn SHALL stay as failed, saying that the other device no longer offers it. A download that had already failed SHALL keep its own reason, and an offer with a reason SHALL stay as no longer offered with the sentence of its reason. Such rows SHALL offer no `Tentar de novo`, and removing them SHALL send nothing.

#### Scenario: Withdrawn during a download
- **WHEN** the sender removes a file while it is being received
- **THEN** the row stays and says that the other device no longer offers the file

#### Scenario: Withdrawn after an interruption
- **WHEN** a download was interrupted and the sender then removes the file
- **THEN** the row says that the other device no longer offers the file, and still says that a file left in the downloads folder is incomplete

#### Scenario: File changed on the sending device
- **WHEN** a download fails with reason `changed` and the offer is then withdrawn
- **THEN** the row keeps the reason that the file changed, and offers only to remove it

### Requirement: States of sent items
An own item SHALL show its name, size and state in the words of the shared catalog: `esperando o outro dispositivo`, `na fila`, `enviando`, `entregue`, `recusado`, or `falhou` with the reason. `entregue` SHALL be shown only for state `delivered`.

#### Scenario: Confirmation missing
- **WHEN** all bytes of a file were sent and the other device has not confirmed it
- **THEN** the row says `enviando` and not `entregue`

#### Scenario: File edited
- **WHEN** an own item fails with reason `changed`
- **THEN** the row says that the file changed and advises to add it again

### Requirement: Advice for a failed item
A failed item SHALL show the reason in the words that all Drop clients share. Where the user can do something, the page SHALL add advice of its own after the reason: free space for `space`, add the file again for `changed` of an own item, close the other program for `inUse`.

#### Scenario: Disk full
- **WHEN** a native engine reports a download as failed with reason `space`
- **THEN** the row shows the shared reason and the advice to free space and try again

#### Scenario: Reason without advice
- **WHEN** an item fails with reason `unknown`
- **THEN** the row shows the shared reason alone

### Requirement: Progress of a running item
A running item SHALL show a progress bar, the bytes done and in total, the speed, and the remaining time. The speed SHALL be an average over about 3 seconds. The remaining time SHALL appear only when a speed is known. Bytes from an earlier attempt that an engine kept SHALL count as done and not as speed.

#### Scenario: Running download
- **WHEN** a file of 3.2 GiB is at 1.3 GiB with an average of 38.3 MiB/s
- **THEN** its row shows `1,3 GB de 3,2 GB`, `38,3 MB/s` and `51 s`

#### Scenario: Continued download
- **WHEN** a native engine continues a download of 1 GB at 300 MB
- **THEN** the bar starts at 30 percent, and the first speed shown does not include the 300 MB

### Requirement: Folders
Items whose names hold folders SHALL be grouped by folder, on every level. A folder SHALL be one row with the number of files, their total size, and the most urgent state of its files: running, waiting, failed, offered, finished. Opening it SHALL show its content with a way back. While it runs, its row SHALL show finished and total files, speed and remaining time.

#### Scenario: Folder of photos
- **WHEN** a peer offers 240 files under `Fotos Viagem/`
- **THEN** `Recebendo` shows one row `Fotos Viagem` with 240 files and their size

#### Scenario: Opened folder disappears
- **WHEN** the user is inside a folder and its last item is removed
- **THEN** the nearest folder above it that still has items is shown

### Requirement: Text items
A text item SHALL be shown in its tray with its complete text, with line breaks, and with web addresses as links that open in a new tab. A text of more than 12 lines SHALL be shortened with `Mostrar tudo`, which shows it completely in the same place. `Copiar` SHALL copy the text exactly as it was received.

#### Scenario: Address in a text
- **WHEN** a peer sends a text with `https://fotos.example/viagem`
- **THEN** the address is a link, and `Copiar` puts the whole text into the clipboard

#### Scenario: Other schemes
- **WHEN** a text contains `javascript:alert(1)`
- **THEN** it is shown as plain text and is no link

### Requirement: Downloading
While a session runs, each offered file SHALL have `Baixar`, and each failed one that is still offered `Tentar de novo`. A folder SHALL have `Baixar` for its offered files, or, when none is offered, `Tentar de novo` for its failed ones, so that one unreadable file does not fail its zip each time. One user action SHALL cause one `pull` command.

#### Scenario: Folder
- **WHEN** the user downloads a folder with 200 offered and 40 finished files
- **THEN** one `pull` with the 200 files is sent

#### Scenario: Folder with an unreadable file
- **WHEN** a zip of 200 files failed because one of them could not be read, and the user activates `Baixar` on the folder
- **THEN** one `pull` with the other 199 files is sent

### Requirement: Downloading everything
`Baixar todos` SHALL download every offered file of `Recebendo` with one `pull` command, and SHALL name their number and size where there is room. Failed files SHALL NOT be part of it.

#### Scenario: Download all
- **WHEN** 7 files are offered and 1 has failed, and the user activates `Baixar todos`
- **THEN** the 7 offered files are pulled and the failed one is not

### Requirement: Cancelling
Every waiting, running or interrupted item, and every folder that has some, SHALL have an action to cancel it, on every screen size. A cancelled download SHALL return to the offers, where it can be downloaded again. A cancelled second download SHALL leave its file finished. A cancelled own item SHALL leave the list. One user action SHALL cause one command, also for a folder.

#### Scenario: Cancel a download on a phone
- **WHEN** the user cancels a running download on a phone, also one whose last bytes the browser has not taken
- **THEN** it stops within 1 second, its row is an offer again, and the next waiting file starts

#### Scenario: Cancel one file of a zip
- **WHEN** the user cancels one waiting file of a folder that is downloaded as a zip
- **THEN** the whole zip ends, that file is an offer without a note, and the others are offers that say that the download was interrupted

#### Scenario: Cancel a folder
- **WHEN** the user cancels a folder with 5,000 waiting files
- **THEN** one `stop` with their ids is sent

### Requirement: Removing from the list
Every item that is not waiting or running SHALL have an action to take it out of the list. For 6 seconds the page SHALL offer `Desfazer`, and SHALL send the command only after that time or before the user leaves the session. A removed offer SHALL then be reported to the sender as declined.

#### Scenario: Undo
- **WHEN** the user removes an offer and activates `Desfazer` within 6 seconds
- **THEN** the offer is back in its place and the sender never saw it as declined

#### Scenario: No undo
- **WHEN** 6 seconds pass
- **THEN** the sender shows the item as declined

### Requirement: Downloading a file again
A finished file SHALL offer `Baixar de novo` while the feed reports it with `again`, and nothing in its place otherwise. A folder SHALL offer it for all such files together when it has nothing offered or failed. It SHALL send one `pull`. The page SHALL offer no other way to save a received file, because a download goes to the downloads folder by itself.

#### Scenario: Deleted by mistake
- **WHEN** a user activates `Baixar de novo` on a finished file
- **THEN** one `pull` is sent, the row shows a running download, and at its end `concluído` and `Baixar de novo` again

#### Scenario: Other device gone
- **WHEN** the feed reports the finished file without `again`
- **THEN** the row says `concluído` and offers only `Remover`

### Requirement: Items on the home screen
When there are items without a session, the home screen SHALL say so above the two ways to connect: how many items are ready to send. It SHALL have an action to discard them, which asks for a second activation. Hosting or joining SHALL keep the items to send.

#### Scenario: Shared from another app
- **WHEN** three photos were shared to Drop
- **THEN** the home screen says that 3 files are ready to send, and they are offered after connecting by either way

#### Scenario: Unwanted files
- **WHEN** a website made the browser hand files to Drop, and the user discards the items to send
- **THEN** no copy of them is stored any more, and nothing was sent

### Requirement: Window that receives only small files
While `browserInfo` carries a `fileLimit`, the page SHALL say in `Recebendo` up to which size this window can receive at a time, and SHALL name the way out: `Esta janela só recebe até {size} por vez. Para receber mais, use uma janela normal de um navegador atualizado ou o aplicativo para computador.`

#### Scenario: Private window
- **WHEN** a peer offers files to a private window with a limit of 512 MiB
- **THEN** `Recebendo` shows the limit `512 MB` and the suggestion before anything is downloaded

### Requirement: Download that is too large for the window
When the feed refuses a `pull`, a message SHALL say for `fileLimit` `Este arquivo é grande demais para esta janela. Use uma janela normal de um navegador atualizado ou o aplicativo para computador.`, and for `zipLimit` `Estes arquivos juntos são grandes demais para esta janela. Baixe menos de cada vez, ou use uma janela normal de um navegador atualizado ou o aplicativo para computador.` The files SHALL stay offers.

#### Scenario: Folder above the limit
- **WHEN** a user downloads a folder of 2 GiB in a private window with a limit of 512 MiB
- **THEN** the message for several files appears, no file is shown as failed, and each smaller file of it can be downloaded

#### Scenario: One file above the limit
- **WHEN** a user downloads a file of 600 MiB there
- **THEN** the message does not advise to download fewer files

### Requirement: Long lists stay fast
With 5,000 items in one tray, also all in one folder, a tray SHALL hold at most 100 rows in the document, plus the one with the focus. Opening a folder, scrolling and progress events SHALL cause no task above 100 milliseconds on the main thread, measured in headless Chrome with the processor slowed down 4 times. Scrolling position and keyboard focus SHALL survive changes of other rows.

#### Scenario: Large folder
- **WHEN** a folder with 5,000 files is opened and scrolled to its end while 10 progress events per second arrive, with the processor slowed down 4 times
- **THEN** no task on the main thread lasts longer than 100 milliseconds, and the document never holds more than 101 rows of that tray

#### Scenario: Focus while the list changes
- **WHEN** the focus is on the action of a row and 50 other items change their state
- **THEN** the focus stays on that action

### Requirement: Adding items
On the waiting and transfer screens the user SHALL be able to add files, a folder or a text, and `Colar o que copiei`. Files and folders SHALL come from the dialogs of the browser. Where the browser cannot choose a folder, the entry for folders SHALL be left out; on Android, iOS and iPadOS it SHALL always be left out, because browsers there report the ability without having it. An entry of a folder that cannot be read SHALL be named in a message.

#### Scenario: Two files
- **WHEN** the user chooses two files
- **THEN** both appear in `Enviando`, and a message says that 2 files were added

#### Scenario: Unreadable file
- **WHEN** the feed reports `addedProblem` with reason `read` for `fotos/a.jpg`
- **THEN** a message names `fotos/a.jpg`

### Requirement: Dragging files onto the page
While files or folders are dragged over the window on the waiting and transfer screens, an overlay SHALL cover the page and say where they will go. Dropping them anywhere SHALL add them. Dropping files on any other screen SHALL neither open nor load them.

#### Scenario: Drop during a session
- **WHEN** a user drops two files and a folder anywhere on the window
- **THEN** all files appear in `Enviando` and the overlay disappears

#### Scenario: Drop on the home screen
- **WHEN** a user drops a file on the home screen
- **THEN** the page stays as it is, and the browser does not open the file

### Requirement: Pasting
On the waiting and transfer screens, pasting outside a text field SHALL add pasted files, and SHALL open the text sheet filled with a pasted text. `Colar o que copiei` SHALL do the same with the clipboard. A text SHALL be sent only after the user confirmed it.

#### Scenario: Screenshot
- **WHEN** a user copies a screenshot and presses Ctrl+V during a session
- **THEN** the picture appears in `Enviando`

#### Scenario: Clipboard refused
- **WHEN** the user activates `Colar o que copiei` and the browser refuses to read the clipboard
- **THEN** the text sheet opens empty and says to paste there

### Requirement: Sending a text
The text sheet SHALL send a text of 1 to 16,384 bytes. An empty text or one of only white space SHALL NOT be sent. While the text is too long, the sheet SHALL say so and keep it, and SHALL NOT send it.

#### Scenario: Too long
- **WHEN** the user pastes a text of 20,000 bytes
- **THEN** the sheet says that the text is too long and that a file can be sent instead, and nothing is sent

### Requirement: Settings
`Configurações` SHALL hold the name of this device with at most 40 characters, the choice between choosing downloads and downloading everything automatically, and the notification at the end of transfers. `Salvar` SHALL store them, and closing the sheet in any other way SHALL discard changes. Automatic download SHALL take effect at once, also in a session, and the name at the next connection to the server.

#### Scenario: Automatic download during a session
- **WHEN** the user turns automatic download on while 5 files are offered and saves
- **THEN** the 5 files are downloaded

#### Scenario: Empty name
- **WHEN** the user deletes the name and activates `Salvar`
- **THEN** the default name is used again, and the field shows it as a hint

### Requirement: Default name of the device
While the user has chosen no name, the app SHALL give the engine a default name in pt-BR that states the kind of device, for example `Celular Android`, `iPhone` or `Computador Windows`. It SHALL do so before the first connection, also when the page was opened by a share link.

#### Scenario: First connection
- **WHEN** a user opens a share link on a new Android phone
- **THEN** the other device shows `Celular Android`

### Requirement: Statistics
`Estatísticas` SHALL show files and bytes sent and received on this device since the first use. A received file SHALL count for each complete download, a sent one once, however often the same device downloads it. Texts, cancelled, interrupted and failed transfers SHALL NOT count. Resetting SHALL need a second activation of the same button.

#### Scenario: Reload during a session
- **WHEN** a page received three files, is reloaded, and the same peer offers them again
- **THEN** the three files are counted once

#### Scenario: Second download cancelled
- **WHEN** a finished file is downloaded again and the download is cancelled
- **THEN** neither device counts anything for it

#### Scenario: Reset
- **WHEN** the user activates the button once and closes the sheet
- **THEN** nothing is reset

### Requirement: About
`Sobre o Drop` SHALL say that files go directly between the devices and are stored nowhere on the way, and SHALL show the PIX key with a button to copy it, the build identifier, and the contact address.

#### Scenario: Version
- **WHEN** the server was built with `3372a14` and the user opens the sheet
- **THEN** it shows `3372a14`

### Requirement: First run
At the first use the page SHALL ask in two steps for the name of the device, with the default as a hint, and for the download mode. It SHALL do so only on the home screen without a session, a share link or shared files. Until then the defaults SHALL apply.

#### Scenario: First visit
- **WHEN** a new user opens `/`
- **THEN** the two steps are shown once, and not at the next visit

#### Scenario: First visit through a share link
- **WHEN** a new user opens `/?c=4821`
- **THEN** the page connects without the two steps, and they appear when the user is on the home screen later

### Requirement: Donation reminder due
Each load of the page SHALL count as one visit on this device. The reminder SHALL be due when the count is at least 25 above the count at which it was last closed, and SHALL stay due until it is closed.

#### Scenario: First reminder
- **WHEN** the page is opened for the 25th time
- **THEN** the reminder is due

#### Scenario: Next interval
- **WHEN** the reminder is closed at visit 30
- **THEN** it is due again at visit 55 and not before

### Requirement: Donation reminder on an idle home screen
A due reminder SHALL be shown only on the home screen with no sheet open, no items, no share link and no session starting. Otherwise it SHALL wait for that state. It SHALL show the PIX key with a button to copy it. Copying SHALL NOT close it. It SHALL NOT offer to stop future reminders.

#### Scenario: Opened by a share link
- **WHEN** the reminder is due and the page is opened by a share link
- **THEN** it is not shown during the session, and it is shown when the user is back on the home screen

#### Scenario: Copy the key
- **WHEN** the user copies the PIX key
- **THEN** the page confirms it, the reminder stays open, and it is still due until it is closed

### Requirement: Messages
Short messages SHALL appear for results that are not visible elsewhere. At most 3 SHALL be visible. A message SHALL disappear after 3 seconds, or after 6 seconds when it has an action or reports an error, and SHALL stay while the pointer or the focus is on it. It SHALL never cover the buttons at the bottom of the screen.

#### Scenario: Several failures
- **WHEN** 20 files fail within a second
- **THEN** one message names the number of failed files, instead of 20 messages

### Requirement: Developer mode
Five taps on the logo within 2 seconds SHALL turn on the developer mode, and one tap SHALL turn it off. The logo SHALL look different while it is on. While it is on, the page SHALL write the events and commands of the feed to the console of the browser, without the content of texts and without the code. It SHALL stay on after a reload.

#### Scenario: Turn on
- **WHEN** a user taps the logo five times within 2 seconds
- **THEN** a message confirms it, and the next events appear in the console

### Requirement: Usage measurement
A deployed server SHALL measure page visits with Google Analytics, as v1 did, and a build without a build identifier SHALL not load it. No measured address, title or event SHALL contain a code, a name of a device or file, or a text. The app SHALL work when the service is blocked.

#### Scenario: Opened by a share link
- **WHEN** a user opens `/?c=4821` on the deployed server
- **THEN** no request to the analytics service contains `4821`

#### Scenario: Local build
- **WHEN** the page is served by a build with identifier `dev`
- **THEN** no request is made to the analytics service

### Requirement: Language and source of texts
Every text the user can see SHALL be in pt-BR and SHALL come from the text catalog that all Drop clients share, including texts filled in by scripts, labels for screen readers, the web manifest and notifications. Sizes, speeds and times SHALL be written exactly as the other Drop clients write them.

#### Scenario: Size
- **WHEN** an item has 1,395,864,371 bytes
- **THEN** its size is shown as `1,3 GB` in the web app and in the CLI

#### Scenario: Same reason in two clients
- **WHEN** a transfer fails with reason `space` in the web app and in the CLI
- **THEN** both show the reason from the same entry of the catalog

#### Scenario: Same thing in two clients
- **WHEN** the web app and the CLI name an action, a state or a device that both have
- **THEN** both use the same words, for example `Gerar um código` and `dispositivo`

### Requirement: Foreign text
Names and texts from the other device SHALL be shown as plain text and never as markup. Control characters and direction controls in the name of the other device SHALL be removed before it is shown.

#### Scenario: Markup in a file name
- **WHEN** a peer offers a file named `<img src=x onerror=alert(1)>.txt`
- **THEN** the row shows this name literally, cleaned as `file-transfer` states, and nothing runs

### Requirement: Light and dark
The page SHALL follow the colour scheme of the system, also when it changes while the page is open. It SHALL offer no switch of its own.

#### Scenario: Evening mode
- **WHEN** the system changes from light to dark during a transfer
- **THEN** the page becomes dark without a reload

### Requirement: Readable text
The base text size SHALL be 16 pixels, and no text SHALL be smaller than 14 pixels. Text SHALL have a contrast of at least 4.5 to 1 against its background, and borders and icons that carry meaning at least 3 to 1, in both colour schemes. Meaning SHALL NOT depend on colour alone.

#### Scenario: Measured colours
- **WHEN** the colour pairs of the page are measured in light and in dark
- **THEN** none is below these values

### Requirement: Window sizes and enlarged text
All functions SHALL be usable in windows from 320 pixels wide, without horizontal scrolling, and with the text enlarged to 200 percent.

#### Scenario: Small phone
- **WHEN** the transfer screen is shown in a window of 320 by 568 pixels
- **THEN** both tabs, the list and both buttons at the bottom are reachable

### Requirement: Controls
Everything that can be activated SHALL be a real button, link or form control with a name that a screen reader can read, which includes the item it acts on. Its touch area SHALL be at least 44 by 44 pixels, except for an address inside a received or sent text, which keeps the height of its line so that a tap never opens the address of another line.

#### Scenario: Row action
- **WHEN** a screen reader reaches the cancel action of `Aniversário da Bia.mp4`
- **THEN** it reads a button whose name contains `Cancelar` and the file name

### Requirement: Keyboard
All functions except dragging SHALL work with the keyboard alone, with a visible focus. Escape SHALL close menus and sheets that may be closed, and the focus SHALL return to the control that opened them. When the screen changes, the focus SHALL move to the heading of the new screen. The tabs SHALL be operated with the arrow keys.

#### Scenario: Whole session by keyboard
- **WHEN** a user hosts, sends a file, downloads all offers and leaves the session without a pointer
- **THEN** every step is possible and the focus is visible at each one

### Requirement: Announcements
Screen readers SHALL announce changes of the connection, messages and errors of the code field. They SHALL NOT announce progress or each item of a list that changes.

#### Scenario: Large folder arrives
- **WHEN** 240 files are offered at once
- **THEN** at most one announcement says that files were offered

### Requirement: Reduced motion
When the system asks for reduced motion, the page SHALL show no movement except progress bars that follow real progress.

#### Scenario: Waiting
- **WHEN** reduced motion is on and a host waits
- **THEN** nothing on the waiting screen moves, and words say that it is waiting

### Requirement: Browser that cannot run Drop
When `browserInfo` lists something in `missing`, or the scripts of the page cannot run, the page SHALL say that this browser or address cannot be used, name what helps, and disable both ways to connect.

#### Scenario: Plain address in the local network
- **WHEN** the page is opened over HTTP by an address of the local network
- **THEN** it says that Drop needs a secure address, and `Gerar um código` is disabled

#### Scenario: Scripts off
- **WHEN** scripts are turned off in the browser
- **THEN** the page says that Drop needs JavaScript
