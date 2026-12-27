package pagetest

import (
	"fmt"
	"slices"
	"testing"

	"github.com/chromedp/chromedp"

	"drop/internal/text"
	"drop/internal/web/enginetest"
)

// notices shows messages of the catalog by their names.
func (p *feedPage) notices(names ...string) {
	p.t.Helper()
	for _, name := range names {
		p.do(fmt.Sprintf(`dispatchEvent(new CustomEvent("drop:notice", {detail: %q}))`, name))
	}
}

// failMany lets files fail at once, some of them on each side.
func (p *feedPage) failMany(count int) {
	p.t.Helper()
	var events []event
	for i := range count {
		id := fmt.Sprint("failed", i)
		if i%2 == 0 {
			events = append(events, offer(id, id, 10), received(id, "receiving"), because(received(id, "failed"), "write"))
		} else {
			events = append(events, ownFile(id, id, 10), ownState(id, "sending"), because(ownState(id, "failed"), "read"))
		}
	}
	p.push(events...)
}

const (
	copied    = "success: Link copiado"
	notCopied = "error: Não foi possível copiar o link."
)

func TestMessages(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Several failures", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.failMany(20)
		p.wantToasts()
		p.pass(1000)
		p.wantToasts("error: 20 arquivos falharam.", "success: 10 arquivos adicionados")
		p.pass(6000)
		p.push(offer("r1", "a.txt", 10), received("r1", "receiving"), withdrawn("r1"))
		p.pass(1000)
		p.wantToasts("error: 1 arquivo falhou.")
	})

	page.atEachSize(t, "Failures that say nothing new", "/", func(p *feedPage, wide bool) {
		p.attach(guest4821, connectedTo("Galaxy de Ana", false), offer("r1", "a.txt", 10), because(received("r1", "failed"), "space"),
			offer("r2", "b.txt", 10), received("r2", "receiving"))
		p.push(because(received("r2", "failed"), "sessionEnded"), ended("lost", nil))
		p.pass(1000)
		p.wantToasts()
	})

	page.atEachSize(t, "At most three", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.notices("linkCopied", "codeCopied", "linkNotCopied", "codeNotCopied")
		p.wantToasts("success: Código copiado", notCopied, "error: Não foi possível copiar o código.")
		p.pass(3000)
		p.wantToasts(notCopied, "error: Não foi possível copiar o código.")
		p.pass(3000)
		p.wantToasts()
	})

	page.atEachSize(t, "Message with an action", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a.txt", 10))
		if !wide {
			p.click("#receivedTab")
		}
		p.click(receivedTray + " li [data-action=remove]")
		p.wantToasts("info: Removido da lista")
		p.pass(5000)
		p.click("#toasts button")
		p.wantToasts()
		p.wantNames("received", "a.txt")
	})

	page.atEachSize(t, "Undo by keyboard", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a.txt", 10), ownFile("o1", "b.txt", 10))
		if !wide {
			p.click("#receivedTab")
		}
		p.click(receivedTray + " li [data-action=remove]")
		p.do(`document.querySelector("#toasts button").focus()`)
		p.press("\r")
		p.wantNames("received", "a.txt")
		if !p.is(`document.activeElement.id === "receivedTray"`) {
			p.t.Error("the focus is not on the tray of the row that came back")
		}
	})

	page.atEachSize(t, "Above a sheet", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.clickAdd("text", wide)
		p.do(listenAsReader)
		p.notices("linkCopied")
		p.wantSaid("Link copiado")
		p.middle(textSheet + " [data-kind]") // Nothing covers it.
		p.press("\x1b")
		p.wantVisible(textSheet, false)
		p.wantToasts(copied)
		p.wantSaid()
	})

	page.atEachSize(t, "Pointer on a message", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.notices("linkCopied")
		x, y := p.middle("#toasts [data-kind]")
		move := func(x, y float64) {
			run(p.t, p.Page, chromedp.MouseEvent("mouseMoved", x, y))
			p.do("")
		}
		move(x, y)
		p.pass(10_000)
		p.wantToasts(copied)
		move(x, y+200)
		p.pass(2000)
		p.wantToasts(copied)
		p.pass(1000)
		p.wantToasts()
	})

	page.atEachSize(t, "Focus on a message", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(ownFile("o1", "a.txt", 10))
		if !wide {
			p.click("#ownTab")
		}
		p.click(ownTray + " li [data-action=remove]")
		// This message goes with its undo, after 6 seconds in any case.
		p.do(`window.holds = []; addEventListener("drop:toastHold", ({detail: {By, Held}}) => holds.push(By + " " + Held));
			document.querySelector("#toasts button").focus()`)
		p.do(`document.activeElement.blur()`)
		if got := enginetest.Eval[string](p.t, p.Page, "holds.join()"); got != "focus true,focus false" {
			p.t.Errorf("the message was told %q", got)
		}
	})

	for _, size := range [][2]int64{{320, 568}, {380, 800}, {900, 600}, {1280, 800}} {
		t.Run(fmt.Sprint("Buttons stay free/", size[0]), func(t *testing.T) {
			p := &feedPage{page.Page, t}
			run(t, p.Page, chromedp.EmulateViewport(size[0], size[1]))
			p.visit("/")
			p.Wait(t, started)
			covered := func(screen string) {
				t.Helper()
				p.notices("linkNotCopied", "codeNotCopied", "shareFailed")
				got := enginetest.Eval[struct {
					Messages, Buttons int
					Covered           []string
				}](t, p.Page, `(() => {
					// As far down as the user can scroll.
					for (const area of document.querySelectorAll("main, #waiting")) area.scrollTop = area.scrollHeight;
					const boxes = Array.from(document.querySelectorAll("#toasts [data-kind]"), (toast) => toast.getBoundingClientRect());
					// Of more messages than fit, the oldest are cut off.
					const place = document.querySelector("#toasts").parentElement.getBoundingClientRect();
					// The part of a button that is not scrolled out of the screen.
					const partOf = (button) => {
						const {left, right, top, bottom} = button.getBoundingClientRect();
						const view = button.closest("main")?.getBoundingClientRect() ?? {top: 0, bottom: innerHeight};
						return {left, right, top: Math.max(top, view.top), bottom: Math.min(bottom, view.bottom)};
					};
					const buttons = Array.from(document.querySelectorAll(
						"#trays footer button, #ended button, #waitingItems button, #home button, #cancel, #waiting button, header button"))
						.filter((button) => button.checkVisibility({visibilityProperty: true}))
						.filter((button) => partOf(button).bottom > partOf(button).top);
					const covered = buttons
						.filter((button) => {
							const {left, right, top, bottom} = partOf(button);
							return boxes.some((box) => box.left < right && left < box.right && Math.max(box.top, place.top) < bottom && top < box.bottom);
						})
						.map((button) => button.textContent.trim());
					return {Messages: boxes.length, Buttons: buttons.length, Covered: covered};
				})()`)
				if got.Messages != 3 || got.Buttons == 0 {
					t.Errorf("%s: %d messages and %d buttons, want 3 and some", screen, got.Messages, got.Buttons)
				}
				if len(got.Covered) > 0 {
					t.Errorf("%s: messages cover %q", screen, got.Covered)
				}
			}
			p.attach(ownFile("o1", "a.txt", 10))
			covered("home")
			p.pass(6000)
			p.push(guest4821)
			covered("connecting")
			p.pass(6000)
			p.push(ended("unreachable", nil))
			p.connectedGuest(offer("r1", "a.txt", 10))
			covered("transfer")
			p.push(ended("lost", nil))
			p.wantVisible(retryButton, true)
			covered("ended")
			p.push(hostSession)
			p.attach(hostSession, codeIs("4821"))
			covered("waiting")
		})
	}
}

// Covers the message of "Interrupted downloads in a folder".
func TestInterruptedMessage(t *testing.T) {
	const interruptedMessage = "error: O download foi interrompido."
	page := openShell(t, "/")
	folder, ids := files("fotos", 240)

	page.atEachSize(t, "Folder interrupted", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(append(folder, inState("receiving", ids)...)...)
		lost := []event{linkState("reconnecting")}
		for _, id := range ids {
			lost = append(lost, because(received(id, "available"), "interrupted"))
		}
		p.push(lost...)
		p.pass(1000)
		p.wantToasts(interruptedMessage)
		p.wantText(row("received", 1)+" [data-part=word]", "· disponível")
		p.wantText(row("received", 1)+" [data-part=note]", text.OfferedNote("interrupted"))
		p.pass(6000)
		// The next link brings the offers again, with their reason.
		p.push(connectedTo("Galaxy de Ana", false), offer(ids[0], "fotos/0.jpg", mib), because(received(ids[0], "available"), "interrupted"))
		p.push(withdrawn(ids[1]))
		p.pass(1000)
		p.wantToasts()
	})

	page.atEachSize(t, "Second download of a folder cut", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "fotos/a.jpg", 10), again("r1"), received("r1", "receiving"))
		p.push(because(again("r1"), "interrupted"))
		p.pass(1000)
		p.wantToasts(interruptedMessage)
		p.pass(6000)
		p.push(because(received("r1", "done"), "interrupted")) // Only the offer has gone.
		p.pass(1000)
		p.wantToasts()
	})

	page.atEachSize(t, "Second download cancelled by its user", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a", 10), again("r1"), received("r1", "receiving"), offer("r2", "b", 10), received("r2", "receiving"))
		p.click(row("received", 1) + " [data-action=cancel]")
		p.wantCommand("stop", "r1")
		p.push(because(again("r1"), "interrupted"))
		p.pass(1000)
		p.wantToasts()
		// The next one is not the user's.
		p.push(received("r1", "receiving"))
		p.push(because(again("r1"), "interrupted"))
		p.pass(1000)
		p.wantToasts(interruptedMessage)
	})

	// The user ended the zip with it, and the rows say what became of the others.
	page.atEachSize(t, "One file of a zip cancelled by its user", "/", func(p *feedPage, wide bool) {
		few, ids := files("fotos", 3)
		p.connectedGuest(append(few, inState("pulled", ids)...)...)
		p.click(row("received", 1) + " [data-action=open]")
		p.click(row("received", 2) + " [data-action=cancel]")
		p.wantCommand("stop", ids[1])
		p.push(because(received(ids[0], "available"), "interrupted"), received(ids[1], "available"),
			because(received(ids[2], "available"), "interrupted"))
		p.pass(1000)
		p.wantToasts()
		p.wantText(row("received", 1)+" [data-part=note]", text.OfferedNote("interrupted"))
	})

	page.atEachSize(t, "Session left by its user", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a", 10), again("r1"), received("r1", "receiving"))
		p.click(leaveButton)
		p.click("#leaveNow")
		p.push(because(again("r1"), "interrupted"), ended("ended", nil))
		p.pass(1000)
		p.wantScreen("home")
		p.wantToasts()
	})

	// The message waits a second for others of its kind.
	page.atEachSize(t, "Session left right after an interruption", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a", 10), received("r1", "receiving"))
		p.push(because(received("r1", "available"), "interrupted"))
		p.click(leaveButton)
		p.wantScreen("home")
		p.pass(1000)
		p.wantToasts()
	})

	page.atEachSize(t, "Other ends", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a", 10), received("r1", "receiving"), offer("r2", "b", 10), received("r2", "receiving"))
		p.push(received("r1", "available"), because(received("r2", "available"), "refused"))
		p.attach(guest4821, connectedTo("Galaxy de Ana", false), offer("r1", "a", 10), because(received("r1", "available"), "interrupted"))
		p.pass(1000)
		p.wantToasts()
	})
}

// listenAsReader records what a screen reader is told: the text that appears in
// a live region.
const listenAsReader = `{
	window.said = [];
	new MutationObserver((changes) => {
		for (const {type, target, addedNodes} of changes) {
			const element = target.nodeType === Node.ELEMENT_NODE ? target : target.parentElement;
			const region = element?.closest("[role=status], [role=alert], [aria-live]");
			const modal = document.querySelector("dialog:modal");
			if (modal && !modal.contains(region)) continue;
			if (!region?.checkVisibility() || region.ariaLive === "off") continue;
			const nodes = type === "characterData" ? [target] : Array.from(addedNodes);
			for (const node of nodes) {
				const text = node.nodeType === Node.COMMENT_NODE ? "" : node.textContent.trim();
				if (text) said.push(text);
			}
		}
	}).observe(document.body, {subtree: true, childList: true, characterData: true});
}`

func (p *feedPage) wantSaid(want ...string) {
	p.t.Helper()
	got := enginetest.Eval[[]string](p.t, p.Page, "said.splice(0)")
	if !slices.Equal(got, want) {
		p.t.Errorf("announced %q, want %q", got, want)
	}
}

func TestAnnouncementsOfThePage(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Large folder arrives", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.do(listenAsReader)
		var offers []event
		for i := range 240 {
			offers = append(offers, offer(fmt.Sprint("r", i), fmt.Sprintf("Fotos/%d.jpg", i), 1000))
		}
		p.push(offers...)
		p.failMany(20)
		p.pass(1000)
		p.wantSaid("250 arquivos oferecidos", "20 arquivos falharam.", "10 arquivos adicionados")
		p.push(received("r0", "receiving"), received("r1", "pulled"))
		for i := range int64(20) {
			p.push(progress("r0", false, i*50, 1000))
			p.pass(100)
		}
		p.push(received("r0", "done"))
		p.pass(2000)
		p.wantSaid()
	})

	// Each change of the connection is told once.
	page.atEachSize(t, "Connection", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.do(listenAsReader)
		p.push(guest4821)
		p.wantSaid() // The heading, which takes the focus, says it.
		p.push(linkWith("connecting", event{"reason": "away"}))
		p.wantSaid("Quem gerou o código está temporariamente desconectado. Continuando a tentar… Deixe esta tela aberta.")
		p.push(connectedTo("Galaxy de Ana", false))
		p.wantSaid("Conectado")
		p.push(linkState("reconnecting"), linkState("connecting"))
		p.wantSaid("Reconectando…")
		p.push(connectedTo("Galaxy de Ana", false))
		p.wantSaid("Conectado")
		p.push(ended("lost", nil))
		p.wantSaid("A conexão com o outro dispositivo foi perdida.")
	})

	page.atEachSize(t, "Guest that fails", "/", func(p *feedPage, wide bool) {
		p.waitingHost("4821")
		p.do(listenAsReader)
		p.push(linkState("connecting"))
		p.wantSaid("Conectando…")
		p.push(linkWith("waiting", event{"reason": "left"}))
		p.wantSaid("O outro dispositivo saiu.")
	})

	page.atEachSize(t, "Errors of the code field", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.push(guest4821)
		p.do(listenAsReader)
		p.push(ended("joinFailed", event{"reason": "rateLimited", "retryAfter": 48}))
		p.wantSaid("Muitas tentativas.")
		p.pass(20_000)
		p.wantSaid()
	})

	page.atEachSize(t, "Messages", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.do(listenAsReader)
		p.notices("linkCopied", "codeCopied")
		p.wantSaid("Link copiado", "Código copiado")
		p.pass(6000)
		p.wantSaid()
	})
}
