package pagetest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

// asUserAgent makes the browser say that it is another one, from the next load on.
func (p *feedPage) asUserAgent(userAgent string) {
	p.t.Helper()
	_, err := chromedp.Call(p.Context(), emulation.SetUserAgentOverride, emulation.SetUserAgentOverrideParams{UserAgent: userAgent})
	if err != nil {
		p.t.Fatal(err)
	}
}

const (
	androidPhone = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Mobile Safari/537.36"
	iPhoneSafari = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1"
	iPhoneInApp  = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 Instagram 380.0.0"
	keepOpenHint = "info: Deixe esta tela aberta até terminar. O celular pode parar o Drop em segundo plano."
)

func TestHintOnPhones(t *testing.T) {
	page := openShell(t, "/")
	page.permit("notifications", browser.PermissionSettingDenied)

	page.atEachSize(t, "Computer", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a.txt", 10), received("r1", "receiving"))
		p.wantToasts()
	})

	page.asUserAgent(androidPhone)
	page.atEachSize(t, "First transfer on a phone", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a.txt", 10), offer("r2", "b.txt", 10), received("r1", "pulled"))
		p.wantToasts()
		p.push(received("r1", "receiving"))
		p.wantToasts(keepOpenHint)

		// The focus keeps a message.
		p.do(`document.querySelector("#toasts button").focus()`)
		p.pass(10_000)
		p.wantToasts(keepOpenHint)
		p.press("\r")
		p.wantToasts()

		p.push(received("r1", "done"), received("r2", "receiving"), received("r2", "done"))
		p.wantToasts()

		// The next session says it again.
		p.push(ended("lost", nil), guest4821, connectedTo("Galaxy de Ana", false), offer("r3", "c.txt", 10), received("r3", "receiving"))
		p.wantToasts(keepOpenHint)
	})
}

// setActive makes the page report that its window is the active one, or that it
// is not: nothing else takes the focus from the window of a headless browser.
func (p *feedPage) setActive(isActive bool) {
	p.t.Helper()
	p.do(fmt.Sprintf(`document.hasFocus = () => %t`, isActive))
}

// Covers "Finish notification" and "Notification content": what the host of the
// page is asked to show.
func TestFinishNotification(t *testing.T) {
	page := openShell(t, "/")
	page.permit("notifications", browser.PermissionSettingGranted)
	ends := func(received, delivered, failed int) event {
		return event{"type": "transfersEnded", "received": received, "delivered": delivered, "failed": failed}
	}
	hide := func(p *feedPage) {
		p.do(`Object.defineProperty(document, "hidden", {value: true, configurable: true})`)
	}
	at := func(scenario string, isOn bool, run func(p *feedPage)) {
		page.atEachSize(t, scenario, "/", func(p *feedPage, wide bool) {
			p.do(fmt.Sprintf(`feed.store.save({notify: %t})`, isOn))
			p.connectedGuest(offer("r1", "segredo.pdf", 10), received("r1", "receiving"))
			run(p)
		})
	}

	at("Large download in the background", true, func(p *feedPage) {
		hide(p)
		p.push(ends(12, 0, 0))
		p.wantFeedCalls("notify As transferências terminaram|12 arquivos recebidos.")
	})
	at("All numbers", true, func(p *feedPage) {
		hide(p)
		p.push(ends(1, 2, 1))
		calls := enginetest.Eval[string](p.t, p.Page, "feed.takeCalls().join()")
		if want := "notify As transferências terminaram|1 arquivo recebido. 2 arquivos entregues. 1 arquivo falhou."; calls != want {
			p.t.Errorf("the host was asked for %q, want %q", calls, want)
		}
		for _, secret := range []string{"segredo", "Ana", "4821"} {
			if strings.Contains(calls, secret) {
				p.t.Errorf("the notification names %s", secret)
			}
		}
	})
	at("Three zeros", true, func(p *feedPage) {
		hide(p)
		p.push(ends(0, 0, 0))
		p.wantFeedCalls()
	})
	at("Page visible", true, func(p *feedPage) {
		p.push(ends(12, 0, 0))
		p.wantFeedCalls()
	})
	// Only the window of the desktop app asks whether it is the active one.
	at("Page visible but not active", true, func(p *feedPage) {
		p.setActive(false)
		p.push(ends(12, 0, 0))
		p.wantFeedCalls()
	})
	at("Setting off", false, func(p *feedPage) {
		hide(p)
		p.push(ends(12, 0, 0))
		p.wantFeedCalls()
	})
	at("Connection lost", true, func(p *feedPage) {
		hide(p)
		p.push(linkState("reconnecting"), received("r1", "interrupted"))
		p.pass(20_000)
		p.wantFeedCalls()
		// The feed waits until the session is over.
		p.push(because(received("r1", "failed"), "sessionEnded"), ended("lost", nil), ends(0, 0, 1))
		p.wantFeedCalls("notify As transferências terminaram|1 arquivo falhou.")
	})
}

// Covers "Turn on" of "Developer mode", and that the console gets neither a text
// nor the code.
func TestDeveloperMode(t *testing.T) {
	page := openShell(t, "/")
	const sign = "[data-part=developer]"
	record := `window.logged = []; console.log = (...values) => logged.push(values.map((value) => JSON.stringify(value)).join(" "))`
	logged := func(p *feedPage) string {
		p.t.Helper()
		return enginetest.Eval[string](p.t, p.Page, `logged.splice(0).join("\n")`)
	}

	page.atEachSize(t, "Turn on", "/", func(p *feedPage, wide bool) {
		p.do(record)
		p.attach()
		tap := func(count, pause int) {
			for range count {
				p.click("#logo")
				p.pass(pause)
			}
		}
		tap(5, 600) // Too slow.
		p.pass(3000)
		p.wantVisible(sign, false)
		tap(4, 100)
		p.wantToasts()
		if got := logged(p); got != "" {
			p.t.Errorf("the console got %s", got)
		}
		tap(3, 100) // The last ones belong to the same burst.
		p.wantVisible(sign, true)
		p.wantToasts("info: Modo de desenvolvedor ativado")

		p.click(hostButton)
		p.push(hostSession, codeIs("4821"), connectedTo("Galaxy de Ana", false))
		p.push(offerText("t1", "segredo")...)
		p.do(`dispatchEvent(new CustomEvent("drop:sendText", {detail: "segredo"}))`)
		got := logged(p)
		for _, want := range []string{`"drop command" {"type":"host"}`, `"code":"hidden"`, "offerReceived", "addText"} {
			if !strings.Contains(got, want) {
				p.t.Errorf("the console has no %s: %s", want, got)
			}
		}
		for _, secret := range []string{"4821", "segredo"} {
			if strings.Contains(got, secret) {
				p.t.Errorf("the console holds %q: %s", secret, got)
			}
		}

		p.visit("/")
		p.Wait(p.t, started)
		p.do(record)
		p.attach()
		p.wantVisible(sign, true)
		if got := logged(p); !strings.Contains(got, "resetEnd") {
			p.t.Errorf("after a reload the console got %s", got)
		}
		p.click("#logo")
		p.wantVisible(sign, false)
		p.wantToasts("info: Modo de desenvolvedor desativado")
		logged(p)
		p.click(hostButton)
		if got := logged(p); got != "" {
			p.t.Errorf("the console got %s", got)
		}
	})
}
