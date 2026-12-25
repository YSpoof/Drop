package pagetest

import (
	"fmt"
	"slices"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"drop/internal/web/enginetest"
)

const (
	mib = 1 << 20
	gib = 1 << 30
)

func TestTwoTrays(t *testing.T) {
	page := openFeed(t)
	running := []event{
		ownFile("o1", "filme.mp4", 100*mib), ownState("o1", "sending"),
		offer("r1", "fotos.zip", 100*mib), received("r1", "receiving"),
	}

	page.atEachWidth(t, "Phone", func(p *feedPage, wide bool) {
		p.push(running...)
		p.pass(2000)
		p.push(progress("o1", true, 10*mib, 100*mib), progress("r1", false, 50*mib, 100*mib))
		for done := range int64(3) {
			p.pass(1000)
			p.push(progress("o1", true, (done+2)*10*mib, 100*mib))
		}
		p.wantVisible("#receivedTray li", true)
		p.wantVisible("#ownTray li", wide)
		p.wantVisible("#ownTab", !wide)
		if wide {
			return
		}
		p.wantText("#ownTab", "Enviando 10,0 MB/s")
		p.wantVisible("#ownTab progress", true)
		if !p.is(`document.querySelector("#ownTab progress").value === 0.4`) {
			t.Error("the closed tab does not show its progress")
		}
	})

	page.atEachWidth(t, "First offer", func(p *feedPage, wide bool) {
		open := func() string {
			return enginetest.Eval[string](p.t, p.Page, `document.querySelector("[data-tray][data-open]").dataset.tray`)
		}
		if got := open(); got != "own" {
			t.Errorf("%s is open at first", got)
		}
		p.push(offer("r1", "a.txt", 1))
		if got := open(); got != "received" {
			t.Errorf("%s is open after the first offer", got)
		}
		if wide {
			return
		}
		p.click("#ownTab")
		p.push(offer("r2", "b.txt", 1))
		if got := open(); got != "own" {
			t.Errorf("a later offer opened %s", got)
		}
	})

	page.atEachWidth(t, "Tab chosen before the first offer", func(p *feedPage, wide bool) {
		if wide {
			return
		}
		p.click("#receivedTab")
		p.click("#ownTab")
		p.push(offer("r1", "a.txt", 1))
		p.wantVisible("#ownTray", true)
		p.wantVisible("#receivedTray", false)
	})

	page.atEachWidth(t, "Tabs by keyboard", func(p *feedPage, wide bool) {
		if wide {
			return
		}
		p.do(`document.getElementById("ownTab").focus()`)
		p.press(kb.ArrowRight)
		if !p.is(`document.activeElement.id === "receivedTab" && document.activeElement.ariaSelected === "true"`) {
			t.Error("the right arrow does not open the second tab")
		}
		p.wantVisible("#receivedTray", true)
		p.press(kb.ArrowLeft)
		p.wantVisible("#ownTray", true)
	})
}

func TestWindowMadeWider(t *testing.T) {
	p := openFeed(t)
	p.resize(600)
	events := []event{guestSession, linkState("connected"), ownFile("o1", "filme.mp4", 100*mib), ownState("o1", "sending")}
	for i := range 200 {
		events = append(events, offer(fmt.Sprintf("r%d", i), fmt.Sprintf("%d.jpg", i), mib))
	}
	p.push(append(events, received("r0", "receiving"), progress("r0", false, mib/2, mib))...)
	p.do(`document.querySelector("#receivedTray [data-part=scroller]").scrollTop = 5000`)
	p.do(`{
		const [button] = Array.from(document.querySelectorAll("#receivedTray li [data-action=remove]"))
			.filter((button) => button.getBoundingClientRect().top > 400);
		window.kept = {button, top: document.querySelector("#receivedTray [data-part=scroller]").scrollTop};
		button.focus({preventScroll: true});
	}`)
	check := func(what string, wide bool) {
		t.Helper()
		p.wantVisible("#ownTray", wide)
		p.wantVisible("#receivedTray", true)
		if !p.is(`document.activeElement === kept.button`) {
			t.Errorf("%s: the focus is lost", what)
		}
		if !p.is(`document.querySelector("#receivedTray [data-part=scroller]").scrollTop === kept.top`) {
			t.Errorf("%s: the scroll position is lost", what)
		}
	}
	p.resize(1200)
	p.push(progress("r0", false, 3*mib/4, mib))
	check("wider", true)
	p.wantText("#ownTray [data-part=summary]", "0 de 1 pronto, 0 B")
	p.wantText("#receivedTray [data-part=summary]", "0 de 200 prontos, 768,0 KB")

	// The tray in which the user works is the one that a narrow window shows.
	p.do(`feed.view.show("own")`)
	p.do(`kept.button.focus({preventScroll: true})`)
	p.resize(600)
	p.do("")
	check("narrower", false)
	p.do(`document.querySelector("#receivedTray [data-part=scroller]").scrollTop = 0`)
	p.wantText(row("received", 1)+" [data-part=detail]", "768,0 KB de 1,0 MB")
	p.wantNoCommand()
}

func TestTraySummary(t *testing.T) {
	openFeed(t).atEachWidth(t, "Mixed tray", func(p *feedPage, wide bool) {
		var events []event
		for i := range 248 {
			id := fmt.Sprintf("r%d", i)
			events = append(events, offer(id, id+".jpg", mib))
			switch {
			case i < 97:
				events = append(events, received(id, "done"))
			case i < 240:
				events = append(events, received(id, "pulled"))
			}
		}
		p.push(append(events, offerText("t1", "olá")...)...)
		if wide {
			p.wantText("#receivedTray [data-part=summary]", "97 de 248 prontos, 97,0 MB")
		} else {
			p.wantText("#receivedTab", "Recebendo 97 de 248 prontos")
		}
		for _, bar := range []string{"#receivedTab progress", "#receivedTray header progress"} {
			if got := enginetest.Eval[float64](p.t, p.Page, fmt.Sprintf(`document.querySelector(%q).value`, bar)); got != 97.0/240 {
				p.t.Errorf("%s at %v, want 97 of 240", bar, got)
			}
		}
	})
}

func TestEmptyTrays(t *testing.T) {
	openFeed(t).atEachWidth(t, "Just connected", func(p *feedPage, wide bool) {
		sent, arrived := "O que você quer enviar? Fotos, documentos, pastas ou um texto. ", "Nada chegou ainda O que o outro dispositivo enviar aparece aqui."
		if wide {
			p.wantText("#ownTray [data-part=empty]", sent+"Arraste para cá ou escolha abaixo.")
			p.wantText("#receivedTray [data-part=empty]", arrived)
		} else {
			p.wantText("#ownTray [data-part=empty]", sent+"Toque em Adicionar.")
			p.click("#receivedTab")
			p.wantText("#receivedTray [data-part=empty]", arrived+" Quero enviar")
			p.click("#receivedTray [data-show=own]")
			p.wantVisible("#ownTray", true)
		}
		p.wantVisible("#ownTray [data-part=scroller]", false)
		p.wantVisible("#receivedTray [data-part=scroller]", false)

		p.push(ownFile("o1", "a.txt", 1))
		p.wantVisible("#ownTray [data-part=empty]", false)
		p.push(event{"type": "ownItemRemoved", "id": "o1", "addedId": "added-o1"})
		p.wantVisible("#ownTray [data-part=empty]", true)
	})
}

func TestAddButtons(t *testing.T) {
	openFeed(t).atEachWidth(t, "Add", func(p *feedPage, wide bool) {
		want := []string{"files", "folder", "text", "paste"}
		if wide {
			if got := enginetest.Eval[string](p.t, p.Page, `document.querySelector("#ownTray [data-add=paste]").ariaLabel`); got != "Colar o que copiei" {
				p.t.Errorf("the button to paste is named %q", got)
			}
			for _, kind := range want {
				p.click("#ownTray [data-add=" + kind + "]")
			}
		} else {
			for _, kind := range want {
				p.click("#ownTray [popovertarget]")
				p.click("#addMenu [data-add=" + kind + "]")
				p.wantVisible("#addMenu", false)
			}
		}
		if got := enginetest.Eval[[]string](p.t, p.Page, "feed.added"); !slices.Equal(got, want) {
			p.t.Errorf("asked to add %q, want %q", got, want)
		}
		if !wide {
			return
		}
		p.resize(900)
		p.do("")
		if !p.is(`(() => {
			const footer = document.querySelector("#ownTray footer");
			const buttons = Array.from(footer.querySelectorAll("[data-add]"));
			return footer.scrollWidth <= footer.clientWidth && buttons.length === 4 && buttons.every(({offsetHeight, offsetTop, scrollWidth, clientWidth}) =>
				offsetHeight === 44 && offsetTop === buttons[0].offsetTop && scrollWidth <= clientWidth);
		})()`) {
			p.t.Error("the buttons do not fit into one line at 900 pixels")
		}
	})
}
