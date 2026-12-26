package pagetest

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/build"
	"drop/internal/web"
	"drop/internal/web/enginetest"
)

// Chrome's own check of the web manifest finds nothing, and each image has the
// size that the manifest states.
func TestManifestInChrome(t *testing.T) {
	address := serveSite(t, web.Config{Manifest: true}, build.Version)
	p := enginetest.NewProfile(t).Start(t).Open(t, "about:blank")
	stubAddressService(t, p)
	run(t, p, chromedp.Navigate(address+"/"))
	p.Wait(t, started)
	manifest, err := chromedp.Call(p.Context(), cdppage.GetAppManifest, cdppage.GetAppManifestParams{})
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Data == "" {
		t.Error("Chrome found no manifest")
	}
	for _, problem := range manifest.Errors {
		t.Errorf("manifest, line %d: %s", problem.Line, problem.Message)
	}
	install, err := chromedp.Call(p.Context(), cdppage.GetInstallabilityErrors, cdp.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range install.InstallabilityErrors {
		t.Errorf("not installable: %s %v", problem.ErrorID, problem.ErrorArguments)
	}
	wrong := enginetest.Eval[[]string](t, p, `(async () => {
		const {icons, screenshots} = await (await fetch("/manifest.json")).json();
		const wrong = [];
		for (const {src, sizes} of [...icons, ...screenshots]) {
			const image = new Image();
			image.src = src;
			await image.decode();
			const real = image.naturalWidth + "x" + image.naturalHeight;
			if (real !== sizes) wrong.push(src + " has " + real + " instead of " + sizes);
		}
		return wrong;
	})()`)
	for _, problem := range wrong {
		t.Error(problem)
	}
}

// TestTakeManifestScreenshots takes the two pictures of the web manifest from the
// transfer screen. It writes over files of the repository, so it runs only with
// DROP_TAKE_SCREENSHOTS=1.
func TestTakeManifestScreenshots(t *testing.T) {
	if os.Getenv("DROP_TAKE_SCREENSHOTS") != "1" {
		t.Skip("DROP_TAKE_SCREENSHOTS is not 1")
	}
	page := openShell(t, "/")
	emulateScheme(t, page.Page, "light")
	for _, shot := range []struct {
		file                  string
		width, height, factor int64
		own, peer             string
		phone                 bool
	}{
		{"screenshotNarrow.webp", 360, 640, 2, "Celular da Ana", "Notebook da Ana", true},
		{"screenshotWide.webp", 1280, 720, 1, "Notebook da Ana", "Celular da Ana", false},
	} {
		p := &feedPage{page.Page, t}
		run(t, p.Page, chromedp.EmulateViewport(shot.width, shot.height, chromedp.EmulateScale(float64(shot.factor))))
		p.visit("/")
		p.Wait(t, started)
		p.attach(storedSettings(shot.own, false))
		p.do(fmt.Sprintf(`dispatchEvent(new CustomEvent("drop:browser", {detail: {Missing: [], DefaultName: "", InstallWay: "", Installed: false, Phone: %t, CanNotify: true}}))`, shot.phone))
		p.push(guest4821, connectedTo(shot.peer, true))
		var photos []event
		for i := range 48 {
			id, state := fmt.Sprintf("p%d", i), "pulled"
			if i < 31 {
				state = "done"
			}
			photos = append(photos, offer(id, fmt.Sprintf("Fotos da viagem/IMG_%d.jpg", 2040+i), 4*mib), received(id, state))
		}
		p.push(photos...)
		p.push(offer("r1", "Contrato de aluguel.pdf", 24*mib/10), received("r1", "done"),
			offer("r2", "Aniversário da Bia.mp4", 32*gib/10), received("r2", "receiving"),
			offer("r3", "Receita do bolo.docx", 88_000), offer("r4", "Música nova.mp3", 9*mib))
		p.push(offerText("t1", "Rua das Palmeiras, 120, ap. 31")...)
		p.push(ownFile("o1", "Currículo Ana Souza.pdf", 340_000), ownState("o1", "delivered"),
			ownFile("o2", "Apresentação final.pptx", 48*mib), ownState("o2", "sending"),
			ownFile("o3", "Planilha de gastos.xlsx", 88_000),
			ownText("o4", "https://fotos.example/viagem"), ownState("o4", "delivered"))
		p.push(received("p31", "receiving"))
		for i := range int64(9) { // Until every message has gone, and the speeds are steady.
			p.pass(1000)
			p.push(progress("r2", false, 11*gib/10+i*38*mib, 32*gib/10), progress("o2", true, 12*mib+i*3*mib, 48*mib),
				progress("p31", false, i*mib/3, 4*mib))
		}
		p.wantToasts()
		if shot.phone {
			p.click("#receivedTab")
		}
		p.wantVisible(receivedTray, true)
		enginetest.Eval[any](t, p.Page, `document.fonts.ready.then(() => document.activeElement.blur())`)
		quality := int64(90)
		image, err := chromedp.Call(p.Context(), cdppage.CaptureScreenshot, cdppage.CaptureScreenshotParams{
			Format: cdppage.CaptureScreenshotFormatWebp, Quality: &quality,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join("../assets/media", shot.file), image.Data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
