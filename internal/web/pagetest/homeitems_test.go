package pagetest

import (
	"fmt"
	"testing"

	"drop/internal/web/enginetest"
)

const (
	toSendLine    = "#toSend"
	discardToSend = "#discardToSend"
)

// confirm activates a button that asks first, as soon as a click is no longer
// part of a double click.
func (p *feedPage) confirm(selector string) {
	p.t.Helper()
	p.click(selector)
	p.Wait(p.t, fmt.Sprintf(`document.querySelector(%q).dataset.armed === "true"`, selector))
	p.click(selector)
}

func TestItemsOnTheHomeScreen(t *testing.T) {
	page := openShell(t, "/")
	photos := []event{ownFile("o1", "a.jpg", 10), ownFile("o2", "b.jpg", 10), ownFile("o3", "c.jpg", 10)}
	finished := []event{offer("r1", "a.pdf", 10), received("r1", "done"), offer("r2", "b.pdf", 10), again("r2")}

	page.atEachSize(t, "Nothing waits", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.wantVisible("#waitingItems", false)
	})

	page.atEachSize(t, "Shared from another app", "/", func(p *feedPage, wide bool) {
		p.attach(photos...)
		p.wantText(toSendLine+" p", "3 arquivos prontos para enviar.")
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

	// They are in the downloads folder already.
	page.atEachSize(t, "Received files", "/", func(p *feedPage, wide bool) {
		p.attach(finished...)
		p.wantVisible("#waitingItems", false)
	})

	page.atEachSize(t, "Items of the session just left", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(append(photos, finished...)...)
		p.click(leaveButton)
		p.wantScreen("home")
		p.wantVisible("#waitingItems", false)
		p.push(ended("ended", nil))
		p.pass(250)
		p.wantVisible("#waitingItems", false)
		p.wantAsked(asked{Type: "end"}, asked{Type: "clear"})
		p.attach()
		p.wantVisible("#waitingItems", false)
	})

	page.atEachSize(t, "Unwanted files", "/", func(p *feedPage, wide bool) {
		p.attach(append(photos, finished...)...)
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
		p.wantNoCommand()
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
