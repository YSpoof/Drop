package pagetest

import (
	"fmt"
	"testing"

	"drop/internal/web/enginetest"
)

const (
	toSendLine      = "#toSend"
	unsavedLine     = "#unsaved"
	discardToSend   = "#discardToSend"
	discardReceived = "#discardReceived"
)

// confirm activates a button that asks first, as soon as a click is no longer
// part of a double click.
func (p *feedPage) confirm(selector string) {
	p.t.Helper()
	p.click(selector)
	p.Wait(p.t, fmt.Sprintf(`document.querySelector(%q).dataset.armed === "true"`, selector))
	p.click(selector)
}

// Covers "Saving received files" and "Limited storage" on the transfer screen of
// the whole page.
func TestSavingOnThePage(t *testing.T) {
	page := openShell(t, "/")
	info := func(storage string, byTap bool) []event {
		about := event{"type": "browserInfo", "storage": storage, "saveByTap": byTap, "missing": []string{}}
		if storage == "memory" {
			about["fileLimit"] = 512 * mib
		}
		return []event{{"type": "reset"}, about, {"type": "settings", "autoDownload": false, "name": ""}, {"type": "resetEnd"}}
	}
	connect := func(p *feedPage, about []event) {
		p.t.Helper()
		p.push(about...)
		p.push(guest4821, connectedTo("Galaxy de Ana", false))
	}

	page.atEachSize(t, "iPhone home-screen app", "/", func(p *feedPage, wide bool) {
		connect(p, info("disk", true))
		for _, id := range []string{"r1", "r2", "r3"} {
			p.push(offer(id, id+".jpg", 10), received(id, "done"), copies("ready", id))
		}
		p.commands()
		p.wantText(receivedTray+" [data-part=saveAll]", "Salvar todos")
		p.wantActions(row("received", 1), "Salvar: r1.jpg", "Remover: r1.jpg")
		p.click(receivedTray + " [data-part=saveAll]")
		p.wantSaveInClick("r1", "r2", "r3")
		p.push(event{"type": "commandFailed", "command": "save", "reason": "share"})
		p.wantToasts("error: Este dispositivo não aceita compartilhar este arquivo. Receba o arquivo no navegador Safari.")
		p.push(copies("saved", "r1", "r2", "r3"))
		p.wantActions(row("received", 1), "Salvar de novo: r1.jpg", "Remover: r1.jpg")
		p.click(row("received", 1) + " [data-action=saveAgain]")
		p.wantSaveInClick("r1")
		p.push(copies("gone", "r1"))
		p.wantActions(row("received", 1), "Remover: r1.jpg")
	})

	page.atEachSize(t, "Private window", "/", func(p *feedPage, wide bool) {
		connect(p, info("memory", false))
		p.push(offer("r1", "a.pdf", 1))
		p.wantText(receivedTray+" [data-part=memoryLimit]", "Esta janela só recebe até 512,0 MB por vez. "+
			"Para receber mais, use uma janela normal de um navegador atualizado ou o aplicativo para computador.")
	})
}

// wantSaveInClick wants one save, sent while the click was handled.
func (p *feedPage) wantSaveInClick(ids ...string) {
	p.t.Helper()
	got := p.commands()
	if len(got) != 1 || got[0].Type != "save" || got[0].During != "click" || fmt.Sprint(got[0].IDs) != fmt.Sprint(ids) {
		p.t.Errorf("commands %+v, want a save of %q within the click", got, ids)
	}
}

func TestItemsOnTheHomeScreen(t *testing.T) {
	page := openShell(t, "/")
	photos := []event{ownFile("o1", "a.jpg", 10), ownFile("o2", "b.jpg", 10), ownFile("o3", "c.jpg", 10)}
	unsaved := []event{
		offer("r1", "a.pdf", 10), received("r1", "done"), offer("r2", "b.pdf", 10), received("r2", "done"), copies("ready", "r1", "r2"),
	}

	page.atEachSize(t, "Nothing waits", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.wantVisible("#waitingItems", false)
	})

	page.atEachSize(t, "Shared from another app", "/", func(p *feedPage, wide bool) {
		p.attach(photos...)
		p.wantText(toSendLine+" p", "3 arquivos prontos para enviar.")
		p.wantVisible(unsavedLine, false)
		p.click(hostButton)
		p.push(hostSession, codeIs("4821"))
		p.wantNames("own", "a.jpg", "b.jpg", "c.jpg")
		p.click(leaveButton)
		p.push(ended("ended", nil))
		p.wantText(toSendLine+" p", "3 arquivos prontos para enviar.")
		p.click(codeField)
		p.press("4821")
		p.push(guest4821, connectedTo("Galaxy de Ana", false))
		p.wantNames("own", "a.jpg", "b.jpg", "c.jpg")
		p.wantAsked(asked{Type: "host"}, asked{Type: "end"}, asked{Type: "join", Code: "4821"})
	})

	page.atEachSize(t, "Texts among the items", "/", func(p *feedPage, wide bool) {
		p.attach(ownText("o1", "olá"))
		p.wantText(toSendLine+" p", "1 item pronto para enviar.")
		p.push(ownFile("o2", "b.jpg", 10))
		p.pass(250)
		p.wantText(toSendLine+" p", "2 itens prontos para enviar.")
	})

	page.atEachSize(t, "Files left from a closed tab", "/", func(p *feedPage, wide bool) {
		p.attach(unsaved...)
		p.wantText(unsavedLine+" p", "2 arquivos recebidos ainda não foram salvos.")
		p.wantText("#saveUnsaved", "Salvar")
		p.wantVisible(toSendLine, false)
		p.click("#saveUnsaved")
		p.wantSaveInClick("r1", "r2")
		p.push(copies("saved", "r1", "r2"))
		p.pass(250)
		p.wantVisible("#waitingItems", false)
		p.wantHeadingFocused()
	})

	page.atEachSize(t, "Items of the session just left", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(append(photos, unsaved...)...)
		p.click(leaveButton)
		p.wantScreen("home")
		p.wantVisible("#waitingItems", false)
		p.push(ended("ended", nil))
		p.pass(250)
		p.wantVisible("#waitingItems", false)
		p.wantAsked(asked{Type: "end"}, asked{Type: "clear"})
		p.attach(unsaved...)
		p.wantVisible(toSendLine, false)
		p.wantText(unsavedLine+" p", "2 arquivos recebidos ainda não foram salvos.")
	})

	page.atEachSize(t, "Unwanted files", "/", func(p *feedPage, wide bool) {
		p.attach(append(photos, unsaved...)...)
		p.do(listenAsReader)
		p.doubleClick(discardToSend) // One activation.
		p.wantText(discardToSend, "Descartar?")
		p.wantSaid("Descartar?")
		p.wantAsked()
		p.press("\t") // The focus leaves, and the question with it.
		p.wantText(discardToSend, "Descartar")
		p.confirm(discardToSend)
		p.wantCommand("remove", "added-o1", "added-o2", "added-o3")
		p.pass(250)
		p.wantVisible(toSendLine, false)
		p.wantHeadingFocused()

		p.confirm(discardReceived)
		p.wantCommand("dismiss", "r1", "r2")
		p.pass(250)
		p.wantVisible("#waitingItems", false)
	})

	t.Run("Code field keeps the focus", func(t *testing.T) {
		p := &feedPage{page.Page, t}
		p.visit("/")
		p.Wait(t, started)
		p.attach(photos...)
		p.click(codeField)
		p.push(event{"type": "ownItemRemoved", "id": "o1", "addedId": "added-o1"}, event{"type": "ownItemRemoved", "id": "o2", "addedId": "added-o2"},
			event{"type": "ownItemRemoved", "id": "o3", "addedId": "added-o3"})
		p.pass(250)
		p.wantVisible(toSendLine, false)
		if got := enginetest.Eval[string](t, p.Page, "document.activeElement.id"); got != "code" {
			t.Errorf("the focus went to %q", got)
		}
	})
}
