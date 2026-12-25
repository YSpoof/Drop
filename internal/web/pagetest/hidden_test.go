package pagetest

import (
	"testing"

	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

func TestHiddenPage(t *testing.T) {
	openFeed(t).atEachWidth(t, "Hidden page", func(p *feedPage, wide bool) {
		p.push(offer("r1", "a", mib))
		created, err := chromedp.CallBrowser(p.Context(), target.CreateTarget, target.CreateTargetParams{URL: "about:blank"})
		if err != nil {
			p.t.Fatal(err)
		}
		p.Wait(p.t, "document.hidden")
		// Without frames, nothing can wait until the page shows it.
		enginetest.Eval[any](p.t, p.Page, `feed.push([
			{type: "receivedState", id: "r1", state: "done"},
			{type: "offerReceived", id: "r2", kind: "file", name: "b", size: 1, held: 0},
		])`)
		if got := p.names("received"); len(got) != 1 {
			p.t.Errorf("the hidden page draws the rows %q", got)
		}
		if _, err := chromedp.CallBrowser(p.Context(), target.CloseTarget, target.CloseTargetParams{TargetID: created.TargetID}); err != nil {
			p.t.Fatal(err)
		}
		p.Wait(p.t, "!document.hidden")
		p.do("")
		p.wantNames("received", "a", "b")
		p.wantText(row("received", 1)+" [data-part=word]", "· concluído")
	})
}
