package pagetest

import (
	"slices"
	"strings"
	"testing"

	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/downloads"
	"drop/internal/web"
	"drop/internal/web/enginetest"
)

const (
	installPage = "#installPage"
	installNow  = "#installNow"
	// offerInstall is what Chrome sends when the page can be installed. A second
	// call of its prompt fails, as in the browser.
	offerInstall = `
		window.prompted = [];
		let inClick = false;
		addEventListener("click", () => { inClick = true; }, {capture: true});
		addEventListener("click", () => { inClick = false; });
		const offer = new Event("beforeinstallprompt", {cancelable: true});
		offer.prompt = async () => { prompted.push(inClick); };
		offer.userChoice = Promise.resolve({outcome: "dismissed"});
		dispatchEvent(offer)`
)

// programs returns the names of the download links that the sheet shows.
func (p *feedPage) programs() []string {
	p.t.Helper()
	return enginetest.Eval[[]string](p.t, p.Page, `Array.from(document.querySelectorAll("#installSheet a"))
		.filter((link) => link.checkVisibility()).map((link) => link.textContent.trim().replace(/\s+/g, " "))`)
}

func TestInstallSheet(t *testing.T) {
	page := openShellWith(t, web.Config{Downloads: []string{downloads.LinuxCLI, downloads.WindowsCLI}}, "/")
	cli := []string{"Linha de comando, Windows", "Linha de comando, Linux"}
	at := func(scenario string, run func(p *feedPage)) {
		page.atEachSize(t, scenario, "/", func(p *feedPage, wide bool) {
			p.attach()
			run(p)
			if got := p.programs(); !slices.Equal(got, cli) {
				p.t.Errorf("programs %q, want %q", got, cli)
			}
			p.wantVisible("#nothingToInstall", false)
			p.wantFits(scenario)
		})
	}

	at("CLI only", func(p *feedPage) {
		p.openMenu(installSheet)
		p.wantVisible(installPage, true)
		if got := p.text(installSheet); strings.Contains(got, "Aplicativo para computador") {
			p.t.Errorf("the sheet offers the desktop app: %q", got)
		}
	})

	at("Install", func(p *feedPage) {
		p.do(offerInstall)
		p.openMenu(installSheet)
		p.wantText(installNow, "Instalar")
		p.wantVisible("#installMenu", false)
		p.click(installNow)
		if got := enginetest.Eval[[]bool](p.t, p.Page, "prompted"); !slices.Equal(got, []bool{true}) {
			p.t.Errorf("dialogs of the browser within a click: %v", got)
		}
		p.wantVisible(installNow, false)
		p.wantVisible("#installMenu", true)
		if !p.is(`document.activeElement.id === "installTitle"`) {
			p.t.Error("the focus is not on the title")
		}
	})

	at("Installed while the sheet is open", func(p *feedPage) {
		p.do(offerInstall)
		p.openMenu(installSheet)
		p.do(`dispatchEvent(new Event("appinstalled"))`)
		p.wantVisible(installPage, false)
	})

	at("Browser with a menu", func(p *feedPage) {
		p.openMenu(installSheet)
		p.wantVisible("#installMenu", true)
		p.wantVisible("#installIos", false)
		p.wantVisible(installNow, false)
	})

	page.asUserAgent(iPhoneSafari)
	at("iPhone", func(p *feedPage) {
		p.openMenu(installSheet)
		p.wantText("#installIos", "Toque no botão Compartilhar do navegador. Escolha Adicionar à Tela de Início.")
		p.wantVisible("#installMenu", false)
		p.wantVisible(installNow, false)
	})

	page.asUserAgent(iPhoneInApp)
	at("Browser inside another app", func(p *feedPage) {
		p.openMenu(installSheet)
		p.wantVisible(installPage, false)
	})

	page.asUserAgent(androidPhone)
	// The protocol cannot set the display mode.
	if _, err := chromedp.Call(page.Context(), cdppage.AddScriptToEvaluateOnNewDocument, cdppage.AddScriptToEvaluateOnNewDocumentParams{
		Source: `{
			const ask = matchMedia;
			window.matchMedia = (query) => ask(query === "(display-mode: standalone)" ? "all" : query);
		}`,
	}); err != nil {
		t.Fatal(err)
	}
	at("Already installed", func(p *feedPage) {
		p.openMenu(installSheet)
		p.wantVisible(installPage, false)
	})
}

// Covers all combinations of missing downloads: which links there are is the
// matter of TestClients in the package web.
func TestInstallSheetWithoutDownloads(t *testing.T) {
	page := openShell(t, "/")
	page.atEachSize(t, "Page alone", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.openMenu(installSheet)
		p.wantVisible(installPage, true)
		p.wantVisible("#nothingToInstall", false)
		if got := p.programs(); len(got) > 0 {
			p.t.Errorf("programs %q", got)
		}
		p.do(`dispatchEvent(new Event("appinstalled"))`)
		p.wantText("#nothingToInstall", "O Drop já está instalado neste dispositivo.")
	})
	page.asUserAgent(iPhoneInApp)
	page.atEachSize(t, "Nothing at all", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.openMenu(installSheet)
		p.wantVisible(installPage, false)
		p.wantText("#nothingToInstall", "Este navegador não instala o Drop. Ele funciona normalmente aqui na página.")
	})
}
