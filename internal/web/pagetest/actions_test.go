package pagetest

import (
	"fmt"
	"slices"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"drop/internal/web/enginetest"
)

// files are offers of n files of 1 MiB in a folder, with their ids.
func files(folder string, n int) (events []event, ids []string) {
	for i := range n {
		id := fmt.Sprintf("%s%d", folder, i)
		ids = append(ids, id)
		events = append(events, offer(id, fmt.Sprintf("%s/%d.jpg", folder, i), mib))
	}
	return events, ids
}

// inState gives all items the same state.
func inState(state string, ids []string) []event {
	var events []event
	for _, id := range ids {
		events = append(events, received(id, state))
	}
	return events
}

func TestDownloading(t *testing.T) {
	page := openFeed(t)

	page.atEachWidth(t, "Folder", func(p *feedPage, wide bool) {
		events, ids := files("fotos", 240)
		p.push(append(events, inState("done", ids[:40])...)...)
		p.click(row("received", 1) + " [data-action=download]")
		p.wantCommand("pull", ids[40:]...)
	})

	page.atEachWidth(t, "Download all", func(p *feedPage, wide bool) {
		events, ids := files("fotos", 8)
		p.push(append(events, because(received(ids[7], "failed"), "read"))...)
		const button = "#receivedTray [data-part=downloadAll]"
		if wide {
			p.wantText(button, "Baixar todos (7 arquivos, 7,0 MB)")
		} else {
			p.wantText(button, "Baixar todos")
		}
		p.click(button)
		p.wantCommand("pull", ids[:7]...)
		p.push(inState("pulled", ids[:7])...)
		p.wantVisible(button, false)
	})

	page.atEachWidth(t, "Single file", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a", 1), offer("r2", "b", 1), because(received("r2", "failed"), "space"))
		p.click(row("received", 1) + " [data-action=download]")
		p.wantCommand("pull", "r1")
		p.click(row("received", 2) + " [data-action=retry]")
		p.wantCommand("pull", "r2")
	})
}

func TestCancelling(t *testing.T) {
	page := openFeed(t)

	page.atEachWidth(t, "Cancel a download on a phone", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a.zip", mib), received("r1", "receiving"), offer("r2", "b.zip", mib), received("r2", "pulled"))
		p.click(row("received", 1) + " [data-action=cancel]")
		p.wantCommand("stop", "r1")
		p.push(received("r1", "available"), received("r2", "receiving"))
		p.wantActions(row("received", 1), "Baixar: a.zip", "Remover: a.zip")
		p.wantText(row("received", 2)+" [data-part=detail]", "0 B de 1,0 MB")
		// The cancel button has gone, and the focus is on the action in its place.
		if !p.is(`document.activeElement === document.querySelector("#receivedTray li [data-action=download]")`) {
			p.t.Error("the focus has left the row")
		}
	})

	page.atEachWidth(t, "Cancel a folder", func(p *feedPage, wide bool) {
		events, ids := files("fotos", 5000)
		p.push(append(events, inState("pulled", ids)...)...)
		p.click(row("received", 1) + " [data-action=cancel]")
		p.wantCommand("stop", ids...)
	})

	page.atEachWidth(t, "Own item", func(p *feedPage, wide bool) {
		p.push(ownFile("o1", "a.zip", mib), ownState("o1", "sending"))
		p.click(row("own", 1) + " [data-action=cancel]")
		p.wantCommand("remove", "o1")
		p.push(event{"type": "ownItemRemoved", "id": "o1", "addedId": "added-o1"})
		p.wantNames("own")
	})
}

func TestRemoving(t *testing.T) {
	page := openFeed(t)
	three := []event{offer("r1", "a", 1), offer("r2", "b", 1), offer("r3", "c", 1)}
	removed := message{"info", "Removido da lista", "Desfazer"}

	page.atEachWidth(t, "Undo", func(p *feedPage, wide bool) {
		p.push(three...)
		p.click(row("received", 2) + " [data-action=remove]")
		p.wantNames("received", "a", "c")
		if !p.is(`document.activeElement === document.querySelector("#receivedTray li:nth-child(2) [data-action=remove]")`) {
			p.t.Error("the focus is not on the next row")
		}
		p.pass(5999)
		p.do("feed.runAction()")
		if got := p.messages(); !slices.Equal(got, []message{removed}) {
			p.t.Errorf("messages %v, want %v", got, removed)
		}
		p.wantNames("received", "a", "b", "c")
		p.pass(10_000)
		p.wantNoCommand()
	})

	page.atEachWidth(t, "No undo", func(p *feedPage, wide bool) {
		p.push(append(slices.Clone(three), ownFile("o1", "d", 1))...)
		p.click(row("received", 1) + " [data-action=remove]")
		p.pass(5999)
		p.wantNoCommand()
		p.pass(1)
		p.wantCommand("dismiss", "r1")
		if !wide {
			p.click("#ownTab")
		}
		p.click(row("own", 1) + " [data-action=remove]")
		p.wantVisible("#ownTray [data-part=empty]", true)
		p.pass(6000)
		p.wantCommand("remove", "added-o1")
	})

	page.atEachWidth(t, "Leaving", func(p *feedPage, wide bool) {
		p.push(three...)
		p.click(row("received", 1) + " [data-action=remove]")
		if !p.is("feed.visible() === 1") {
			p.t.Error("no message with the undo action")
		}
		p.do("feed.view.model.flush()")
		p.wantCommand("dismiss", "r1")
		if !p.is("feed.visible() === 0") {
			p.t.Error("the undo action outlives the removal")
		}
	})
}

func TestStaleClicks(t *testing.T) {
	page := openFeed(t)

	page.atEachWidth(t, "Double click on cancel", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a", mib), received("r1", "receiving"))
		p.do(`{
			// The engine answers before the second click.
			document.addEventListener("click", () => feed.push([{type: "receivedState", id: "r1", state: "available"}]), {once: true});
		}`)
		p.doubleClick(row("received", 1) + " [data-action=cancel]")
		p.wantCommand("stop", "r1")
		p.wantNames("received", "a")
	})

	page.atEachWidth(t, "Double click on remove", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a", 1), offer("r2", "b", 1), offer("r3", "c", 1))
		p.doubleClick(row("received", 1) + " [data-action=remove]")
		p.wantNames("received", "b", "c")
		p.click(row("received", 1) + " [data-action=remove]")
		p.wantNames("received", "c")
	})

	page.atEachWidth(t, "Double click on a folder", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a/b/1", 1), offer("r2", "a/b/2", 1))
		// The way back appears there.
		at := enginetest.Eval[[]float64](p.t, p.Page,
			`(({left, top}) => [left + 15, top + 25])(document.querySelector("#receivedTray li").getBoundingClientRect())`)
		p.doubleClickAt(at[0], at[1])
		p.wantText("#receivedTray [data-part=folder]", "a")
	})

	page.atEachWidth(t, "Another row between press and release", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a", 1))
		p.do(`window.button = document.querySelector("#receivedTray li [data-action=download]")`)
		p.pressAndRelease(row("received", 1)+" [data-action=download]", func() {
			// Safari does not focus a button that is pressed.
			p.do(`document.activeElement.blur()`)
			p.push(withdrawn("r1"), offer("r2", "b.exe", 1))
		})
		if !p.is(`button.isConnected && button.textContent.includes("b.exe")`) {
			p.t.Error("the button was not used for the other row")
		}
		p.wantNoCommand()
		p.click(row("received", 1) + " [data-action=download]")
		p.wantCommand("pull", "r2")
	})
}

func TestFocusStaysInTheTrays(t *testing.T) {
	page := openFeed(t)
	wantFocus := func(p *feedPage, id string) {
		p.t.Helper()
		if got := enginetest.Eval[string](p.t, p.Page, `document.activeElement.id || document.activeElement.outerHTML`); got != id {
			p.t.Errorf("the focus is on %.200s, want %s", got, id)
		}
	}

	page.atEachWidth(t, "After download all", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a", 1), offer("r2", "b", 1))
		p.do(`document.querySelector("#receivedTray [data-part=downloadAll]").focus()`)
		p.press(kb.Enter)
		p.wantCommand("pull", "r1", "r2")
		p.push(inState("pulled", []string{"r1", "r2"})...)
		wantFocus(p, "receivedTray")
	})

	page.atEachWidth(t, "First offer", func(p *feedPage, wide bool) {
		button := "[popovertarget]"
		if wide {
			button = "[data-add=text]"
		}
		p.do(`document.querySelector("#ownTray footer ` + button + `").focus()`)
		p.push(offer("r1", "a", 1))
		if !wide {
			wantFocus(p, "receivedTab")
		} else if !p.is(`document.activeElement.dataset.add === "text"`) {
			p.t.Error("the focus has left a visible button")
		}
	})

	page.atEachWidth(t, "To the other tray", func(p *feedPage, wide bool) {
		if wide {
			return
		}
		p.click("#receivedTab")
		p.do(`document.querySelector("#receivedTray [data-show=own]").focus()`)
		p.press(kb.Enter)
		wantFocus(p, "ownTab")
	})
}

func TestFeedAttachedAgain(t *testing.T) {
	openFeed(t).atEachWidth(t, "Feed attached again", func(p *feedPage, wide bool) {
		state := append([]event{guestSession, linkState("connected")}, sampleEvents()...)
		p.push(sampleEvents()...)
		p.do(`document.querySelector("#receivedTray li [data-action=copy]").focus()`)
		show := func() string {
			return enginetest.Eval[string](p.t, p.Page, `document.getElementById("trays").innerText + document.activeElement.outerHTML`)
		}
		before := show()
		p.push(event{"type": "reset"})
		p.push(append(state, event{"type": "resetEnd"})...)
		if after := show(); after != before {
			p.t.Errorf("the page shows %q, before %q", after, before)
		}
	})
}

func TestAnnouncements(t *testing.T) {
	openFeed(t).atEachWidth(t, "Large folder arrives", func(p *feedPage, wide bool) {
		p.do(`{
			window.announced = [];
			new MutationObserver(() => {
				const text = document.querySelector("#trays [role=status]").textContent;
				if (text) announced.push(text);
			}).observe(document.querySelector("#trays [role=status]"), {childList: true, characterData: true, subtree: true});
		}`)
		events, ids := files("fotos", 240)
		p.push(events[:100]...)
		p.push(events[100:]...)
		p.pass(3000)
		p.push(append(inState("receiving", ids), progress(ids[0], false, 10, mib))...)
		p.pass(3000)
		if got := enginetest.Eval[[]string](p.t, p.Page, "announced"); !slices.Equal(got, []string{"240 arquivos oferecidos"}) {
			p.t.Errorf("announced %q, want the 240 files once", got)
		}
		if got := enginetest.Eval[int](p.t, p.Page, `document.querySelectorAll("#trays :is([aria-live], [role=status], [role=alert])").length`); got != 1 {
			p.t.Errorf("%d live regions, want 1", got)
		}
	})
}

func TestOffersAfterReconnecting(t *testing.T) {
	openFeed(t).atEachWidth(t, "Offered again", func(p *feedPage, wide bool) {
		announced := func() string {
			return enginetest.Eval[string](p.t, p.Page, `document.querySelector("#trays [role=status]").textContent`)
		}
		p.push(offer("r1", "a", 1), offer("r2", "b", 2))
		p.pass(1000)
		if got := announced(); got != "2 arquivos oferecidos" {
			p.t.Errorf("announced %q", got)
		}
		p.do(`document.querySelector("#trays [role=status]").textContent = ""`)
		// A peer that was started again gives its files other ids.
		p.push(linkState("reconnecting"), linkState("connecting"), linkState("connected"),
			withdrawn("r1"), withdrawn("r2"), offer("r1", "a", 1), offer("r9", "b", 2))
		p.pass(3000)
		if got := announced(); got != "" {
			p.t.Errorf("announced %q for offers that were there before", got)
		}
		p.push(offer("r10", "c", 3))
		p.pass(1000)
		if got := announced(); got != "1 arquivo oferecido" {
			p.t.Errorf("announced %q for a new offer", got)
		}
	})
}

func TestTouchAreas(t *testing.T) {
	openFeed(t).atEachWidth(t, "Controls", func(p *feedPage, wide bool) {
		p.push(sampleEvents()...)
		small := enginetest.Eval[[]string](p.t, p.Page, `Array.from(document.querySelectorAll("#trays button"))
			.filter((button) => button.checkVisibility({visibilityProperty: true}) && button.dataset.action !== "open")
			.filter((button) => button.offsetWidth < 44 || button.offsetHeight < 44)
			.map((button) => button.outerHTML)`)
		if len(small) != 0 {
			p.t.Errorf("smaller than 44 pixels: %q", small)
		}
		// The whole row opens a folder.
		p.do(`{
			const {left, top} = document.querySelector("#receivedTray li:has([data-action=open])").getBoundingClientRect();
			document.elementFromPoint(left + 2, top + 2).click();
		}`)
		p.wantText("#receivedTray [data-part=folder]", "Fotos Viagem")
		// The focus is on the way back.
		p.press(kb.Enter)
		p.wantVisible("#receivedTray [data-part=crumbs]", false)
	})
}

func TestSaving(t *testing.T) {
	page := openFeed(t)
	attach := func(info event) []event {
		return []event{{"type": "reset"}, info, guestSession, linkState("connected"), {"type": "resetEnd"}}
	}
	disk := event{"type": "browserInfo", "storage": "disk", "saveByTap": false, "missing": []string{}}
	byTap := event{"type": "browserInfo", "storage": "disk", "saveByTap": true, "missing": []string{}}
	three, ids := files("fotos", 3)
	three = append(append(three, inState("done", ids)...), offer("r1", "a.pdf", 1), received("r1", "done"))
	wantSave := func(p *feedPage, ids ...string) {
		p.t.Helper()
		got := p.commands()
		if len(got) != 1 || got[0].Type != "save" || !slices.Equal(got[0].IDs, ids) || got[0].During != "click" {
			p.t.Errorf("commands %v, want a save of %q within the click", got, ids)
		}
	}

	page.atEachWidth(t, "Save again", func(p *feedPage, wide bool) {
		p.push(append(attach(disk), three...)...)
		p.wantActions(row("received", 2), "Remover: a.pdf")
		p.push(copies("saved", append([]string{"r1"}, ids...)...))
		p.wantActions(row("received", 2), "Salvar de novo: a.pdf", "Remover: a.pdf")
		p.wantVisible("#receivedTray [data-part=saveAll]", false)
		p.click(row("received", 2) + " [data-action=saveAgain]")
		wantSave(p, "r1")
		p.click(row("received", 1) + " [data-action=saveAgain]")
		wantSave(p, ids...)
		p.push(copies("gone", "r1"))
		p.wantActions(row("received", 2), "Remover: a.pdf")
	})

	page.atEachWidth(t, "iPhone home-screen app", func(p *feedPage, wide bool) {
		p.push(append(attach(byTap), three...)...)
		p.wantVisible("#receivedTray [data-part=saveByTap]", false)
		p.push(copies("ready", append([]string{"r1"}, ids...)...))
		p.wantText("#receivedTray [data-part=saveByTap]", "Neste dispositivo, um arquivo recebido só é salvo quando você toca em Salvar.")
		p.wantActions(row("received", 1), "Salvar: fotos", "Remover: fotos")
		p.wantActions(row("received", 2), "Salvar: a.pdf", "Remover: a.pdf")
		p.wantText("#receivedTray [data-part=saveAll]", "Salvar todos")
		p.click(row("received", 2) + " [data-action=save]")
		wantSave(p, "r1")
		p.click("#receivedTray [data-part=saveAll]")
		wantSave(p, append(slices.Clone(ids), "r1")...)
	})

	page.atEachWidth(t, "Share sheet refused", func(p *feedPage, wide bool) {
		p.push(append(append(attach(byTap), three...), copies("ready", "r1"))...)
		p.click(row("received", 2) + " [data-action=save]")
		p.push(event{"type": "commandFailed", "command": "save", "reason": "share"})
		want := message{"error", "Este dispositivo não aceita compartilhar este arquivo. Receba o arquivo no navegador Safari.", ""}
		if got := p.messages(); !slices.Equal(got, []message{want}) {
			p.t.Errorf("messages %v, want %v", got, want)
		}
		p.wantActions(row("received", 2), "Salvar: a.pdf", "Remover: a.pdf")
	})

	page.atEachWidth(t, "Engine without browser parts", func(p *feedPage, wide bool) {
		p.push(three...)
		p.wantActions(row("received", 2), "Remover: a.pdf")
		p.wantVisible("#receivedTray [data-part=saveAll]", false)
		p.wantVisible("#receivedTray [data-part=memoryLimit]", false)
	})

	page.atEachWidth(t, "Private window", func(p *feedPage, wide bool) {
		p.push(attach(event{"type": "browserInfo", "storage": "memory", "fileLimit": 512 * mib, "saveByTap": false, "missing": []string{}})...)
		p.push(offer("r1", "a.pdf", 1))
		p.wantText("#receivedTray [data-part=memoryLimit]", "Esta janela só recebe até 512,0 MB por vez. "+
			"Para receber mais, use uma janela normal de um navegador atualizado ou o aplicativo para computador.")
	})
}
