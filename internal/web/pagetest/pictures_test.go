package pagetest

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

// sampleEvents is state 5 of the mockup: transfers in both directions, and a row
// of each kind.
func sampleEvents() []event {
	const address = "Rua das Palmeiras, 120, ap. 31. O interfone está quebrado, me liga quando chegar."
	events := offerText("t1", "Álbum completo da viagem, para quem quiser ver no navegador:\nhttps://fotos.example/viagem-chapada-2026")
	for i := range 240 {
		id, folder := fmt.Sprintf("p%d", i), "Fotos Viagem/Praia/"
		if i >= 144 {
			folder = "Fotos Viagem/Trilha/"
		}
		state := "pulled"
		if i < 97 {
			state = "done"
		}
		events = append(events, offer(id, fmt.Sprintf("%sIMG_%d.jpg", folder, 2040+i), 4*mib), received(id, state))
	}
	events = append(events,
		ownFile("o1", "Currículo Ana Souza.pdf", 340_000), ownState("o1", "delivered"),
		ownFile("o2", "Aniversário da Bia.mp4", 32*gib/10), ownState("o2", "sending"),
		ownFile("o3", "Backup das notas.zip", 512*mib), ownState("o3", "queued"),
		ownText("o4", address), ownState("o4", "delivered"),
		ownFile("o5", "Apresentação final, versão revisada com os comentários da orientadora (2).pptx", 48*mib), ownState("o5", "declined"),
		ownFile("o6", "Planilha de gastos.xlsx", 88_000),
		offer("r1", "Áudio da reunião.m4a", 18*mib), because(received("r1", "failed"), "space"),
		offer("r2", "Contrato de aluguel.pdf", 24*mib/10),
		received("p97", "receiving"),
	)
	for _, name := range []string{"Água", "Aluguel", "Condomínio", "Internet", "Luz", "Mercado"} {
		events = append(events, offer(name, "Recibos/"+name+" dezembro.pdf", 200_000))
	}
	return events
}

// interruptedEvents are downloads that ended early: a file, a second download, one
// that the browser did not begin, a folder, and a file that is not offered any more.
func interruptedEvents() []event {
	return append([]event{
		offer("r1", "Aniversário da Bia.mp4", 32*gib/10), because(received("r1", "available"), "interrupted"),
		offer("r2", "Contrato de aluguel.pdf", 24*mib/10), because(again("r2"), "interrupted"),
		offer("r3", "Áudio da reunião.m4a", 18*mib), because(received("r3", "available"), "refused"),
		offer("r4", "Backup das notas.zip", 512*mib), because(received("r4", "available"), "interrupted"), withdrawn("r4"),
		offer("r5", "Planilha de gastos.xlsx", 88_000), again("r5"),
	}, interruptedFolder()...)
}

// interruptedFolder is a zip that ended early.
func interruptedFolder() []event {
	return []event{
		offer("p1", "Fotos Viagem/1.jpg", 4*mib), because(received("p1", "available"), "interrupted"),
		offer("p2", "Fotos Viagem/2.jpg", 4*mib), because(received("p2", "available"), "interrupted"),
	}
}

// TestPictures writes the transfer screen to $GOTMPDIR/trays for a check by eye.
func TestPictures(t *testing.T) {
	page := openFeed(t)
	emulateScheme(t, page.Page, "light")
	dir := filepath.Join(os.Getenv("GOTMPDIR"), "trays")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	page.atEachWidth(t, "Transfers", func(p *feedPage, wide bool) {
		p.push(sampleEvents()...)
		p.push(progress("o2", true, 11*gib/10, 32*gib/10))
		for i := range int64(4) {
			p.pass(1000)
			p.push(progress("o2", true, 11*gib/10+(i+1)*38*mib, 32*gib/10), progress("p97", false, (i+1)*mib/2, 4*mib))
		}
		enginetest.Eval[any](p.t, p.Page, "document.fonts.ready.then(() => null)")
		ctx, cancel := p.Context(), func() {}
		defer cancel()
		picture, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
		if err != nil {
			t.Fatal(err)
		}
		width := map[bool]int{false: 380, true: 1280}[wide]
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("light-%d.png", width)), picture, 0o644); err != nil {
			t.Fatal(err)
		}
	})
}
