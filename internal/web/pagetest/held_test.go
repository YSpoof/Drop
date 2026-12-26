package pagetest

import (
	"math"
	"testing"

	"drop/internal/web/enginetest"
)

// An offer of which this device holds a part already, after a restart or a
// reload, shows that part in its row.
func TestHeldOffers(t *testing.T) {
	page := openFeed(t)
	const size, held = 200 * mib, 905 * mib / 10
	stored := func(id, name string) event {
		e := offer(id, name, size)
		e["held"] = held
		return e
	}
	shows := func(p *feedPage, detail, word string, bar float64) {
		p.t.Helper()
		item := row("received", 1)
		p.wantText(item+" [data-part=detail]", detail)
		p.wantText(item+" [data-part=word]", word)
		p.wantVisible(item+" progress", true)
		got := enginetest.Eval[float64](p.t, p.Page, `document.querySelector("#receivedTray li progress").value`)
		if math.Abs(got-bar) > 1e-9 {
			p.t.Errorf("the bar is at %v, want %v", got, bar)
		}
	}

	// A narrow window has no room for the summary; its tab shows it.
	summary := func(p *feedPage, wide bool, want string) {
		p.t.Helper()
		if wide {
			p.wantText("#receivedTray [data-part=summary]", want)
		}
	}

	page.atEachWidth(t, "File", func(p *feedPage, wide bool) {
		p.push(stored("r1", "filme.mp4"))
		const part = float64(held) / float64(size)
		shows(p, "90,5 MB de 200,0 MB", "· disponível", part)
		p.wantActions(row("received", 1), "Baixar: filme.mp4", "Remover: filme.mp4")
		summary(p, wide, "0 de 1 pronto, 0 B")

		p.push(received("r1", "pulled"))
		shows(p, "90,5 MB de 200,0 MB", "· na fila", part)
		p.push(received("r1", "receiving"), progress("r1", false, 100*mib, size))
		shows(p, "100,0 MB de 200,0 MB", "· baixando", 0.5)
		p.push(received("r1", "available"))
		shows(p, "100,0 MB de 200,0 MB", "· disponível", 0.5)
		summary(p, wide, "0 de 1 pronto, 0 B")
	})

	page.atEachWidth(t, "Folder", func(p *feedPage, wide bool) {
		p.push(stored("r1", "f/a.mp4"), stored("r2", "f/b.mp4"))
		shows(p, "2 arquivos, 181,0 MB de 400,0 MB", "· disponível", float64(held)/float64(size))
		summary(p, wide, "0 de 2 prontos, 0 B")
		// What is there of a finished file counts in the folder too.
		p.push(received("r1", "done"))
		shows(p, "2 arquivos, 290,5 MB de 400,0 MB", "· disponível", float64(size+held)/float64(2*size))
		summary(p, wide, "1 de 2 prontos, 200,0 MB")
	})
}
