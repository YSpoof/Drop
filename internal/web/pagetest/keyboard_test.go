package pagetest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"drop/internal/web/enginetest"
)

// Where the keyboard is.
const focused = `(() => {
	const {activeElement: element} = document;
	return element.id || element.dataset.action || element.dataset.add || element.title || element.localName;
})()`

// wantFocusSeen wants the focus on a control that the user can see, with a line
// around it. The boxes of the code stand for its input.
func (p *feedPage) wantFocusSeen() {
	p.t.Helper()
	problem := enginetest.Eval[string](p.t, p.Page, `(() => {
		const {activeElement: element} = document;
		if (element === document.body) return "nothing has the focus";
		const marked = element.id === "code" ? Array.from(document.querySelectorAll("#code ~ span"))
			.find((box) => getComputedStyle(box).outlineStyle !== "none") : element;
		if (!marked) return "no box of the code is marked";
		const {outlineStyle, outlineWidth} = getComputedStyle(marked);
		if (outlineStyle === "none" || parseFloat(outlineWidth) < 2) return "no line around it";
		const {x, y, width, height} = marked.getBoundingClientRect();
		const hit = document.elementFromPoint(x + width / 2, y + height / 2);
		return hit && (element.contains(hit) || hit.contains(element) || element.id === "code") ? "" : "something covers it";
	})()`)
	if problem != "" {
		p.t.Errorf("the focus on %s: %s", enginetest.Eval[string](p.t, p.Page, focused), problem)
	}
}

// tabTo presses the tabulator until the first element for the selector has the
// focus, which has to be visible at every step.
func (p *feedPage) tabTo(selector string, options ...chromedp.KeyOption) {
	p.t.Helper()
	var way []string
	for range 60 {
		run(p.t, p.Page, chromedp.KeyEvent(kb.Tab, options...))
		p.do("")
		if p.is(`document.activeElement === document.body`) {
			continue // Between the end of the page and its beginning.
		}
		p.wantFocusSeen()
		way = append(way, enginetest.Eval[string](p.t, p.Page, focused))
		if p.is(fmt.Sprintf(`document.activeElement === document.querySelector(%q)`, selector)) {
			return
		}
	}
	p.t.Fatalf("the tabulator does not reach %s: %s", selector, strings.Join(way, ", "))
}

func (p *feedPage) wantFocusOn(selector string) {
	p.t.Helper()
	if !p.is(fmt.Sprintf(`document.activeElement === document.querySelector(%q)`, selector)) {
		p.t.Errorf("the focus is on %s, want %s", enginetest.Eval[string](p.t, p.Page, focused), selector)
	}
}

// Covers "Whole session by keyboard".
func TestWholeSessionByKeyboard(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Host", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.tabTo(hostButton)
		p.press(kb.Enter)
		p.wantAsked(asked{Type: "host"})
		p.push(hostSession, codeIs("4821"))
		p.wantScreen("waiting")
		p.wantHeadingFocused()

		// A text, while the host waits.
		p.do(`navigator.clipboard.writeText = async () => {}`)
		p.tabTo("#copyLink")
		p.press(kb.Enter)
		p.wantToasts(copied)
		opener := ownTray + " footer [data-add=text]"
		if wide {
			p.tabTo(opener)
		} else {
			opener = phoneAdd
			p.tabTo(opener)
			p.press(kb.Enter)
			p.tabTo("#addMenu [data-add=text]")
		}
		p.press(kb.Enter)
		p.wantVisible(textSheet, true)
		p.wantFocusOn("#draft")
		p.press("Oi")
		p.tabTo("#sendText")
		p.press(kb.Enter)
		p.wantAsked(asked{Type: "addText", Text: "Oi"})
		p.wantVisible(textSheet, false)
		p.wantFocusOn(opener)

		p.push(ownText("o1", "Oi"), connectedTo("Galaxy de Ana", false))
		p.wantScreen("transfer")
		p.wantHeadingFocused()
		p.push(offer("r1", "a.txt", 10), offer("r2", "b.txt", 10), offer("r3", "Fotos/c.jpg", 10))
		p.pass(1000)
		p.commands()
		if !wide {
			// The first offer opened its tab.
			p.tabTo("#receivedTab")
			p.press(kb.ArrowLeft)
			p.wantFocusOn("#ownTab")
			p.wantVisible(ownTray, true)
			p.press(kb.ArrowRight)
			p.wantFocusOn("#receivedTab")
			p.wantVisible(receivedTray, true)
			p.wantFocusSeen()
		}

		// Into the folder and back.
		p.tabTo(receivedTray + " [data-action=open]")
		p.press(kb.Enter)
		p.wantNames("received", "c.jpg")
		p.wantFocusOn(receivedTray + " [data-action=back]")
		p.press(kb.Enter)
		p.wantFocusOn(receivedTray + " [data-action=open]")

		p.tabTo(receivedTray + " [data-part=downloadAll]")
		p.press(kb.Enter)
		p.wantCommand("pull", "r1", "r2", "r3")
		for _, id := range []string{"r1", "r2", "r3"} {
			p.push(received(id, "receiving"))
		}
		p.pass(250)
		p.wantFocusOn("#receivedTray") // The button is gone, and its tray has the focus.

		p.tabTo(leaveButton)
		p.press(kb.Enter)
		p.wantVisible(leaveSheet, true)
		p.wantFocusOn("#leaveTitle")
		p.press(kb.Escape)
		p.wantVisible(leaveSheet, false)
		p.wantFocusOn(leaveButton)
		p.press(kb.Enter)
		p.tabTo("#leaveNow")
		p.press(kb.Enter)
		p.wantScreen("home")
		p.wantHeadingFocused()
		p.wantAsked(asked{Type: "end"})
	})

	page.atEachSize(t, "Guest", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.tabTo(codeField)
		p.press("4821")
		p.wantAsked(asked{Type: "join", Code: "4821"})
		p.push(guest4821)
		p.wantHeadingFocused()
		p.tabTo("#cancel")
		p.press(kb.Enter)
		p.push(ended("ended", nil))
		p.wantHome()
		p.push(guest4821, connectedTo("Galaxy de Ana", false))
		p.wantHeadingFocused()
		p.push(ended("lost", nil))
		p.tabTo(retryButton)
		p.press(kb.Enter)
		p.wantFocusOn("#peer")
		p.push(guest4821, ended("lost", nil))
		p.tabTo(goHome)
		p.press(kb.Enter)
		p.wantScreen("home")
		p.wantHeadingFocused()
	})
}

// Every sheet opens and closes by keyboard, and gives the focus back.
func TestSheetsByKeyboard(t *testing.T) {
	page := openScreens(t)
	const menu = "[popovertarget=appMenu]"
	for sheet, entry := range map[string]int{settingsSheet: 1, statsSheet: 2, installSheet: 3, aboutSheet: 4} {
		page.atEachSize(t, sheet, "/", func(p *feedPage, wide bool) {
			p.attach()
			p.do(offerInstall)
			for _, leave := range []func(){
				func() { p.press(kb.Escape) },
				func() {
					p.tabTo(sheet + " [title=Fechar]")
					p.press(kb.Enter)
				},
			} {
				p.tabTo(menu)
				p.press(kb.Enter)
				p.tabTo(fmt.Sprintf("#appMenu button:nth-child(%d)", entry))
				p.press(kb.Enter)
				p.wantVisible(sheet, true)
				p.wantFocusOn(sheet + " h2")
				// Every control on the way to the last one shows its focus.
				p.do(fmt.Sprintf(`Array.from(document.querySelectorAll(%q)).findLast((each) => each.checkVisibility()).dataset.last = ""`,
					sheet+" :is(button, a, input)"))
				p.tabTo(sheet + " [data-last]")
				leave()
				p.wantVisible(sheet, false)
				p.wantFocusOn(menu)
			}
			// Escape closes the menu alone.
			p.press(kb.Enter)
			p.wantVisible("#appMenu", true)
			p.press(kb.Escape)
			p.wantVisible("#appMenu", false)
			p.wantFocusOn(menu)
		})
	}
}
