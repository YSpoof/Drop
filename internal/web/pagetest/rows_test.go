package pagetest

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"drop/internal/text"
	"drop/internal/web/enginetest"
)

func TestRunningItem(t *testing.T) {
	page := openFeed(t)
	const size = 32 * gib / 10

	page.atEachWidth(t, "Running download", func(p *feedPage, wide bool) {
		p.push(offer("r1", "Aniversário da Bia.mp4", size), received("r1", "receiving"))
		const speed = 383 * mib / 10
		at := func(seconds int64) int64 { return 13*gib/10 - (4-seconds)*speed }
		p.push(progress("r1", false, at(0), size))
		item := row("received", 1)
		// The first bytes were there within no time, so there is no speed yet.
		if got := p.text(item + " [data-part=detail]"); !strings.HasSuffix(got, " GB de 3,2 GB") {
			p.t.Errorf("a running item without a speed shows %q", got)
		}
		for second := range int64(4) {
			p.pass(1000)
			p.push(progress("r1", false, at(second+1), size))
		}
		p.wantText(item+" [data-part=detail]", "1,3 GB de 3,2 GB · 38,3 MB/s · 51 s")
		p.wantVisible(item+" progress", true)
		if got := enginetest.Eval[string](p.t, p.Page, `document.querySelector("#receivedTray li progress").ariaLabel`); got != "Progresso de Aniversário da Bia.mp4" {
			p.t.Errorf("the bar is named %q", got)
		}
		// Nothing arrives any more, and the old speed must not stay.
		for range 5 {
			p.pass(1000)
		}
		if got := p.text(item + " [data-part=detail]"); got != "1,3 GB de 3,2 GB" {
			p.t.Errorf("a stalled item shows %q", got)
		}
	})

	page.atEachWidth(t, "Continued download", func(p *feedPage, wide bool) {
		const size, held = 1000 * mib, 300 * mib
		first := offer("r1", "filme.mkv", size)
		first["held"] = held
		p.push(first, received("r1", "receiving"), progress("r1", false, held, size))
		if got := enginetest.Eval[float64](p.t, p.Page, `document.querySelector("#receivedTray li progress").value`); got != 0.3 {
			p.t.Errorf("the bar starts at %v, want 0.3", got)
		}
		p.pass(1000)
		p.push(progress("r1", false, held+10*mib, size))
		if got := p.text(row("received", 1) + " [data-part=detail]"); !strings.Contains(got, "10,0 MB/s") {
			p.t.Errorf("first speed in %q, want 10,0 MB/s", got)
		}
	})

	page.atEachWidth(t, "Reconnecting", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a.zip", 100*mib), received("r1", "receiving"), ownFile("o1", "b.zip", 100*mib), ownState("o1", "sending"))
		for i := range int64(3) {
			p.pass(1000)
			p.push(progress("r1", false, (i+1)*mib, 100*mib), progress("o1", true, (i+1)*mib, 100*mib))
		}
		p.push(linkState("reconnecting"), received("r1", "interrupted"))
		p.wantText(row("received", 1)+" [data-part=word]", "· esperando quem envia voltar")
		p.wantText(row("received", 1)+" [data-part=detail]", "3,0 MB de 100,0 MB")
		if !wide {
			p.click("#ownTab")
		}
		p.wantText(row("own", 1)+" [data-part=word]", "· esperando o outro dispositivo")
		p.wantText(row("own", 1)+" [data-part=detail]", "3,0 MB de 100,0 MB")
	})
}

func TestStates(t *testing.T) {
	page := openFeed(t)
	page.atEachWidth(t, "States of received items", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a.pdf", 2*mib))
		item := row("received", 1)
		for _, c := range []struct {
			state   event
			word    string
			actions []string
		}{
			{received("r1", "available"), "· disponível", []string{"Baixar: a.pdf", "Remover: a.pdf"}},
			{received("r1", "pulled"), "· na fila", []string{"Cancelar: a.pdf"}},
			{received("r1", "interrupted"), "· esperando quem envia voltar", []string{"Cancelar: a.pdf"}},
			{because(received("r1", "failed"), "space"), "· falhou: não há espaço suficiente no disco. Libere espaço e tente de novo.",
				[]string{"Tentar de novo: a.pdf", "Remover: a.pdf"}},
			{because(received("r1", "failed"), "unknown"), "· falhou: erro desconhecido", []string{"Tentar de novo: a.pdf", "Remover: a.pdf"}},
			{received("r1", "done"), "· concluído", []string{"Remover: a.pdf"}},
		} {
			p.push(c.state)
			p.wantText(item+" [data-part=detail]", "2,0 MB")
			p.wantText(item+" [data-part=word]", c.word)
			p.wantActions(item, c.actions...)
		}
	})

	page.atEachWidth(t, "Session ended during a download", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a.pdf", mib), received("r1", "receiving"),
			because(received("r1", "failed"), "sessionEnded"), sessionLost)
		p.wantText(row("received", 1)+" [data-part=word]", "· falhou: a sessão terminou antes do fim")
		p.wantActions(row("received", 1), "Remover: a.pdf")
		p.wantVisible("#receivedTray [data-part=downloadAll]", false)
	})

	page.atEachWidth(t, "Withdrawn", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a.pdf", mib), offer("r2", "b.pdf", mib), received("r2", "receiving"),
			offer("r3", "c.pdf", mib), because(received("r3", "failed"), "changed"),
			withdrawn("r1"), withdrawn("r2"), withdrawn("r3"))
		p.wantNames("received", "b.pdf", "c.pdf")
		p.wantText(row("received", 1)+" [data-part=word]", "· falhou: o outro dispositivo não oferece mais o arquivo")
		p.wantText(row("received", 2)+" [data-part=word]", "· falhou: o arquivo mudou durante o envio")
		for n, name := range []string{"b.pdf", "c.pdf"} {
			p.wantActions(row("received", n+1), "Remover: "+name)
		}
		p.click(row("received", 1) + " [data-action=remove]")
		p.pass(6000)
		p.wantNames("received", "c.pdf")
		p.wantNoCommand()
	})

	page.atEachWidth(t, "States of sent items", func(p *feedPage, wide bool) {
		p.push(ownFile("o1", "a.pdf", 2*mib))
		item := row("own", 1)
		for _, c := range []struct {
			state event
			word  string
		}{
			{ownState("o1", "offered"), "· esperando o outro dispositivo"},
			{ownState("o1", "queued"), "· na fila"},
			{ownState("o1", "sending"), "· enviando"},
			{ownState("o1", "sent"), "· enviando"},
			{ownState("o1", "delivered"), "· entregue"},
			{ownState("o1", "declined"), "· recusado"},
			{because(ownState("o1", "failed"), "changed"), "· falhou: o arquivo mudou durante o envio. Adicione o arquivo de novo."},
			// The full disk is that of the other device.
			{because(ownState("o1", "failed"), "space"), "· falhou: não há espaço suficiente no disco"},
		} {
			p.push(c.state)
			p.wantText(item+" [data-part=word]", c.word)
		}
	})
}

func TestInterruptedDownloads(t *testing.T) {
	page := openFeed(t)
	begin := []event{{"type": "reset"}, browserInfo(0), {"type": "resetEnd"}, guestSession, linkState("connected")}
	first, second, refused := text.OfferedNote("interrupted"), text.DoneNote("interrupted"), text.OfferedNote("refused")
	want := func(p *feedPage, word, note string, actions ...string) {
		p.t.Helper()
		item := row("received", 1)
		p.wantText(item+" [data-part=word]", word)
		p.wantText(item+" [data-part=note]", note)
		p.wantActions(item, actions...)
	}

	page.atEachWidth(t, "Link lost during a download", func(p *feedPage, wide bool) {
		p.push(append(begin, offer("r1", "a.pdf", mib), received("r1", "receiving"), progress("r1", false, mib/2, mib))...)
		want(p, "· recebendo", "", "Cancelar: a.pdf")
		p.push(linkState("reconnecting"), because(received("r1", "available"), "interrupted"))
		want(p, "· disponível", first, "Baixar: a.pdf", "Remover: a.pdf")
		p.wantText(row("received", 1)+" [data-part=detail]", "1,0 MB")
		p.click(row("received", 1) + " [data-action=download]")
		p.wantCommand("pull", "r1")
		p.push(received("r1", "pulled"))
		want(p, "· na fila", "", "Cancelar: a.pdf")
	})

	page.atEachWidth(t, "Session over", func(p *feedPage, wide bool) {
		p.push(append(begin, offer("r1", "a.pdf", mib), because(received("r1", "available"), "interrupted"), sessionLost)...)
		want(p, "· disponível", first, "Remover: a.pdf")
	})

	page.atEachWidth(t, "Browser that did not begin", func(p *feedPage, wide bool) {
		p.push(append(begin, offer("r1", "a.pdf", mib), because(received("r1", "available"), "refused"))...)
		want(p, "· disponível", refused, "Baixar: a.pdf", "Remover: a.pdf")
	})

	page.atEachWidth(t, "Withdrawn after an interruption", func(p *feedPage, wide bool) {
		p.push(append(begin, offer("r1", "a.pdf", mib), because(received("r1", "available"), "interrupted"), withdrawn("r1"))...)
		want(p, "· falhou: o outro dispositivo não oferece mais o arquivo", first, "Remover: a.pdf")
	})

	page.atEachWidth(t, "Download again", func(p *feedPage, wide bool) {
		p.push(append(begin, offer("r1", "a.pdf", mib), again("r1"))...)
		want(p, "· concluído", "", "Baixar de novo: a.pdf", "Remover: a.pdf")
		p.click(row("received", 1) + " [data-action=downloadAgain]")
		p.wantCommand("pull", "r1")
		p.push(received("r1", "pulled"), received("r1", "receiving"))
		want(p, "· recebendo", "", "Cancelar: a.pdf")
		if !p.is(`document.activeElement.dataset.action === "cancel"`) {
			p.t.Error("the focus has left the row")
		}
		p.push(because(again("r1"), "interrupted"))
		want(p, "· concluído", second, "Baixar de novo: a.pdf", "Remover: a.pdf")
		p.push(because(received("r1", "done"), "interrupted"))
		want(p, "· concluído", second, "Remover: a.pdf")
		p.push(received("r1", "done"))
		want(p, "· concluído", "", "Remover: a.pdf")
	})

	page.atEachWidth(t, "Folder", func(p *feedPage, wide bool) {
		events, ids := files("fotos", 3)
		p.push(append(append(begin, events...), again(ids[0]), again(ids[1]), again(ids[2]))...)
		want(p, "· concluído", "", "Baixar de novo: fotos", "Remover: fotos")
		p.click(row("received", 1) + " [data-action=downloadAgain]")
		p.wantCommand("pull", ids...)
		p.push(because(again(ids[0]), "interrupted"))
		want(p, "· concluído", second, "Baixar de novo: fotos", "Remover: fotos")
		p.push(offer("r1", "fotos/b.jpg", mib), because(received("r1", "available"), "interrupted"))
		want(p, "· disponível", first, "Baixar: fotos", "Remover: fotos")
		p.push(because(received("r1", "available"), "refused"))
		want(p, "· disponível", refused, "Baixar: fotos", "Remover: fotos")
	})
}

// The longest sentences below a state, on the smallest window and with enlarged text.
func TestNotesFit(t *testing.T) {
	p := openShell(t, "/")
	p.attach()
	p.push(guest4821, connectedTo("Galaxy de Ana", true))
	p.push(interruptedEvents()...)
	for _, size := range []struct{ width, height, percent int64 }{{320, 568, 100}, {320, 568, 200}, {380, 800, 200}, {1280, 800, 200}} {
		run(t, p.Page, chromedp.EmulateViewport(size.width, size.height))
		p.do(fmt.Sprintf(`document.documentElement.style.fontSize = "%d%%"`, size.percent))
		at := fmt.Sprintf("%d by %d, %d%%", size.width, size.height, size.percent)
		p.wantNoSidewaysScroll(at)
		for n := range 6 {
			item := row("received", n+1)
			p.do(fmt.Sprintf(`document.querySelector(%q).scrollIntoView()`, item))
			if n != 4 { // It was downloaded again without a note.
				p.wantWhole(at, item+" [data-part=note]")
			}
			for _, action := range p.actions(item) {
				kind := map[string]string{text.ActionDownload: "download", text.ActionDownloadAgain: "downloadAgain", text.ActionRemove: "remove"}
				name, _, _ := strings.Cut(action, ":")
				p.wantReachable(at, item+" [data-action="+kind[name]+"]")
			}
		}
	}
}

func TestFolders(t *testing.T) {
	page := openFeed(t)
	photos := func() []event {
		var events []event
		for i := range 240 {
			folder := "Fotos Viagem/"
			if i >= 200 {
				folder += "Trilha/"
			}
			events = append(events, offer(fmt.Sprintf("p%d", i), fmt.Sprintf("%s%d.jpg", folder, i), 2*mib))
		}
		return events
	}

	page.atEachWidth(t, "Folder of photos", func(p *feedPage, wide bool) {
		p.push(photos()...)
		p.push(offer("r1", "a.txt", 1))
		p.wantNames("received", "Fotos Viagem", "a.txt")
		p.wantText(row("received", 1)+" [data-part=detail]", "240 arquivos, 480,0 MB")
		p.wantVisible("#receivedTray [data-part=crumbs]", false)

		p.click(row("received", 1) + " [data-action=open]")
		p.wantNames("received", append([]string{"Trilha"}, p.names("received")[1:]...)...)
		p.wantText("#receivedTray [data-part=crumbs]", "Fotos Viagem")
		if !p.is(`document.activeElement.dataset.action === "back"`) {
			p.t.Error("the focus is not on the way back")
		}
		p.click(row("received", 1) + " [data-action=open]")
		p.wantText("#receivedTray [data-part=crumbs]", "Trilha em Fotos Viagem")
		p.wantText(row("received", 1)+" [data-part=name]", "200.jpg")
		p.click("#receivedTray [data-action=back]")
		p.click("#receivedTray [data-action=back]")
		p.wantNames("received", "Fotos Viagem", "a.txt")
		if !p.is(`document.activeElement.textContent === "Fotos Viagem"`) {
			p.t.Error("the focus is not on the folder that was left")
		}
	})

	page.atEachWidth(t, "Running folder", func(p *feedPage, wide bool) {
		p.push(photos()...)
		p.push(received("p0", "done"), received("p1", "pulled"), received("p2", "receiving"), progress("p2", false, 0, 2*mib))
		for i := range int64(2) {
			p.pass(1000)
			p.push(progress("p2", false, (i+1)*mib/2, 2*mib))
		}
		p.wantText(row("received", 1)+" [data-part=detail]", "1 de 240 · 512,0 KB/s · 6 s")
		p.push(received("p1", "available"), because(received("p2", "failed"), "read"))
		p.wantText(row("received", 1)+" p", "240 arquivos, 480,0 MB · 1 falhou")
	})

	page.atEachWidth(t, "Scroll position of a folder", func(p *feedPage, wide bool) {
		events := []event{}
		for i := range 100 {
			events = append(events, offer(fmt.Sprintf("r%d", i), fmt.Sprintf("%d/a.txt", i), 1))
		}
		p.push(events...)
		p.do(`document.querySelector("#receivedTray [data-part=scroller]").scrollTop = 3000`)
		p.do(`{
			const {top} = document.querySelector("#receivedTray [data-part=scroller]").getBoundingClientRect();
			Array.from(document.querySelectorAll("#receivedTray [data-action=open]"))
				.find((button) => button.getBoundingClientRect().top > top + 100).click();
		}`)
		p.wantNames("received", "a.txt")
		p.click("#receivedTray [data-action=back]")
		if got := enginetest.Eval[float64](p.t, p.Page, `document.querySelector("#receivedTray [data-part=scroller]").scrollTop`); got != 3000 {
			p.t.Errorf("scrolled to %v after the way back, want 3000", got)
		}
	})

	page.atEachWidth(t, "Opened folder disappears", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a/b/c/1.txt", 1), offer("r2", "a/2.txt", 1))
		for range 3 {
			p.click("#receivedTray li [data-action=open]")
		}
		p.wantText("#receivedTray [data-part=crumbs]", "c em a / b")
		p.push(withdrawn("r1"))
		p.wantText("#receivedTray [data-part=crumbs]", "a")
		p.wantNames("received", "2.txt")
		p.push(withdrawn("r2"))
		p.wantVisible("#receivedTray [data-part=empty]", true)
		p.wantVisible("#receivedTray [data-part=crumbs]", false)
	})
}

func TestTextItems(t *testing.T) {
	page := openFeed(t)
	// The clipboard of the computer that runs the test stays as it is.
	const allow, refuse = `navigator.clipboard.writeText = async (text) => { window.copied = text; }`, `navigator.clipboard.writeText = async () => { throw new DOMException("", "NotAllowedError"); }`

	page.atEachWidth(t, "Address in a text", func(p *feedPage, wide bool) {
		const body = "  Álbum:\nhttps://fotos.example/viagem\tfim "
		p.push(offerText("t1", body)...)
		link := enginetest.Eval[[]string](p.t, p.Page,
			`(({href, target, rel, textContent}) => [href, target, rel, textContent])(document.querySelector("#receivedTray li a"))`)
		if want := []string{"https://fotos.example/viagem", "_blank", "noopener noreferrer", "https://fotos.example/viagem"}; !slices.Equal(link, want) {
			p.t.Errorf("link %q, want %q", link, want)
		}
		p.wantActions(row("received", 1), "Copiar: Álbum:", "Remover: Álbum:")
		for clipboard, want := range map[string]message{
			allow:  {"success", "Texto copiado", ""},
			refuse: {"error", "Não foi possível copiar o texto.", ""},
		} {
			p.do(clipboard)
			p.click(row("received", 1) + " [data-action=copy]")
			if got := p.messages(); !slices.Equal(got, []message{want}) {
				p.t.Errorf("messages %v, want %v", got, want)
			}
		}
		if got := enginetest.Eval[string](p.t, p.Page, "copied"); got != body {
			p.t.Errorf("copied %q, want %q", got, body)
		}
		p.wantNoCommand()
	})

	page.atEachWidth(t, "Address at the end", func(p *feedPage, wide bool) {
		item := row("received", 1)
		wantLink := func(when string) {
			p.t.Helper()
			if got := p.text(item + " a"); got != "https://fotos.example/viagem" {
				p.t.Errorf("%s the link shows %q", when, got)
			}
			p.wantVisible(item+" [data-action=expand]", false)
		}
		p.push(offerText("t1", "Álbum:\nhttps://fotos.example/viagem")...)
		wantLink("at first")
		// Each new row measures the others again.
		for n := range 3 {
			p.push(offer(fmt.Sprint("r", n), fmt.Sprint(n, ".txt"), 1))
			wantLink("after another offer")
		}
	})

	// The width of the tray stays, so nothing but the text says that the link fits again.
	page.atEachWidth(t, "Address that was cut for a while", func(p *feedPage, wide bool) {
		p.push(offerText("t1", strings.Repeat("palavra ", 20)+strings.Repeat("\n", 3)+"https://fotos.example/viagem")...)
		const limit = `document.querySelector("#receivedTray li [data-part=text]").style.webkitLineClamp`
		p.do(limit + ` = "2"`)
		p.push(offer("r1", "a.txt", 1))
		p.wantVisible(row("received", 1)+" a", false)
		p.wantVisible(row("received", 1)+" [data-action=expand]", true)
		p.do(limit + ` = ""`)
		p.push(offer("r2", "b.txt", 1))
		p.wantVisible(row("received", 1)+" a", true)
		p.wantVisible(row("received", 1)+" [data-action=expand]", false)
	})

	page.atEachWidth(t, "Addresses on two lines", func(p *feedPage, wide bool) {
		p.push(offerText("t1", "https://a.example/1\nhttps://b.example/2")...)
		hits := enginetest.Eval[[]string](p.t, p.Page, `(() => {
			const [first, second] = document.querySelectorAll("#receivedTray li a");
			const {left, top, height} = first.getBoundingClientRect();
			// From the middle of the first line to that of the second one.
			const lineHeight = second.getBoundingClientRect().top - top;
			const middle = top + height / 2;
			return Array.from({length: 49}, (_, i) => {
				const line = i / 24 - 0.5;
				return document.elementFromPoint(left + 20, middle + line * lineHeight).closest("a")?.href ?? "";
			});
		})()`)
		for i, hit := range hits {
			want := "https://a.example/1"
			if i > 24 {
				want = "https://b.example/2"
			}
			isEdge := i%24 <= 2 || i%24 >= 22 // Between the lines, a tap may also open nothing.
			if hit != want && !(isEdge && (hit == "" || i%24 == 0)) {
				p.t.Errorf("%d/24 below the top of the first line opens %q, want %q", i, hit, want)
			}
		}
	})

	// The text cuts off what lies outside it, such as a line around the focus.
	page.atEachWidth(t, "Focus on an address", func(p *feedPage, wide bool) {
		p.push(offerText("t1", "https://a.example/1")...)
		p.do(`document.querySelector("#receivedTray li a").focus({focusVisible: true})`)
		if !p.is(`(() => {
			const link = document.activeElement;
			const {outlineStyle, outlineWidth, outlineOffset} = getComputedStyle(link);
			const reach = parseFloat(outlineWidth) + parseFloat(outlineOffset);
			const inner = link.getBoundingClientRect();
			const outer = link.closest("[data-part=text]").getBoundingClientRect();
			return outlineStyle === "solid" && inner.top - reach >= outer.top && inner.bottom + reach <= outer.bottom;
		})()`) {
			p.t.Error("the line around the link is cut off")
		}
	})

	// Without its own direction, the address would be shown as elpmaxe.sotof.
	page.atEachWidth(t, "Address behind a direction control", func(p *feedPage, wide bool) {
		p.push(offerText("t1", "\u202ehttps://fotos.example/a")...)
		if got := enginetest.Eval[string](p.t, p.Page, `(({direction, unicodeBidi}) => direction + " " + unicodeBidi)(getComputedStyle(document.querySelector("#receivedTray li a")))`); got != "ltr isolate" {
			p.t.Errorf("the address is written as %q, want it isolated from left to right", got)
		}
	})

	page.atEachWidth(t, "Other schemes", func(p *feedPage, wide bool) {
		p.push(offerText("t1", "javascript:alert(1) data:text/html,x")...)
		p.wantText(row("received", 1)+" [data-part=text]", "javascript:alert(1) data:text/html,x")
		p.wantVisible("#receivedTray li a", false)
	})

	page.atEachWidth(t, "Many lines", func(p *feedPage, wide bool) {
		p.push(offerText("t1", strings.Repeat("linha\n", 40)+"última")...)
		p.push(offerText("t2", "curto")...)
		height := func() int {
			return enginetest.Eval[int](p.t, p.Page, `document.querySelector("#receivedTray li [data-part=text]").offsetHeight / 24`)
		}
		if got := height(); got != 12 {
			p.t.Errorf("%d lines are shown, want 12", got)
		}
		p.wantText(row("received", 1)+" [data-action=expand]", "Mostrar tudo : linha")
		p.wantVisible(row("received", 2)+" [data-action=expand]", false)
		p.click(row("received", 1) + " [data-action=expand]")
		if got := height(); got != 41 {
			p.t.Errorf("%d lines are shown, want 41", got)
		}
		p.wantText(row("received", 1)+" [data-action=expand]", "Mostrar menos : linha")

		p.press(kb.Enter)
		if got := height(); got != 12 {
			p.t.Errorf("%d lines are shown after the way back, want 12", got)
		}
		p.wantText(row("received", 1)+" [data-action=expand]", "Mostrar tudo : linha")
		if !p.is(`document.activeElement === document.querySelector("#receivedTray li [data-action=expand]")`) {
			p.t.Error("the focus has left the button")
		}
	})

	page.atEachWidth(t, "Many addresses", func(p *feedPage, wide bool) {
		p.push(offerText("t1", strings.Repeat("http://a.b ", 1489))...)
		links := func() int {
			return enginetest.Eval[int](p.t, p.Page, `document.querySelectorAll("#receivedTray li a").length`)
		}
		short := links()
		if short < 12 || short > 200 {
			p.t.Errorf("%d links in the short text", short)
		}
		allShown := `(() => {
			const text = document.querySelector("#receivedTray li [data-part=text]");
			const {bottom} = text.getBoundingClientRect();
			return text.scrollTop === 0 && Array.from(text.children).every((link) => link.getBoundingClientRect().bottom <= bottom + 1);
		})()`
		if !p.is(allShown) {
			p.t.Error("a link lies behind the end of the short text")
		}
		p.do(`document.querySelector("#receivedTray li a:last-of-type").focus()`)
		p.press(kb.Tab)
		if !p.is(`document.activeElement.dataset.action === "expand"`) || !p.is(allShown) {
			p.t.Error("the tabulator does not go from the last shown link to the button")
		}
		p.press(kb.Enter)
		if got := links(); got != 1489 {
			p.t.Errorf("%d links in the complete text, want 1489", got)
		}
		p.press(kb.Enter)
		if got := links(); got != short {
			p.t.Errorf("%d links in the short text again, want %d", got, short)
		}
	})
}

func TestForeignText(t *testing.T) {
	const markup = `<img src=x onerror=alert(1)>.txt`
	page := openFeed(t)
	noMarkup := func(p *feedPage) {
		p.t.Helper()
		if p.is(`document.querySelector("#trays img, #trays script, #trays b:not([data-part])") !== null`) {
			p.t.Error("a foreign text became markup")
		}
		if p.is(`document.documentElement.scrollWidth > innerWidth`) {
			p.t.Error("the page scrolls sideways")
		}
	}

	page.atEachWidth(t, "Markup in a file name", func(p *feedPage, wide bool) {
		p.push(offer("r1", markup, 1), offer("r2", "<b>{size}/{n}.txt", 1))
		p.wantNames("received", markup, "<b>{size}")
		p.wantActions(row("received", 1), "Baixar: "+markup, "Remover: "+markup)
		noMarkup(p)
		p.click(row("received", 2) + " [data-action=open]")
		p.wantText("#receivedTray [data-part=folder]", "<b>{size}")
		noMarkup(p)
	})

	// The extension stands last on the screen, whatever stands before it.
	page.atEachWidth(t, "Disguised extension", func(p *feedPage, wide bool) {
		names := []string{"\u200ffoto.jpg\u200f.exe", "\u061cfoto.jpg.exe", "\u05d0\u05d1 foto.jpg.exe", "\u0627foto\u0628.exe"}
		wantLast := func(selector string) {
			p.t.Helper()
			if !p.is(`(() => {
				const text = document.querySelector("` + selector + `").firstChild;
				const range = document.createRange();
				const left = (from, to) => { range.setStart(text, from); range.setEnd(text, to); return range.getBoundingClientRect(); };
				const end = text.length - 4;
				return left(end, text.length).left >= left(0, end).right - 1;
			})()`) {
				p.t.Errorf("the extension of %q does not stand last in %s", p.text(selector), selector)
			}
		}
		for i, name := range names {
			p.push(offer(fmt.Sprintf("r%d", i), name, 1), offer(fmt.Sprintf("f%d", i), name+"/a", 1))
		}
		for n := range names {
			wantLast(row("received", 2*n+1) + " [data-part=name]")
			wantLast(row("received", 2*n+2) + " [data-part=name]")
		}
		p.click(row("received", 2) + " [data-action=open]")
		wantLast("#receivedTray [data-part=folder]")
	})

	page.atEachWidth(t, "Direction controls", func(p *feedPage, wide bool) {
		const reversed = "\u202egnp.exe\u2066\u200f"
		p.push(offer("r1", "a"+reversed, 1))
		p.push(offerText("t1", "b"+reversed+"\nc")...)
		p.wantNames("received", "a"+reversed)
		for _, part := range []string{"name", "text"} {
			if got := enginetest.Eval[string](p.t, p.Page, `getComputedStyle(document.querySelector("#receivedTray li [data-part=`+part+`]")).unicodeBidi`); got != "isolate" && got != "plaintext" {
				p.t.Errorf("%s is not isolated from the text around it: %s", part, got)
			}
		}
	})

	page.atEachWidth(t, "16 KiB", func(p *feedPage, wide bool) {
		word := strings.Repeat("<b>", 16<<10/3)
		addresses := strings.Repeat("http://a.b ", 16<<10/11)
		p.push(offer("r1", word, 1))
		p.push(offerText("t1", word)...)
		p.push(offerText("t2", addresses)...)
		p.push(ownText("o1", strings.Repeat("\n", 16<<10)))
		if !p.is(fmt.Sprintf(`document.querySelector("#receivedTray li:nth-child(2) [data-part=text]").textContent === "<b>".repeat(%d)`, len(word)/3)) {
			p.t.Error("the text is not complete")
		}
		noMarkup(p)
		p.click(row("received", 2) + " [data-action=expand]")
		noMarkup(p)
	})
}
