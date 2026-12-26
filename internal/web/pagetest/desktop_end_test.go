package pagetest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/input"

	"drop/internal/text"
	"drop/internal/web/enginetest"
)

// Covers "Fallback in the default browser", "End of the fallback" and "One active
// page" for the page.
func TestDesktopFallback(t *testing.T) {
	d := openDesktop(t, "")
	tab := linuxInfo(event{"window": "tab"})
	wantGone := func(d *desktopPage, title, hint string) {
		d.t.Helper()
		d.waitFor(`document.querySelector("#desktopGone h1").checkVisibility()`)
		d.do("")
		d.wantText(desktopGone+" h1", title)
		d.wantText(desktopGone+" p", hint)
		d.wantHeadingFocused()
		if !d.is(`document.querySelector("#host").closest("[inert]") !== null && !document.querySelector("dialog[open]")`) {
			d.t.Error("the page behind can still be used")
		}
	}
	t.Run("Quit button", func(t *testing.T) {
		d := d.in(t)
		d.load()
		d.attach(tab)
		d.wantText(fallbackNotice+" p", text.FallbackNotice)
		d.wantText("#quitDrop", "Sair do Drop")
		d.click("#quitDrop")
		d.wantSent(event{"type": "quit"})
		d.openMenu(settingsSheet)
		d.say(event{"type": "quitting"})
		wantGone(d, "O Drop foi encerrado", text.AppEndedHint)
	})
	t.Run("Quit button during a transfer", func(t *testing.T) {
		d := d.in(t)
		d.loadConnected(tab, offer("r1", "a", 5), received("r1", "receiving"), offer("r2", "b", 5), received("r2", "pulled"))
		d.waitFor("unfinished === 2")
		d.wantSent(event{"type": "setPageValue", "key": "notifyOffered", "value": "true"}) // The rules of the public page.
		d.click("#quitDrop")
		d.wantText("#quitSheet h2", "Fechar o Drop?")
		if got := d.text("#quitSheet p"); !strings.HasPrefix(got, "2 arquivos ainda não terminaram.") {
			t.Errorf("the question is %q", got)
		}
		d.click("#stayInDrop")
		d.wantVisible("#quitSheet", false)
		d.wantNothingSent()
		d.click("#quitDrop")
		d.click("#quitNow")
		d.wantSent(event{"type": "quit"})
		d.click("#quitDrop") // The app ends while the page asks.
		d.wantVisible("#quitSheet", true)
		d.say(event{"type": "quitting"})
		wantGone(d, "O Drop foi encerrado", text.AppEndedHint)
	})
	t.Run("Objects after the end", func(t *testing.T) {
		d := d.in(t)
		d.permit("clipboard-read", browser.PermissionSettingGranted)
		d.permit("clipboard-write", browser.PermissionSettingGranted)
		d.loadConnected(tab)
		file := filepath.Join(t.TempDir(), "a.txt")
		if err := os.WriteFile(file, []byte("a"), 0o600); err != nil {
			t.Fatal(err)
		}
		data := fileDrag(file)
		const overlay = "#addTools [data-part=overlay]"
		d.drag(input.DispatchDragEventTypeDragEnter, 100, 300, data)
		d.drag(input.DispatchDragEventTypeDragOver, 100, 300, data)
		d.wantVisible(overlay, true)
		d.say(event{"type": "detached"})
		wantGone(d, "O Drop está aberto em outra aba", text.OpenElsewhereHint)
		d.wantVisible(overlay, false)
		d.drag(input.DispatchDragEventTypeDragEnter, 110, 300, data)
		d.drag(input.DispatchDragEventTypeDragOver, 110, 300, data)
		d.wantVisible(overlay, false)
		d.drag(input.DispatchDragEventTypeDrop, 110, 300, data)
		enginetest.Eval[any](t, d.Page, copyPicture)
		d.paste()
		if !d.is(`dropBatches.size === 0 && location.pathname === "/"`) {
			t.Error("the page took a file")
		}
		d.wantToasts()
	})
	t.Run("Two tabs in the default browser", func(t *testing.T) {
		d := d.in(t)
		d.load()
		d.attachWith(tab, event{}) // The first run is open.
		d.wantVisible(setupSheet, true)
		d.say(event{"type": "detached"})
		wantGone(d, "O Drop está aberto em outra aba", text.OpenElsewhereHint)
		d.app.ws.CloseNow()
		if n := len(d.app.connections); n > 0 {
			t.Error("the page connected again")
		}
	})
	t.Run("Detached before the first state", func(t *testing.T) {
		d := d.in(t)
		d.load()
		d.say(event{"type": "detached"})
		wantGone(d, "O Drop está aberto em outra aba", text.OpenElsewhereHint)
	})
	t.Run("File dropped there", func(t *testing.T) {
		d := d.in(t)
		d.loadConnected(tab)
		d.dropObjects("a.txt")
		d.say(event{"type": "dropResult", "batch": d.sent()["batch"], "refused": []int{0}})
		d.waitToast("error", "O Drop não encontrou a.txt neste computador. Salve como arquivo e use Escolher arquivos ou Escolher pasta.")
		d.say(commandFailed("pickFiles", "system"))
		d.waitToast("error", "Não foi possível abrir a janela de escolha.")
	})
	t.Run("Window that the app closes", func(t *testing.T) {
		d := d.in(t)
		d.loadConnected(linuxInfo(nil), offer("r1", "a", 5), received("r1", "receiving"))
		d.say(event{"type": "quitting"})
		wantGone(d, "O Drop foi encerrado", text.AppEndedHint)
	})
}

// Covers "Lost connection to the app" for the page.
func TestDesktopLostConnection(t *testing.T) {
	d := openDesktop(t, "")
	unreachable := func(d *desktopPage) {
		d.t.Helper()
		d.waitFor(`document.querySelector("#appUnreachable").checkVisibility()`)
		d.wantText("#appUnreachable", text.AppUnreachable)
	}
	// The browser reports each refused attempt.
	defer func() {
		for _, problem := range d.browser.Problems() {
			if !strings.Contains(problem, "/feed") {
				t.Error(problem)
			}
		}
	}()

	d.load()
	d.attach(linuxInfo(nil))
	d.app.ws.CloseNow() // "Short interruption"
	d.do(`window.seen = false; new MutationObserver(() => { seen = true; }).observe(document.querySelector("#appUnreachable"), {attributes: true})`)
	d.connect()
	d.attach(linuxInfo(nil))
	if d.is("seen") {
		t.Error("the page told about a short interruption")
	}

	d.app.away.Store(true)
	d.app.ws.CloseNow()
	unreachable(d)
	d.click("#chooseFiles")
	d.waitToast("error", "Não foi possível abrir a janela de escolha.") // A drop fails too.
	d.openMenu(settingsSheet)
	d.toggle(autoToggle)
	d.click(saveSettings) // Three commands of the page fail at once.
	const failed = "Não foi possível concluir a ação."
	d.waitToast("error", failed)
	d.waitFor(`document.querySelectorAll("#toasts [data-kind=error]").length === 0`)
	d.app.away.Store(false)
	d.connect()
	d.attach(linuxInfo(nil))
	d.wantVisible("#appUnreachable", false)
	d.say(commandFailed("pickFiles", "system"))
	d.waitToast("error", "Não foi possível abrir a janela de escolha. Você também pode soltar os arquivos na janela do Drop.")

	d.tell(append([]event{guest4821, connectedTo("Galaxy de Ana", false), ownFile("o1", "a", 5), ownState("o1", "queued"),
		offer("r1", "b", 5), offer("r2", "c", 5), received("r2", "receiving")}, storedFile("r3", "d")...)...)
	d.app.away.Store(true)
	d.app.ws.CloseNow()
	unreachable(d)
	d.waitFor(`document.querySelectorAll("#toasts [data-kind=error]").length === 0`)
	d.do(`window.failures = 0; new MutationObserver((changes) => {
		for (const {addedNodes} of changes) for (const node of addedNodes) if (node.textContent === "` + failed + `") failures++;
	}).observe(document.getElementById("toasts"), {childList: true})`)
	d.click(row("own", 1) + " [data-action=cancel]")          // remove
	d.click(row("received", 1) + " [data-action=download]")   // pull
	d.click(row("received", 2) + " [data-action=cancel]")     // stop
	d.do(`dispatchEvent(new CustomEvent("drop:resetStats"))`) // resetStats
	d.waitToast("error", failed)
	d.click(leaveButton) // end
	if sheet := enginetest.Eval[string](t, d.Page, `document.querySelector("dialog[open]")?.id ?? ""`); sheet == "leaveSheet" {
		d.click("#leaveNow")
	}
	d.wantVisible("#toasts [data-kind=error]", true)
	if got := enginetest.Eval[int](t, d.Page, "failures"); got != 1 {
		t.Errorf("%d messages for the commands that failed, want 1", got)
	}
	d.do(`dispatchEvent(new CustomEvent("drop:sendText", {detail: "recado"}))`)
	d.waitToast("error", "O texto não foi enviado. Tente de novo.")

	d.app.away.Store(false)
	d.connect()
	d.attach(linuxInfo(nil))

	d.app.away.Store(true)
	d.app.ws.CloseNow()
	unreachable(d)
	d.do(`{ const now = performance.now.bind(performance); performance.now = () => now() + 60_000; }`)
	d.waitFor(`document.querySelector("#desktopGone h1").checkVisibility()`)
	d.wantText(desktopGone+" h1", "O Drop foi encerrado")

	d.navigate() // An app that does not answer the first attempt either.
	unreachable(d)
	d.wantVisible(desktopGone, false)
}
