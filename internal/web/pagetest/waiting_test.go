package pagetest

import (
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/chromedp"

	"drop/internal/text"
	"drop/internal/web/enginetest"
)

func TestConnectingScreen(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Cancel", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.push(guest4821)
		p.wantScreen("joining")
		p.wantHeadingFocused()
		p.wantText("#joining h1", "Conectando…")
		p.wantText("[data-part=joinedCode]", "Código: 4821")
		p.wantText(link, "Conectando…")
		p.click("#cancel")
		p.wantScreen("home")
		p.wantAsked(asked{Type: "end"})
		p.push(ended("ended", nil))
		p.wantVisible(hostButton+":enabled", true)
		p.wantText(failure, "")
		p.wantField("")
	})

	page.atEachSize(t, "Host that is away", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.push(guest4821, linkWith("connecting", event{"reason": "away"}), event{"type": "joinFailed", "reason": "away"})
		p.wantScreen("joining")
		p.wantText("#joining h1", "O outro dispositivo saiu por um instante")
		if got := p.text("#joining p"); !strings.Contains(got, text.HostAway) {
			p.t.Errorf("the screen says %q", got)
		}
		p.push(event{"type": "joinFailed", "reason": "away"})
		p.wantAsked()
		p.push(linkState("connecting"))
		p.wantText("#joining h1", "Conectando…")
		p.push(connectedTo("Galaxy de Ana", false))
		p.wantScreen("transfer")
	})
}

// clipboard allows or refuses writing to it.
func (p *feedPage) clipboard(setting browser.PermissionSetting) {
	p.t.Helper()
	_, err := chromedp.Call(p.Context(), browser.SetPermission, browser.SetPermissionParams{
		Permission: &browser.PermissionDescriptor{Name: "clipboard-write"}, Setting: setting,
	})
	if err != nil {
		p.t.Fatal(err)
	}
}

// waitingHost shows the waiting screen with a code.
func (p *feedPage) waitingHost(code string) {
	p.t.Helper()
	p.attach()
	p.push(hostSession, event{"type": "server", "state": "connected"}, codeIs(code))
	p.wantScreen("waiting")
}

func (p *feedPage) wantQR(code string) {
	p.t.Helper()
	p.Wait(p.t, `document.querySelector("#waiting img")?.naturalWidth > 0`)
	if got := enginetest.Eval[string](p.t, p.Page, `document.querySelector("#waiting img").getAttribute("src")`); got != "/qr?c="+code {
		p.t.Errorf("the QR code is %q", got)
	}
}

func TestWaitingScreen(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Copy the link", "/", func(p *feedPage, wide bool) {
		p.clipboard(browser.PermissionSettingGranted)
		p.do(`window.copied = []; navigator.clipboard.writeText = async (text) => { copied.push(text); }`)
		p.waitingHost("4821")
		p.wantText("[data-part=code]", "4821")
		p.wantQR("4821")
		p.click("#copyLink")
		p.wantToasts("success: Link copiado")
		p.click("#copyCode")
		p.wantToasts("success: Link copiado", "success: Código copiado")
		if got := enginetest.Eval[string](p.t, p.Page, `copied.join().replace(location.origin, "origin")`); got != "origin/?c=4821,4821" {
			p.t.Errorf("the clipboard got %q", got)
		}
		// A message below the pointer stays.
		run(p.t, p.Page, chromedp.MouseEvent("mouseMoved", 1, 1))
		p.do("")
		p.pass(3000)
		p.wantToasts()
	})

	page.atEachSize(t, "Copy refused", "/", func(p *feedPage, wide bool) {
		p.do(`navigator.clipboard.writeText = async () => { throw new DOMException("refused", "NotAllowedError"); }`)
		p.waitingHost("4821")
		p.click("#copyLink")
		p.wantToasts("error: Não foi possível copiar o link.")
	})

	page.atEachSize(t, "Items while waiting", "/", func(p *feedPage, wide bool) {
		p.waitingHost("4821")
		p.wantVisible(receivedTray, false)
		p.wantVisible("#trays [role=tablist]", false)
		p.wantVisible(ownTray+" [data-part=empty]", wide)
		p.push(ownFile("o1", "a.txt", 5))
		p.wantVisible(ownTray+" li", true)
		if wide {
			p.click(ownTray + " [data-add=files]")
		} else {
			p.click(phoneAdd)
			p.click("#addMenu [data-add=files]")
		}
		if got := enginetest.Eval[[]string](p.t, p.Page, "feed.takeCalls()"); !slices.Equal(got, []string{"pickFiles"}) {
			p.t.Errorf("the host was asked for %q", got)
		}
	})

	page.atEachSize(t, "Give up the code", "/", func(p *feedPage, wide bool) {
		p.waitingHost("4821")
		p.wantText("#leave", "Sair")
		p.click("#leave")
		p.wantScreen("home")
		p.wantHeadingFocused()
		p.wantAsked(asked{Type: "end"})
	})

	page.atEachSize(t, "Changed code", "/", func(p *feedPage, wide bool) {
		p.waitingHost("4821")
		p.wantToasts()
		p.push(event{"type": "server", "state": "disconnected"}, event{"type": "server", "state": "connected"}, codeIs("0937"))
		p.wantText("[data-part=code]", "0937")
		p.wantQR("0937")
		p.wantToasts("info: O código mudou. O novo é 0937.")
	})

	page.atEachSize(t, "Waiting without a server", "/", func(p *feedPage, wide bool) {
		const lost = "[data-part=serverLost]"
		p.waitingHost("4821")
		p.wantVisible(lost, false)
		p.push(event{"type": "server", "state": "disconnected"})
		p.wantText(lost, text.ServerLost+" "+text.NobodyCanJoin)
		p.push(event{"type": "server", "state": "connected"}, codeIs("4821"))
		p.wantVisible(lost, false)
		p.wantText("[data-part=code]", "4821")
		p.wantToasts()
	})

	for reason, want := range map[string]string{
		"unreachable": "Um dispositivo tentou entrar e não conseguiu.", "updateNeeded": text.UpdatePeer, "left": "saiu",
	} {
		page.atEachSize(t, "Failed attempt of a guest: "+reason, "/", func(p *feedPage, wide bool) {
			const failed = "[data-part=guestFailure]"
			p.waitingHost("4821")
			p.push(linkState("connecting"))
			p.wantScreen("waiting")
			p.wantText(link, "Conectando…")
			p.push(linkWith("waiting", event{"reason": reason}))
			p.wantScreen("waiting")
			p.wantText("[data-part=code]", "4821")
			if got := p.text(failed); !strings.Contains(got, want) {
				p.t.Errorf("the message is %q, want %q in it", got, want)
			}
			p.push(linkState("connecting"))
			p.wantVisible(failed, false)
		})
	}
}

func TestConnectionStrip(t *testing.T) {
	page := openShell(t, "/")
	const (
		solid = "[data-part=line][data-solid=true]"
		badge = "[data-part=lan]"
	)

	page.atEachSize(t, "Connected", "/", func(p *feedPage, wide bool) {
		p.waitingHost("4821")
		p.wantVisible(solid, false)
		p.wantText(link, "Aguardando o outro dispositivo…")
		p.push(connectedTo("Galaxy \u202ede Ana\u0007", true))
		p.wantScreen("transfer")
		p.wantHeadingFocused()
		p.wantVisible(solid, true)
		p.wantText(peer, "Galaxy de Ana")
		p.wantText(link, "Conectado")
		p.wantText(badge, text.LabelLAN)
		p.wantText("#leave", "Sair da sessão")
		if got := enginetest.Eval[string](p.t, p.Page, `document.querySelector("[data-part=ownName]").textContent`); got != "Celular Android" {
			p.t.Errorf("this device is %q", got)
		}
		p.push(event{"type": "settings", "autoDownload": false, "name": "Ana"})
		if got := enginetest.Eval[string](p.t, p.Page, `document.querySelector("[data-part=ownName]").textContent`); got != "Ana" {
			p.t.Errorf("this device is %q after its name was set", got)
		}
	})

	page.atEachSize(t, "Different networks", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.push(guest4821, connectedTo("Galaxy de Ana", false))
		p.wantVisible(solid, true)
		p.wantVisible(badge, false)
	})

	page.atEachSize(t, "Short loss", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.push(guest4821, connectedTo("Galaxy de Ana", true))
		p.wantVisible("#reconnecting", false)
		for _, state := range []event{linkState("reconnecting"), linkState("connecting")} {
			p.push(state)
			p.wantScreen("transfer")
			p.wantText("#reconnecting", "Conexão perdida. Reconectando… Se um download foi interrompido, baixe de novo quando a conexão voltar.")
			p.wantText(link, "Reconectando…")
			p.wantText(peer, "Galaxy de Ana")
			p.wantVisible(solid, false)
			p.wantVisible(badge, false)
		}
		p.push(connectedTo("Galaxy de Ana", true))
		p.wantVisible("#reconnecting", false)
		p.wantVisible(solid, true)
		p.wantToasts()
	})
}

// Covers "Reconnecting" for a native engine, whose transfers continue.
func TestDesktopReconnecting(t *testing.T) {
	d := openDesktop(t, "")
	d.loadConnected(linuxInfo(nil), offer("r1", "a.zip", 10), received("r1", "receiving"))
	d.tell(linkState("reconnecting"), received("r1", "interrupted"))
	d.wantText("#reconnecting", "Conexão perdida. Reconectando… Tudo continua de onde parou.")
	d.wantText(row("received", 1)+" [data-part=word]", "· esperando quem envia voltar")
	d.wantVisible(row("received", 1)+" [data-part=note]", false)
	d.tell(connectedTo("Galaxy de Ana", false))
	d.wantVisible("#reconnecting", false)
	d.wantToasts()
}
