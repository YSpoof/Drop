package pagetest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/build"
	"drop/internal/signaling"
	"drop/internal/text"
	"drop/internal/web"
	"drop/internal/web/enginetest"
)

// stubAddressService answers the engine's question for the public address in the
// page itself, so that no test needs the internet.
func stubAddressService(t *testing.T, p *enginetest.Page) {
	t.Helper()
	_, err := chromedp.Call(p.Context(), page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
		Source: `{
			const send = globalThis.fetch;
			globalThis.fetch = async (address, ...rest) =>
				String(address).startsWith("https://api.ipify.org") ? new Response("203.0.113.7") : send(address, ...rest);
		}`,
	})
	if err != nil {
		t.Fatal(err)
	}
}

// serveApp serves the web app with its real entry and the signaling server, which
// says that it is of the build version.
func serveApp(t *testing.T, version string) string {
	t.Helper()
	return serveSite(t, web.Config{}, version)
}

// serveSite is serveApp with another configuration.
func serveSite(t *testing.T, cfg web.Config, version string) string {
	t.Helper()
	// It answers nobody, so the test needs no internet.
	server := signaling.NewServer(signaling.NewHub(signaling.HubConfig{
		Version:    version,
		ICEServers: []signaling.ICEServer{{URLs: []string{"stun:127.0.0.1:9"}}},
	}), signaling.ServerOptions{})
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.Run(ctx)
	}()
	mux := http.NewServeMux()
	mux.Handle("GET /ws", server)
	mux.Handle("/", web.New(cfg))
	served := httptest.NewServer(web.Headers(cfg, mux))
	t.Cleanup(func() {
		stop()
		<-done
		served.CloseClientConnections() // Chrome keeps some open
		served.Close()
	})
	return served.URL
}

// Covers "From home to transfer" of "One page", "First connection" of "Default
// name of the device", "Link from the other device" and "Host reloads", with
// two pages of the web app and their real engines.
func TestTwoPages(t *testing.T) {
	origin := serveApp(t, build.Version)
	// Another site has a storage of its own, so it counts as another device.
	guestOrigin := strings.Replace(origin, "127.0.0.1", "localhost", 1)
	chrome := enginetest.NewProfile(t).Start(t)
	open := func(prepare func(p *enginetest.Page), address string) *enginetest.Page {
		p := chrome.Open(t, "about:blank")
		stubAddressService(t, p)
		prepare(p)
		run(t, p, chromedp.Navigate(address))
		p.Wait(t, started)
		return p
	}
	const (
		connected = `document.querySelector("[data-part=line]").dataset.solid === "true"`
		peerText  = `document.querySelector("[data-part=peerName]").textContent`
		code      = `document.querySelector("[data-part=code]")?.textContent ?? ""`
	)

	host := open(func(*enginetest.Page) {}, origin+"/")
	enginetest.Eval[any](t, host, `{
		window.sameDocument = true;
		window.unfinished = 0;
		addEventListener("drop:counts", ({detail}) => { unfinished = detail.Unfinished; });
	}`)
	host.Wait(t, `document.querySelector("#host:enabled")`)
	enginetest.Eval[any](t, host, `document.getElementById("host").click()`)
	host.Wait(t, code)
	hosted := enginetest.Eval[string](t, host, code)

	guest := open(func(p *enginetest.Page) { emulatePhone(t, p) }, guestOrigin+"/?c="+hosted)
	guest.Wait(t, connected)
	host.Wait(t, connected)
	if got := enginetest.Eval[string](t, host, peerText); got != "Celular Android" {
		t.Errorf("the host shows %q", got)
	}
	if got := enginetest.Eval[string](t, guest, peerText); got != text.NewShellTexts().Devices["linux"] {
		t.Errorf("the guest shows %q", got)
	}
	if got := enginetest.Eval[string](t, guest, `location.pathname + location.search`); got != "/" {
		t.Errorf("the address of the guest is %q", got)
	}

	// Both exchange a file.
	give := func(p *enginetest.Page, name string) {
		enginetest.Eval[any](t, p, `{
			const input = document.querySelector("[data-pick=files]");
			const chosen = new DataTransfer();
			chosen.items.add(new File(["content of `+name+`"], "`+name+`"));
			input.files = chosen.files;
			input.dispatchEvent(new Event("change"));
		}`)
	}
	take := func(p *enginetest.Page, name string) {
		p.Wait(t, `document.querySelector("`+receivedTray+` li [data-action=download]:not([hidden])")`)
		enginetest.Eval[any](t, p, `document.querySelector("`+receivedTray+` li [data-action=download]").click()`)
		if got := chrome.Download(t); got.Name != name {
			t.Errorf("saved %q, want %q", got.Name, name)
		}
	}
	give(host, "host.txt")
	take(guest, "host.txt")
	give(guest, "guest.txt")
	take(host, "guest.txt")
	if !enginetest.Eval[bool](t, host, `window.sameDocument === true && performance.getEntriesByType("navigation").length === 1`) {
		t.Error("the host loaded another document")
	}

	host.Wait(t, "unfinished === 0") // Or the browser asks before it loads the page again.
	host.Reload(t)                   // It hosts the same code again, or the guest would not come back.
	host.Wait(t, started)
	host.Wait(t, connected)
	guest.Wait(t, connected)

	// A dialog that is still open when the session ends adds nothing.
	enginetest.Eval[any](t, guest, `document.getElementById("leave").click()`)
	guest.Wait(t, `document.getElementById("home").checkVisibility() && document.querySelector("#host:enabled")`)
	give(guest, "late.txt")
	enginetest.Eval[any](t, guest, `document.getElementById("host").click()`)
	guest.Wait(t, code)
	give(guest, "next.txt")
	guest.Wait(t, `document.querySelector("`+ownTray+`").textContent.includes("next.txt")`)
	if enginetest.Eval[bool](t, guest, `document.querySelector("`+ownTray+`").textContent.includes("late.txt")`) {
		t.Error("a file was added on the home screen")
	}
}

// emulatePhone makes the browser say that it is an Android phone.
func emulatePhone(t *testing.T, p *enginetest.Page) {
	t.Helper()
	_, err := chromedp.Call(p.Context(), emulation.SetUserAgentOverride, emulation.SetUserAgentOverrideParams{
		UserAgent: "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Mobile Safari/537.36",
	})
	if err != nil {
		t.Fatal(err)
	}
}
