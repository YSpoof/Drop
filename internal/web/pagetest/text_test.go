package pagetest

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/browser"

	"drop/internal/text"
	"drop/internal/web/enginetest"
)

const (
	textSheet  = "#textSheet"
	textField  = "#draft"
	sendButton = "#sendText"
	pasteThere = "#pasteThere"
	tooLong    = "#tooLong"
)

// copyToClipboard runs a statement that copies something.
func (p *feedPage) copyToClipboard(statement string) {
	p.t.Helper()
	enginetest.Eval[any](p.t, p.Page, statement)
}

func (p *feedPage) clickAdd(kind string, wide bool) {
	p.t.Helper()
	if !wide {
		p.click("#ownTab")
	}
	for _, selector := range addEntry(kind, wide) {
		p.click(selector)
	}
}

// clickAddText opens the text sheet on the waiting screen.
func (p *feedPage) clickAddText(wide bool) {
	p.t.Helper()
	for _, selector := range addEntry("text", wide) {
		p.click(selector)
	}
}

// pasteText pastes a text outside of a field, without the clipboard.
func (p *feedPage) pasteText(body string) {
	p.t.Helper()
	pasted, err := json.Marshal(body)
	if err != nil {
		p.t.Fatal(err)
	}
	p.do(fmt.Sprintf(`
		const clipboardData = new DataTransfer();
		clipboardData.setData("text/plain", %s);
		document.body.dispatchEvent(new ClipboardEvent("paste", {clipboardData, bubbles: true, cancelable: true}))`, pasted))
}

// wantDescription compares what a screen reader adds to the name of an element.
func (p *feedPage) wantDescription(selector, want string) {
	p.t.Helper()
	got := enginetest.Eval[string](p.t, p.Page, fmt.Sprintf(`document.querySelector(%q).getAttribute("aria-describedby").split(" ")
		.map((id) => document.getElementById(id).textContent.trim()).filter(Boolean).join(" ")`, selector))
	if got != want {
		p.t.Errorf("%s is described as %q, want %q", selector, got, want)
	}
}

func (p *feedPage) wantDraft(want string) {
	p.t.Helper()
	p.wantVisible(textField, true)
	if got := enginetest.Eval[string](p.t, p.Page, `document.getElementById("draft").value`); got != want {
		p.t.Errorf("the field holds %.80q (%d bytes), want %.80q (%d bytes)", got, len(got), want, len(want))
	}
}

func TestPasting(t *testing.T) {
	page := openShell(t, "/")
	page.permit("clipboard-write", browser.PermissionSettingGranted)

	page.atEachSize(t, "Screenshot", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.copyToClipboard(copyPicture)
		p.paste()
		if got := enginetest.Eval[[]string](p.t, p.Page, "feed.takeCalls()"); !slices.Equal(got, []string{"addDropped [object DataTransfer]"}) {
			p.t.Errorf("the feed was given %q", got)
		}
		p.wantVisible(textSheet, false)
	})

	for name, show := range map[string]func(p *feedPage){
		"waiting":  func(p *feedPage) { p.waitingHost("4821") },
		"transfer": func(p *feedPage) { p.connectedGuest() },
	} {
		page.atEachSize(t, "Pasted text: "+name, "/", func(p *feedPage, wide bool) {
			show(p)
			p.commands()
			p.copyToClipboard(copyText)
			p.paste()
			p.wantDraft("olá\nmundo")
			p.wantVisible(pasteThere, false)
			p.wantAsked() // Only the user sends it.
			p.click(sendButton)
			p.wantVisible(textSheet, false)
			p.wantAsked(asked{Type: "addText", Text: "olá\nmundo"})
		})
	}

	page.atEachSize(t, "Pasted text on the home screen", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.copyToClipboard(copyText)
		p.paste()
		p.wantVisible(textSheet, false)
	})

	page.atEachSize(t, "Pasted beside the field", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.clickAdd("text", wide)
		p.insert("antes ")
		p.copyToClipboard(copyText)
		p.do(`document.getElementById("sendText").focus()`)
		p.paste()
		p.do(`document.getElementById("sendText").focus()`)
		p.paste()
		p.wantDraft("antes olá\nmundoolá\nmundo")
	})

	page.atEachSize(t, "Colar o que copiei", "/", func(p *feedPage, wide bool) {
		p.permit("clipboard-read", browser.PermissionSettingGranted)
		p.connectedGuest()
		p.copyToClipboard(copyText)
		p.clickAdd("paste", wide)
		p.Wait(p.t, `document.getElementById("textSheet").open`)
		p.wantDraft("olá\nmundo")
		p.wantAsked()
	})

	page.atEachSize(t, "Clipboard refused", "/", func(p *feedPage, wide bool) {
		p.permit("clipboard-read", browser.PermissionSettingDenied)
		p.connectedGuest()
		p.clickAdd("paste", wide)
		p.Wait(p.t, `document.getElementById("textSheet").open`)
		p.wantDraft("")
		p.wantText(pasteThere, text.TextPasteThere)
		p.wantDescription(textField, text.TextPasteThere)
		p.insert("olá")
		p.wantVisible(pasteThere, false)
		p.wantAsked()
	})
}

func TestSendingAText(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Typed text", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		opener := func() string {
			return enginetest.Eval[string](p.t, p.Page, `document.activeElement.textContent.trim()`)
		}
		p.clickAdd("text", wide)
		p.wantDraft("")
		p.wantVisible(pasteThere, false)
		p.wantDescription(textField, "")
		if !p.is(`document.activeElement.id === "draft"`) {
			p.t.Error("the field has no focus")
		}
		for _, blank := range []string{"", "  ", "\n\t"} {
			p.insert(blank)
			p.wantVisible(sendButton+":disabled", true)
			p.do(`document.querySelector("#textSheet form").requestSubmit()`)
			p.wantVisible(textSheet, true)
		}
		p.wantAsked()

		// Escape and the button keep the text for the next time.
		want := map[bool]string{false: "Adicionar", true: "Texto"}[wide]
		for _, leave := range []func(){func() { p.press("\x1b") }, func() { p.click(textSheet + " [title=Fechar]") }} {
			p.do(`document.getElementById("draft").select()`)
			p.insert("recado")
			leave()
			p.wantVisible(textSheet, false)
			if got := opener(); got != want {
				p.t.Errorf("the focus is on %q, want %q", got, want)
			}
			p.clickAdd("text", wide)
			p.wantDraft("recado")
		}
		p.do(`document.getElementById("draft").select()`)
		p.press("\b")
		p.wantAsked()

		p.insert(" olá, ação ")
		p.click(sendButton)
		p.wantAsked(asked{Type: "addText", Text: " olá, ação "})
		p.clickAdd("text", wide)
		p.wantDraft("")
	})

	page.atEachSize(t, "Pasted over a kept text", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.clickAdd("text", wide)
		p.insert("recado")
		p.press("\x1b")
		p.pasteText("olá")
		p.wantDraft("olá")
		p.press("\x1b")
		p.click(leaveButton)
		p.push(ended("ended", nil))
		p.attach()
		p.click(hostButton)
		p.push(hostSession, codeIs("4821"))
		p.clickAddText(wide)
		p.wantDraft("") // It was meant for the other device.
	})

	page.atEachSize(t, "Pasted below another sheet", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a.txt", 10), received("r1", "receiving"))
		p.click(leaveButton)
		p.pasteText("olá")
		p.wantVisible(textSheet, false)
		p.wantVisible(leaveSheet, true)
	})

	page.atEachSize(t, "Refused text", "/", func(p *feedPage, wide bool) {
		const notSent = "error: O texto não foi enviado. Tente de novo."
		refused := event{"type": "commandFailed", "command": "addText", "reason": "system"}
		p.connectedGuest()
		for _, body := range []string{"um", "dois"} {
			p.pasteText(body)
			p.click(sendButton)
		}
		p.wantAsked(asked{Type: "addText", Text: "um"}, asked{Type: "addText", Text: "dois"})
		p.push(ownText("o1", "um"), refused)
		p.wantToasts(notSent)
		p.wantDraft("dois")

		// Another sheet stays in view, and the text follows it.
		p.click(sendButton)
		p.push(offer("r1", "a.txt", 10), received("r1", "receiving"))
		p.pass(250)
		p.click(leaveButton)
		p.push(refused)
		p.wantVisible(leaveSheet, true)
		p.click("#stay")
		p.Wait(p.t, `document.getElementById("textSheet").open`)
		p.wantDraft("dois")
	})

	page.atEachSize(t, "Control characters", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.pasteText("\u0001 \u0002")
		p.wantVisible(sendButton+":disabled", true)
		p.press("\x1b")
		p.pasteText("a\u0001\tb\u007f")
		p.click(sendButton)
		p.wantAsked(asked{Type: "addText", Text: "a\tb"})
	})

	// The pasted text of 16,384 bytes comes in parts.
	for name, body := range map[string]string{
		"Text in parts": strings.Repeat("a", 9_999) + "ção " + strings.Repeat("b", 16<<10-9_999-6), "Line ends": "a\r\nb\n\tc",
	} {
		page.atEachSize(t, name, "/", func(p *feedPage, wide bool) {
			p.connectedGuest()
			p.pasteText(body)
			p.wantText(tooLong, "")
			p.doubleClick(sendButton)
			p.wantAsked(asked{Type: "addText", Text: body})
		})
	}

	page.atEachSize(t, "Longest text", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.clickAdd("text", wide)
		longest := strings.Repeat("ção ", 16<<10/6)
		longest += strings.Repeat("a", 16<<10-len(longest))
		p.insert(longest + "a")
		p.wantText(tooLong, text.TextTooLong)
		p.wantVisible(sendButton+":disabled", true)
		p.do(`document.querySelector("#textSheet form").requestSubmit()`)
		p.wantAsked()
		p.wantDraft(longest + "a")

		p.press("\b")
		p.wantText(tooLong, "")
		p.click(sendButton)
		p.wantAsked(asked{Type: "addText", Text: longest})
	})

	// The second one needs many events of the bridge, and no character may break.
	for name, body := range map[string]string{
		"Too long":     strings.Repeat("ação e ", 2500),
		"Far too long": strings.Repeat("a", 9_999) + strings.Repeat("🌊\u0001\n", 60_000),
	} {
		page.atEachSize(t, name, "/", func(p *feedPage, wide bool) {
			p.connectedGuest()
			p.pasteText(body)
			p.wantDraft(body)
			p.wantText(tooLong, "O texto é longo demais. Salve o texto em um arquivo e envie o arquivo.")
			p.wantVisible(sendButton+":disabled", true)
			p.wantAsked()
		})
	}
}
