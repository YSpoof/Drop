package pagetest

import (
	"encoding/json/v2"
	"fmt"
	"testing"

	"drop/internal/web/enginetest"
)

const (
	setupSheet    = "#setupSheet"
	setupNext     = "#setupNext"
	donationSheet = "#donationSheet"
	closeDonation = "#closeDonation"
)

// withValues runs a scenario on a page that finds these stored values, in
// windows of both sizes.
func (p *feedPage) withValues(t *testing.T, scenario, query string, values event, run func(p *feedPage, wide bool)) {
	t.Helper()
	stored, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	for _, width := range widths {
		t.Run(fmt.Sprint(scenario, "/", width), func(t *testing.T) {
			p := &feedPage{p.Page, t}
			p.resize(width)
			p.do(fmt.Sprintf(`localStorage.setItem("interface", %q)`, stored))
			p.visit("/?stored" + query)
			p.Wait(t, started)
			run(p, width >= 900)
		})
	}
}

var (
	firstVisit  = event{"version": 1}
	dueReminder = event{"version": 1, "setupDone": true, "visits": 24}
	bothAreDue  = event{"version": 1, "visits": 24}
)

func (p *feedPage) wantNoSheet() {
	p.t.Helper()
	if got := enginetest.Eval[string](p.t, p.Page, `document.querySelector("dialog[open]")?.id ?? ""`); got != "" {
		p.t.Errorf("the sheet %s is open", got)
	}
}

func TestFirstRun(t *testing.T) {
	page := openShell(t, "/")

	page.withValues(t, "First visit", "", firstVisit, func(p *feedPage, wide bool) {
		p.wantNoSheet() // Not before the feed is there.
		p.attach()
		p.wantVisible(setupSheet, true)
		p.wantText("#setupStep1", "Passo 1 de 2")
		p.wantVisible("#setupStep2", false)
		p.wantText(setupNext, "Continuar")
		if !p.is(`document.querySelector("#setupName").placeholder === "Celular Android"`) {
			p.t.Error("the field does not show the default name")
		}
		p.click("#setupName")
		p.insert(" Ana ")
		p.press("\r")
		p.wantAsked()
		p.wantText("#setupStep2", "Passo 2 de 2")
		p.wantVisible("#setupName", false)
		if !p.is(`document.activeElement.id === "setupStep2"`) {
			p.t.Error("the focus is not on the second step")
		}
		p.click("#setupBack")
		p.wantVisible("#setupName", true)
		p.click(setupNext)
		p.wantChecked("#chooseDownloads", true)
		p.click("label:has(#allDownloads)")
		p.wantText(setupNext, "Começar")
		p.click(setupNext)
		p.wantVisible(setupSheet, false)
		p.wantAsked(asked{Type: "setName", Name: "Ana"}, asked{Type: "setAutoDownload", On: true})

		p.visit("/?stored")
		p.Wait(p.t, started)
		p.attach()
		p.wantNoSheet()
	})

	for name, closing := range map[string]func(p *feedPage){
		"Escape": func(p *feedPage) { p.press("\x1b") },
		"Close":  func(p *feedPage) { p.click(setupSheet + " [title=Fechar]") },
	} {
		page.withValues(t, "Closed by "+name, "", firstVisit, func(p *feedPage, wide bool) {
			p.attach()
			p.click("#setupName")
			p.insert("Ana")
			closing(p)
			p.wantNoSheet()
			p.wantAsked(asked{Type: "setName"}, asked{Type: "setAutoDownload"})
			if !p.is("feed.store.values().setupDone") {
				p.t.Error("the steps would come again")
			}
		})
	}

	page.withValues(t, "First visit through a share link", "&c=4821", firstVisit, func(p *feedPage, wide bool) {
		p.do(`window.opened = []; new MutationObserver((changes) => opened.push(...changes.map(({target}) => target.id)))
			.observe(document.body, {subtree: true, attributeFilter: ["open"]})`)
		p.attach()
		p.wantAsked(asked{Type: "join", Code: "4821"})
		p.push(guest4821, connectedTo("Galaxy de Ana", false))
		p.wantScreen("transfer")
		if got := enginetest.Eval[string](p.t, p.Page, "opened.join()"); got != "" {
			p.t.Errorf("the sheets %s opened", got)
		}
		p.click(leaveButton)
		p.push(ended("ended", nil))
		p.wantNoSheet()
		p.attach()
		p.wantVisible(setupSheet, true)
	})

	page.withValues(t, "Shared files", "&shared=1", firstVisit, func(p *feedPage, wide bool) {
		p.shareFile("a.jpg")
		p.attach()
		p.wantNoSheet()
		p.confirm(discardToSend)
		p.pass(250)
		p.wantVisible(setupSheet, true)
	})

	page.withValues(t, "Shared files that are listed late", "&shared=1&listLate", firstVisit, func(p *feedPage, wide bool) {
		p.shareFile("a.jpg")
		p.push(attached...)
		p.Wait(p.t, "feed.hasFiles()")
		p.wantNoSheet()
		p.wantVisible(hostButton+":disabled", true)
		p.do("feed.listFiles()")
		p.Wait(p.t, `document.querySelector("#host:enabled")`)
		p.wantNoSheet()
		p.wantText(toSendLine+" p", "1 arquivo pronto para enviar.")
	})

	page.withValues(t, "Failure while the code is typed", "&c=4821", firstVisit, func(p *feedPage, wide bool) {
		p.attach()
		p.push(guest4821)
		p.push(ended("joinFailed", event{"reason": "invalid"}))
		p.wantVisible(hostButton+":enabled", true)
		p.wantNoSheet()
		p.click(codeField)
		p.press("\b\b\b\b")
		p.wantText(failure, "")
		p.wantNoSheet()
	})
}

func TestDonationReminder(t *testing.T) {
	page := openShell(t, "/")

	page.withValues(t, "First reminder", "", event{"version": 1, "setupDone": true, "visits": 23}, func(p *feedPage, wide bool) {
		p.attach()
		p.wantNoSheet()
		p.visit("/?stored")
		p.Wait(p.t, started)
		p.attach()
		p.wantVisible(donationSheet, true)
	})

	page.withValues(t, "Copy the key", "", dueReminder, func(p *feedPage, wide bool) {
		p.do(`window.copied = []; navigator.clipboard.writeText = async (text) => { copied.push(text); }`)
		p.attach()
		p.wantText(donationSheet+" h2", "Gostou do Drop?")
		p.click("#donationPix")
		p.wantToasts("success: Chave PIX copiada")
		p.wantVisible(donationSheet, true)
		if !p.is("copied.length === 1 && feed.store.donationDue()") {
			p.t.Error("the key was not copied, or the reminder is not due any more")
		}
		p.visit("/?stored")
		p.Wait(p.t, started)
		p.attach()
		p.click(closeDonation)
		p.wantNoSheet()
		if p.is("feed.store.donationDue()") {
			p.t.Error("the closed reminder is still due")
		}
	})

	page.withValues(t, "Closed by Escape", "", dueReminder, func(p *feedPage, wide bool) {
		p.attach()
		p.press("\x1b")
		p.wantNoSheet()
		if p.is("feed.store.donationDue()") {
			p.t.Error("the closed reminder is still due")
		}
	})

	page.withValues(t, "Opened by a share link", "&c=4821", dueReminder, func(p *feedPage, wide bool) {
		p.attach()
		p.push(guest4821, connectedTo("Galaxy de Ana", false))
		p.wantNoSheet()
		p.push(ended("ended", nil))
		p.wantNoSheet()
		p.click(goHome)
		p.attach()
		p.wantVisible(donationSheet, true)
	})

	page.withValues(t, "Items and an open sheet", "", dueReminder, func(p *feedPage, wide bool) {
		p.attach(offer("r1", "a.txt", 10), received("r1", "done"), copies("ready", "r1"))
		p.wantNoSheet()
		p.openMenu(aboutSheet)
		p.push(copies("saved", "r1"))
		p.pass(250)
		p.wantVisible(donationSheet, false)
		p.press("\x1b")
		p.wantVisible(donationSheet, true)
	})

	page.withValues(t, "Both are due", "", bothAreDue, func(p *feedPage, wide bool) {
		p.attach()
		p.wantVisible(setupSheet, true)
		p.wantVisible(donationSheet, false)
		p.click(setupNext)
		p.click(setupNext)
		p.wantVisible(setupSheet, false)
		p.wantVisible(donationSheet, true)
		p.click(closeDonation)
		p.wantNoSheet()
	})
}
