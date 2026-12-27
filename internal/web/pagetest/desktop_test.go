package pagetest

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"drop/internal/build"
	"drop/internal/config"
	"drop/internal/text"
	"drop/internal/web"
	"drop/internal/web/assets"
	"drop/internal/web/enginetest"
)

const (
	folderNotice   = "#folderTrouble"
	fallbackNotice = "#fallbackNotice"
	updateNotice   = "#updateNotice"
	watchedFolders = "#watchedFolders"
	desktopGone    = "#desktopGone"
	showInFolder   = "[data-action=showInFolder]"
)

func desktopFolder(id, name string) event {
	return event{"type": "desktopFolder", "addedId": id, "name": name}
}

func commandFailed(command, reason string) event {
	return event{"type": "commandFailed", "command": command, "reason": reason}
}

// storedFile is a received file that the app has finished.
func storedFile(id, name string) []event {
	done := received(id, "done")
	done["savedAs"] = name
	return []event{offer(id, name, 5), received(id, "pulled"), done}
}

// Covers "Host on the desktop", "Start page" of "No installation offers" and
// "Content policy" for the scripted app.
func TestDesktopStartPage(t *testing.T) {
	d := openDesktop(t, "")
	d.load()
	d.attach(linuxInfo(nil))
	d.wantScreen("home")
	d.wantVisible(hostButton+":enabled", true)
	d.click("[popovertarget=appMenu]")
	if got := d.text("#appMenu"); strings.Contains(got, text.MenuInstall) || !strings.Contains(got, text.MenuAbout) {
		t.Errorf("the menu holds %q", got)
	}
	d.press("\x1b")
	d.openMenu(aboutSheet)
	d.wantText("#version", build.Version)
	d.press("\x1b")
	if !d.is(`navigator.serviceWorker.getRegistrations().then((all) => all.length === 0)`) {
		t.Error("the page registered a service worker")
	}
	if !d.is(`!document.querySelector("link[rel=manifest]")`) {
		t.Error("the page has a manifest")
	}

	d.click(hostButton)
	d.wantSent(event{"type": "host"})
	d.tell(hostSession, codeIs("4821"))
	d.wantScreen("waiting")
	d.waitFor(`document.querySelector("#waiting img").naturalWidth > 0`)
	d.do(`navigator.clipboard.writeText = async (text) => { window.copied = text; }`)
	d.click("#copyLink")
	d.waitFor("window.copied")
	if got := enginetest.Eval[string](t, d.Page, "copied"); got != publicSite+"/?c=4821" {
		t.Errorf("the link is %q", got)
	}
	d.wantOwnRequests()
}

// Each control is there only with what desktopInfo says.
func TestDesktopControls(t *testing.T) {
	d := openDesktop(t, "")
	for name, c := range map[string]struct {
		info                                         event
		fallback, update, trouble, menuEntry, wasSet bool
	}{
		"Linux":                    {info: linuxInfo(nil), menuEntry: true},
		"Windows":                  {info: linuxInfo(event{"platform": "windows", "menuEntry": nil})},
		"Default browser":          {info: linuxInfo(event{"window": "tab"}), fallback: true, menuEntry: true},
		"New release":              {info: linuxInfo(event{"updateLink": publicSite + "/x"}), update: true, menuEntry: true},
		"Chosen folder":            {info: linuxInfo(event{"downloadDirSet": true}), menuEntry: true, wasSet: true},
		"Folder that is not there": {info: linuxInfo(event{"downloadDirOk": false}), trouble: true, menuEntry: true},
	} {
		t.Run(name, func(t *testing.T) {
			d := d.in(t)
			d.load()
			d.attach(c.info)
			d.wantVisible(fallbackNotice, c.fallback)
			d.wantVisible(updateNotice, c.update)
			d.wantVisible(folderNotice, c.trouble)
			d.wantVisible(watchedFolders, false)
			d.wantVisible(desktopGone, false)
			d.wantText("#chooseFiles", "Escolher arquivos")
			d.wantText("#chooseFolder", "Escolher pasta")
			d.openMenu(settingsSheet)
			d.wantText("#downloadDirPath", "/home/ana/Downloads")
			d.wantVisible("#downloadDirTrouble", c.trouble)
			d.wantVisible("#resetDownloadDir", c.wasSet)
			d.wantVisible("#menuEntry", c.menuEntry)
		})
	}
}

// None of the controls of the desktop app is on the public page.
func TestDesktopControlsAreNotPublic(t *testing.T) {
	page := openShell(t, "/")
	page.atEachSize(t, "Public page", "/", func(p *feedPage, wide bool) {
		words := []string{
			text.ChooseFiles, text.ChooseFolder, text.ShowInFolder, text.WatchedFolder, text.OpenDownloads, text.DownloadDir,
			text.AddToMenu, text.RemoveFromMenu, text.QuitDrop, text.FallbackNotice, text.DownloadNewVersion,
			text.UpdateAvailable(""), text.AppUnreachable, text.AppEnded, text.OpenElsewhere, text.UpdateApp,
			text.MenuEntryAdded,
		}
		wantNone := func(screen string) {
			p.t.Helper()
			shown := enginetest.Eval[string](p.t, p.Page, "document.body.innerText")
			labels := enginetest.Eval[string](p.t, p.Page, `Array.from(document.querySelectorAll("[title], [aria-label]"))
				.filter((element) => element.checkVisibility({visibilityProperty: true}))
				.map((element) => element.title + element.ariaLabel).join()`)
			for _, word := range words {
				if strings.Contains(shown+labels, word) {
					p.t.Errorf("%s: the public page says %q", screen, word)
				}
			}
		}
		p.attach()
		wantNone("home")
		p.openMenu(settingsSheet)
		wantNone("settings")
		p.press("\x1b")
		p.click("[popovertarget=appMenu]")
		p.wantVisible("#appMenu button:nth-child(3)", true)
		p.press("\x1b")
		p.push(guest4821, connectedTo("Galaxy de Ana", false), ownFile("o1", "fotos/a.jpg", 5))
		p.push(storedFile("r1", "b.txt")...)
		if wide {
			p.wantText("[data-tray=own] footer [data-add=files]", "Arquivos")
		}
		wantNone("transfer")
		p.wantVisible(showInFolder, false)
		p.push(ended("serverUnsupported", nil))
		wantNone("update")
		p.wantVisible("#updateNow", true)
	})
	t.Run("Requests of the page and its worker", func(t *testing.T) {
		d := deploy(t, web.New(web.Config{ServiceWorker: true, Manifest: true}))
		tab := d.tab(t)
		tab.visit(t, "/")
		tab.until(t, `(await navigator.serviceWorker.ready).active.state === "activated" && document.documentElement.dataset.drop === "started"`)
		if d.asked("GET "+assets.Static.URL("ui/shared.js")) == 0 {
			t.Error("the requests of the page were not seen")
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, got := range d.requests {
			if strings.Contains(got.line, "/ui/desktop") {
				t.Errorf("a visitor of the public page got %s", got.line)
			}
		}
	})
}

// Covers "Added folders", "Choosing files" and "Choosing a folder" for the page.
func TestDesktopFolders(t *testing.T) {
	d := openDesktop(t, "")
	t.Run("Empty folder", func(t *testing.T) {
		d := d.in(t)
		d.load()
		d.attach(linuxInfo(nil))
		d.click("#chooseFolder")
		d.wantSent(event{"type": "pickFolder"})
		d.click("#chooseFiles")
		d.wantSent(event{"type": "pickFiles"})
		d.tell(desktopFolder("f1", "fotos"))
		d.wantText(watchedFolders, "fotos Acompanhando")
		d.tell(guest4821, connectedTo("Galaxy de Ana", false))
		d.wantText(watchedFolders, "fotos Acompanhando")
	})
	t.Run("Buttons of the tray", func(t *testing.T) {
		d := d.in(t)
		d.loadConnected(linuxInfo(nil))
		d.wantText("[data-tray=own] footer [data-add=files]", "Escolher arquivos")
		d.wantText("[data-tray=own] footer [data-add=folder]", "Escolher pasta")
		d.wantNoSidewaysScroll("transfer")
		d.click("[data-tray=own] footer [data-add=files]")
		d.wantSent(event{"type": "pickFiles"})
		d.click("[data-tray=own] footer [data-add=folder]")
		d.wantSent(event{"type": "pickFolder"})
	})
	t.Run("Folder removed", func(t *testing.T) {
		d := d.in(t)
		d.load()
		d.attach(linuxInfo(nil), desktopFolder("f1", "fotos"), desktopFolder("f2", "fotos"))
		d.wantText(watchedFolders, "fotos Acompanhando fotos Acompanhando")
		d.click(watchedFolders + " li:last-child button")
		d.wantSent(event{"type": "remove", "ids": []any{"f2"}})
		gone := desktopFolder("f2", "fotos")
		gone["removed"] = true
		d.tell(gone)
		d.wantText(watchedFolders, "fotos Acompanhando")
		// The state after a clear has no folders.
		d.say(snapshot(linuxInfo(nil), usedBefore)...)
		d.tell()
		d.wantVisible(watchedFolders, false)
	})
	t.Run("Folder that cannot be watched", func(t *testing.T) {
		d := d.in(t)
		d.load()
		d.attach(linuxInfo(nil), desktopFolder("f1", "fotos"))
		d.tell(event{"type": "addedProblem", "addedId": "f1", "path": "/home/ana/fotos", "reason": "watch"},
			event{"type": "addedProblem", "addedId": "", "path": "/tmp/x.txt", "reason": "read"})
		d.waitToast("error", text.AddedProblem("read", "/tmp/x.txt"))
		d.wantToasts("error: " + text.AddedProblem("read", "/tmp/x.txt"))
		d.wantText(watchedFolders, "fotos Acompanhando")
	})
}

// Covers "Missing path": the app tells it once, directly after its state, when the
// interface has not started yet.
func TestDesktopMissingPath(t *testing.T) {
	d := openDesktop(t, "")
	d.load()
	d.say(append(snapshot(linuxInfo(nil), usedBefore), event{"type": "addedProblem", "addedId": "", "path": "/tmp/x.txt", "reason": "read"})...)
	d.waitToast("error", text.AddedProblem("read", "/tmp/x.txt"))
}

// Covers "Show in folder".
func TestDesktopShowInFolder(t *testing.T) {
	d := openDesktop(t, "")
	d.loadConnected(linuxInfo(nil), storedFile("r1", "a.jpg")...)
	d.tell(offer("r2", "b.jpg", 5), received("r2", "receiving"))
	d.wantActions(row("received", 1), "Mostrar na pasta: a.jpg", "Remover: a.jpg")
	d.wantActions(row("received", 2), "Cancelar: b.jpg")
	d.click(row("received", 1) + " " + showInFolder)
	d.wantSent(event{"type": "showInFolder", "id": "r1"})
	d.say(commandFailed("showInFolder", "gone")) // "File moved away"
	d.waitToast("error", "O arquivo não está mais lá.")
	if got := d.text(receivedTray); strings.Contains(got, text.Save) {
		t.Errorf("the tray offers to save: %q", got)
	}
}

// Covers "Download folder", "Download folder that cannot be used", "Open the
// download folder" and "Entry in the applications menu" for the page.
func TestDesktopSettings(t *testing.T) {
	d := openDesktop(t, "")
	d.load()
	d.attach(linuxInfo(event{"downloadDir": "/dados/drop", "downloadDirSet": true, "downloadDirOk": false}))
	d.wantText(folderNotice+" p", text.DownloadDirUnusable("/dados/drop"))
	d.click("#chooseUsableDir")
	d.wantSent(event{"type": "pickDownloadDir"})
	d.click(hostButton)
	d.wantSent(event{"type": "host"})
	d.say(commandFailed("host", "folder"))
	d.waitToast("error", "Escolha uma pasta para downloads que possa ser usada e tente de novo.")
	d.wantVisible(hostButton+":enabled", true)

	d.tell(linuxInfo(event{"downloadDir": "/dados/outra", "downloadDirSet": true}))
	d.wantVisible(folderNotice, false)
	d.openMenu(settingsSheet)
	d.wantText("#downloadDirPath", "/dados/outra")
	for button, command := range map[string]event{
		"#pickDownloadDir":  {"type": "pickDownloadDir"},
		"#resetDownloadDir": {"type": "resetDownloadDir"},
		"#openDownloads":    {"type": "openDownloads"},
		"#addToMenu":        {"type": "setMenuEntry", "on": true},
	} {
		d.click(button)
		d.wantSent(command)
	}
	d.wantText("#addToMenu", "Adicionar ao menu")
	d.wantVisible("#removeFromMenu", false)
	d.wantVisible("#menuEntryAdded", false)
	d.tell(linuxInfo(event{"menuEntry": true}))
	d.wantText("#menuEntryAdded", text.MenuEntryAdded)
	d.wantVisible("#addToMenu:disabled", true)
	d.wantText("#removeFromMenu", "Remover do menu")
	d.click("#removeFromMenu")
	d.wantSent(event{"type": "setMenuEntry", "on": false})
	d.tell(linuxInfo(event{"menuEntry": false}))
	d.wantVisible("#menuEntryAdded", false)
	t.Run("Focus of the menu setting", func(t *testing.T) { d.in(t).wantMenuFocusKept() })
	d.press("\x1b")
	t.Run("Places of the menu setting", func(t *testing.T) { d.in(t).wantMenuPlacesKept() })

	// "During a session"
	d.tell(hostSession, codeIs("4821"))
	d.openMenu(settingsSheet)
	d.wantVisible("#pickDownloadDir:disabled", true)
	d.wantVisible("#openDownloads:enabled", true)
	if got := d.text("#downloadDir"); !strings.Contains(got, text.DownloadDirInSession) {
		t.Errorf("the settings say %q", got)
	}
}

// wantMenuFocusKept wants the focus, after the user changed the menu entry, on
// what says the new state, and otherwise where it was. The settings are open and
// there is no entry.
func (d *desktopPage) wantMenuFocusKept() {
	d.t.Helper()
	enter := func(button string, on bool) {
		d.t.Helper()
		d.do(fmt.Sprintf(`document.querySelector(%q).focus()`, button))
		d.press(kb.Enter)
		d.wantSent(event{"type": "setMenuEntry", "on": on})
		d.tell(linuxInfo(event{"menuEntry": on}))
	}
	enter("#addToMenu", true)
	d.wantFocusOn("#menuEntryAdded")
	enter("#removeFromMenu", false)
	d.wantFocusOn("#menuEntryTitle")

	// The app says it without a button of this section.
	d.press("\x1b")
	d.openMenu(settingsSheet)
	d.tell(linuxInfo(event{"menuEntry": true}))
	d.wantFocusOn("#settingsTitle")
	d.press("\x1b")
	d.openMenu(settingsSheet)
	d.wantFocusOn("#settingsTitle")

	// The user went on before the answer.
	d.tell(linuxInfo(event{"menuEntry": false}))
	d.click("#addToMenu")
	d.wantSent(event{"type": "setMenuEntry", "on": true})
	d.click("#openDownloads")
	d.wantSent(event{"type": "openDownloads"})
	d.tell(linuxInfo(event{"menuEntry": true}))
	d.wantFocusOn("#openDownloads")
}

// wantMenuPlacesKept wants nothing of the menu setting to move when the entry
// comes, so that a second click at the same place removes nothing, also where its
// buttons wrap, and nothing wider than the window then. The settings are closed.
func (d *desktopPage) wantMenuPlacesKept() {
	d.t.Helper()
	const box = `document.querySelector("#addToMenu").getBoundingClientRect()`
	const height = `document.querySelector("#menuEntry").getBoundingClientRect().height`
	// The sheet is anchored at the bottom: in the tall windows, where it does not
	// scroll, all of it moves up when something in it grows.
	for _, size := range []struct{ width, height, percent int64 }{{380, 800, 100}, {380, 1400, 100}, {320, 568, 200}, {320, 3600, 200}} {
		screen := fmt.Sprint("settings at ", size.width, "x", size.height, " and ", size.percent, " percent")
		run(d.t, d.Page, chromedp.EmulateViewport(size.width, size.height))
		d.do(fmt.Sprintf(`document.documentElement.style.fontSize = "%d%%"`, size.percent))
		d.tell(linuxInfo(event{"menuEntry": false}))
		d.openMenu(settingsSheet)
		d.wantVisible("#removeFromMenu", false)
		x, y := d.middle("#addToMenu")
		before := enginetest.Eval[[]float64](d.t, d.Page, fmt.Sprintf(`(({left, top, right, bottom}) => [left, top, right, bottom, %s])(%s)`, height, box))

		d.tell(linuxInfo(event{"menuEntry": true}))

		d.wantVisible("#removeFromMenu", true)
		d.wantFits(screen)
		after := enginetest.Eval[[]float64](d.t, d.Page, fmt.Sprintf(`(({left, top, right, bottom}) => [left, top, right, bottom, %s])(%s)`, height, box))
		if !slices.Equal(before, after) {
			d.t.Errorf("%s: the button and the height of the section were %v and are %v", screen, before, after)
		}
		// A disabled button takes no pointer, so what lies behind it is hit.
		hit := enginetest.Eval[string](d.t, d.Page, fmt.Sprintf(`(() => {
			const add = document.querySelector("#addToMenu");
			add.disabled = false;
			const hit = document.elementFromPoint(%f, %f);
			add.disabled = true;
			return hit === add ? "" : hit?.outerHTML.slice(0, 100) ?? "nothing";
		})()`, x, y))
		if hit != "" {
			d.t.Errorf("%s: where the add button was is %s", screen, hit)
		}
		if d.is(fmt.Sprintf(`(() => {
			const remove = document.querySelector("#removeFromMenu").getBoundingClientRect();
			return remove.left < %f && remove.right > %f && remove.top < %f && remove.bottom > %f;
		})()`, before[2], before[0], before[3], before[1])) {
			d.t.Errorf("%s: the remove button covers the place of the add button", screen)
		}
		if !d.is(`document.querySelector("#removeFromMenu").offsetTop > document.querySelector("#addToMenu").offsetTop`) {
			d.t.Errorf("%s: the buttons do not wrap", screen)
		}
		d.press("\x1b")
	}
}

// Covers "Update notice" and "App too old for the server".
func TestDesktopUpdateNotice(t *testing.T) {
	d := openDesktop(t, "")
	link := func(goos string) string {
		server, err := config.ParseServer(func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		return server.AppDownloadLink(goos)
	}
	opens := func(d *desktopPage, selector, address string) {
		d.t.Helper()
		if got := enginetest.Eval[string](d.t, d.Page, fmt.Sprintf(`document.querySelector(%q).href`, selector)); got != address {
			d.t.Errorf("%s leads to %q, want %q", selector, got, address)
		}
		d.click(selector)
		d.wantSent(event{"type": "openLink", "url": address})
	}
	t.Run("New release", func(t *testing.T) {
		d := d.in(t)
		d.load()
		d.attach(linuxInfo(nil))
		d.wantVisible(updateNotice, false)
		d.tell(hostSession, codeIs("4821"), linuxInfo(event{"updateLink": link("linux")}))
		d.wantText(updateNotice+" p", "Há uma versão nova do Drop.")
		opens(d, updateNotice+" a", link("linux"))
		d.tell(connectedTo("Galaxy de Ana", false))
		d.wantScreen("transfer")
		d.wantVisible(updateNotice, false)
	})
	for _, goos := range []string{"linux", "windows"} {
		t.Run("App too old for the server/"+goos, func(t *testing.T) {
			d := d.in(t)
			d.load()
			d.attach(linuxInfo(event{"platform": goos}))
			d.tell(guest4821, ended("serverUnsupported", nil))
			d.wantVisible("#updateNow", false)
			if got := d.text(updateSheet); !strings.Contains(got, text.UpdateApp) || strings.Contains(got, text.UpdateNow) {
				t.Errorf("the sheet says %q", got)
			}
			opens(d, "#downloadNow", link(goos))
		})
	}
	t.Run("App too old for the other device", func(t *testing.T) {
		d := d.in(t)
		d.loadConnected(linuxInfo(nil), offerText("t1", "olá")...)
		d.tell(ended("updateNeeded", nil))
		d.press("\x1b")
		d.wantVisible("#updateEnded", false)
		opens(d, "#downloadEnded", link("linux"))
	})
	t.Run("Server with another build", func(t *testing.T) {
		d := d.in(t)
		d.loadConnected(linuxInfo(nil), event{"type": "server", "state": "connected", "version": "other", "clientVersion": 1})
		d.do("window.sameDocument = true")
		d.click(leaveButton)
		d.wantSent(event{"type": "end"})
		d.say(ended("ended", nil))
		d.wantSent(event{"type": "clear"})
		d.say(snapshot(linuxInfo(nil), usedBefore)...)
		d.waitFor(`document.querySelector("#host:enabled")`)
		d.wantScreen("home")
		if !d.is("window.sameDocument === true") {
			t.Error("the page was loaded again")
		}
	})
}

// dropObjects drops files that a script made, which have no path.
func (d *desktopPage) dropObjects(names ...string) {
	d.t.Helper()
	d.do(fmt.Sprintf(`
		const dataTransfer = new DataTransfer();
		for (const name of %q.split("|")) dataTransfer.items.add(new File(["x"], name));
		dispatchEvent(new DragEvent("drop", {dataTransfer, cancelable: true}))`, strings.Join(names, "|")))
}

// Covers "Drop without a path", "Pasted files" and "Dialogs" for the page.
func TestDesktopRefusedObjects(t *testing.T) {
	d := openDesktop(t, "")
	refuse := func(d *desktopPage, count int, positions ...int) {
		d.t.Helper()
		got := d.sent()
		if got["type"] != "dropped" || got["count"] != float64(count) {
			d.t.Fatalf("command %v, want dropped with %d objects", got, count)
		}
		d.say(event{"type": "dropResult", "batch": got["batch"], "refused": append([]int{}, positions...)})
	}
	t.Run("File from an archive program", func(t *testing.T) {
		d := d.in(t)
		d.loadConnected(linuxInfo(nil))
		d.dropObjects("a.txt", "b.txt")
		refuse(d, 2, 1)
		d.waitToast("error", "O Drop não encontrou b.txt neste computador. Salve como arquivo e use Escolher arquivos ou Escolher pasta.")
	})
	t.Run("Several objects", func(t *testing.T) {
		d := d.in(t)
		d.loadConnected(linuxInfo(nil))
		d.dropObjects("a.txt", "b.txt", "c.txt")
		refuse(d, 3, 0, 2)
		d.waitToast("error", "O Drop não encontrou a.txt e mais 1 neste computador. Salve como arquivos e use Escolher arquivos ou Escolher pasta.")
	})
	t.Run("All added", func(t *testing.T) {
		d := d.in(t)
		d.loadConnected(linuxInfo(nil))
		d.dropObjects("a.txt")
		refuse(d, 1)
		d.tell()
		d.wantToasts()
	})
	t.Run("Screenshot in the clipboard", func(t *testing.T) {
		d := d.in(t)
		d.permit("clipboard-read", browser.PermissionSettingGranted)
		d.permit("clipboard-write", browser.PermissionSettingGranted)
		d.loadConnected(linuxInfo(nil))
		enginetest.Eval[any](t, d.Page, copyPicture)
		d.paste()
		refuse(d, 1, 0)
		d.waitToast("error", "O Drop não encontrou image.png neste computador. Salve como arquivo e use Escolher arquivos ou Escolher pasta.")
	})
	t.Run("Two dialogs", func(t *testing.T) {
		d := d.in(t)
		d.loadConnected(linuxInfo(nil))
		d.say(commandFailed("pickFiles", "busy"))
		d.waitToast("error", "Uma janela de escolha já está aberta.")
	})
}

// Covers "Window stays on the local page" and "Links open outside" for the page.
func TestDesktopLinks(t *testing.T) {
	d := openDesktop(t, "")
	d.loadConnected(linuxInfo(nil), offerText("t1", "veja https://example.com/a?b=1 agora")...)
	d.click(row("received", 1) + " a")
	d.wantSent(event{"type": "openLink", "url": "https://example.com/a?b=1"})
	d.openMenu(aboutSheet)
	d.click(aboutSheet + " a")
	d.wantSent(event{"type": "openLink", "url": "mailto:" + text.ContactAddress})
	d.say(commandFailed("openLink", "system"))
	d.waitToast("error", "Não foi possível abrir o link.")
	targets, err := chromedp.Targets(d.Context())
	if err != nil {
		t.Fatal(err)
	}
	pages := 0
	for _, each := range targets {
		if each.Type == "page" {
			pages++
		}
	}
	if pages > 2 { // with the first one of the browser
		t.Errorf("%d pages are open", pages)
	}
	d.wantOwnRequests()
}

// Covers "Values that the page stores", "Settings of the feed" and "Donation
// reminder" over a second connection, as after a second start of the app.
func TestDesktopStoredValues(t *testing.T) {
	d := openDesktop(t, "")
	d.permit("notifications", browser.PermissionSettingGranted)
	d.load()
	d.attachWith(linuxInfo(nil), event{})
	d.waitFor(`document.querySelector("#setupSheet").open`)
	if got := enginetest.Eval[string](t, d.Page, `document.querySelector("#setupName").placeholder`); got != "notebook-ana" {
		t.Errorf("the default name is %q", got) // "No name"
	}
	d.press("\x1b")
	stored := event{}
	take := func(commands int) (others []event) {
		t.Helper()
		for range commands {
			command := d.sent()
			if command["type"] == "setPageValue" {
				stored[command["key"].(string)] = command["value"]
			} else {
				others = append(others, command)
			}
		}
		return others
	}
	take(1) // setupDone
	d.tell()
	d.openMenu(settingsSheet)
	d.wantChecked(notifyToggle, true) // On until the user turns it off.
	d.toggle(notifyToggle)
	d.do(`document.querySelector("#deviceName").select()`)
	d.insert("Notebook da Ana")
	d.click(saveSettings)
	others := take(2) // notify, and only the changed one of the settings of the feed
	if len(others) != 1 || others[0]["name"] != "Notebook da Ana" {
		t.Errorf("commands %v", others)
	}
	if fmt.Sprint(stored) != fmt.Sprint(event{"notify": "false", "setupDone": "true"}) {
		t.Errorf("stored values %v", stored)
	}

	// The next start, with a name that the CLI has set.
	d.load()
	d.attachWith(linuxInfo(nil), stored, storedSettings("Notebook da Ana", true),
		event{"type": "stats", "uploadFiles": 2, "uploadBytes": 2048, "downloadFiles": 1, "downloadBytes": 5})
	d.wantNoSheet()
	d.openMenu(settingsSheet)
	d.wantChecked(notifyToggle, false)
	d.wantChecked(autoToggle, true)
	if got := enginetest.Eval[string](t, d.Page, `document.querySelector("#deviceName").value`); got != "Notebook da Ana" {
		t.Errorf("the name is %q", got) // "Name set in the CLI"
	}
	d.press("\x1b")
	d.openMenu(statsSheet)
	d.wantText("#sentFiles", "2 arquivos")
	d.wantText("#receivedSize", "5 B")
	d.confirm("#resetStats")
	d.wantSent(event{"type": "resetStats"})
	d.press("\x1b")

	// "Session from the 25th start"
	reminder := event{"type": "reminder"}
	d.load()
	d.say(snapshot(linuxInfo(nil), stored, guest4821, connectedTo("Galaxy de Ana", false), reminder)...)
	d.waitFor(started)
	d.tell()
	d.wantScreen("transfer")
	d.wantNoSheet()
	d.load()
	d.attachWith(linuxInfo(nil), stored, reminder) // "Due"
	d.wantVisible(donationSheet, true)
	d.click(closeDonation)
	d.wantSent(event{"type": "closeReminder"})
	d.wantNoSheet()
}

// Covers "Notice at the end of transfers": with the page hidden, a notification
// appears without a question, and a click raises the window.
func TestDesktopNotification(t *testing.T) {
	d := openDesktop(t, `{
		globalThis.shown = [];
		globalThis.questions = 0;
		const Real = Notification;
		globalThis.Notification = class extends Real {
			constructor(...values) {
				super(...values);
				shown.push({values, notification: this});
			}
			static async requestPermission() {
				questions++;
				return "denied";
			}
		};
	}`)
	d.permit("notifications", browser.PermissionSettingGranted)
	d.loadConnected(linuxInfo(nil), storedFile("r1", "a.txt")...)
	ends := event{"type": "transfersEnded", "received": 1, "delivered": 0, "failed": 0}
	d.setActive(true)
	d.tell(ends)
	if d.is("shown.length > 0") {
		t.Error("a notification appeared while the window was visible and active")
	}

	// hide lies another page over this one, and returns what takes it away.
	hide := func() (show func()) {
		created, err := chromedp.CallBrowser(d.Context(), target.CreateTarget, target.CreateTargetParams{URL: "about:blank"})
		if err != nil {
			t.Fatal(err)
		}
		d.waitFor("document.hidden")
		return func() {
			if _, err := chromedp.CallBrowser(d.Context(), target.CloseTarget, target.CloseTargetParams{TargetID: created.TargetID}); err != nil {
				t.Fatal(err)
			}
			d.waitFor("!document.hidden")
		}
	}
	show := hide()
	d.say(ends)
	d.waitFor("shown.length === 1")
	got := enginetest.Eval[string](t, d.Page, `shown[0].values[0] + " " + shown[0].values[1].body`)
	if want := "As transferências terminaram 1 arquivo recebido."; got != want {
		t.Errorf("the notification says %q, want %q", got, want)
	}
	enginetest.Eval[any](t, d.Page, `{
		window.closings = 0;
		shown[0].notification.close = () => { closings++; };
		shown[0].notification.dispatchEvent(new Event("click"));
	}`)
	d.wantSent(event{"type": "raise"})
	d.wantNothingSent()
	if !d.is("closings === 1 && questions === 0") {
		t.Error("the click did not close the notification, or the page asked for the permission")
	}
	show()

	// The setting off.
	d.load()
	d.attachWith(linuxInfo(nil), event{"setupDone": "true", "notify": "false"})
	d.tell(append([]event{guest4821, connectedTo("Galaxy de Ana", false)}, storedFile("r1", "a.txt")...)...)
	show = hide()
	d.say(ends, storedSettings("depois", false))
	d.waitFor(`document.querySelector("` + ownName + `").textContent === "depois"`)
	if !d.is("shown.length === 0 && questions === 0") {
		t.Error("a notification appeared although the setting is off")
	}
	show()
}

// Covers "Window visible but not active" of "Notice at the end of transfers",
// which is a rule of the app's own window only.
func TestDesktopNotificationByFocus(t *testing.T) {
	d := openDesktop(t, `{
		globalThis.shown = [];
		globalThis.Notification = class extends Notification {
			constructor(title, options) {
				super(title, options);
				shown.push(title);
			}
		};
	}`)
	d.permit("notifications", browser.PermissionSettingGranted)
	for _, c := range []struct {
		scenario, window string
		isActive         bool
		want             int
	}{
		{"Window visible but not active", "app", false, 1},
		{"Window visible and active", "app", true, 0},
		{"Fallback tab visible but not active", "tab", false, 0},
	} {
		t.Run(c.scenario, func(t *testing.T) {
			d := d.in(t)
			d.load()
			// The default browser has the setting off until the user turns it on.
			d.attachWith(linuxInfo(event{"window": c.window}), event{"setupDone": "true", "notify": "true"})
			d.tell(append([]event{guest4821, connectedTo("Galaxy de Ana", false)}, storedFile("r1", "a.txt")...)...)
			d.setActive(c.isActive)
			d.tell(event{"type": "transfersEnded", "received": 1, "delivered": 0, "failed": 0})
			if got := enginetest.Eval[int](t, d.Page, "shown.length"); got != c.want {
				t.Errorf("%d notifications, want %d", got, c.want)
			}
		})
	}
}
