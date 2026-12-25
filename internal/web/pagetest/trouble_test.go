package pagetest

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"

	"drop/internal/text"
	"drop/internal/web"
	"drop/internal/web/enginetest"
)

const (
	cannotRun    = "#cannotRun"
	needsScripts = "#needsScripts"
	notStarted   = "#notStarted"
)

// lacking is the feed in a browser that lacks something.
func lacking(parts ...string) []event {
	return []event{
		{"type": "reset"}, {"type": "browserInfo", "storage": "memory", "fileLimit": 512 * mib, "saveByTap": false, "missing": parts},
		{"type": "settings", "autoDownload": false, "name": ""}, {"type": "resetEnd"},
	}
}

func (p *feedPage) wantNoWayToConnect() {
	p.t.Helper()
	p.wantVisible(hostButton+":disabled", true)
	p.wantVisible(codeField+":disabled", true)
}

func TestBrowserThatLacksSomething(t *testing.T) {
	page := openShell(t, "/")

	for part, want := range map[string]string{
		"secureContext": "endereço seguro", "webRtc": "Use outro navegador", "language": "Atualize o navegador",
		"storage": "Recarregue a página", "somethingNew": "não pode usar o Drop",
	} {
		page.atEachSize(t, "Missing "+part, "/?c=4821", func(p *feedPage, wide bool) {
			p.wantVisible(cannotRun, false)
			p.do(listenAsReader)
			p.push(lacking(part)...)
			got := p.text(cannotRun)
			if !strings.HasPrefix(got, text.CannotRunTitle) || !strings.Contains(got, want) {
				p.t.Errorf("the page says %q", got)
			}
			p.wantSaid(text.CannotRunTitle, text.BrowserMissing(part))
			p.wantNoWayToConnect()
			p.wantAsked()
			p.wantFits("home")
		})
	}

	page.atEachSize(t, "Missing after a session", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.push(lacking("storage")...)
		p.wantVisible(cannotRun, true)
		p.wantNoWayToConnect()
	})

	t.Run("Small phone", func(t *testing.T) {
		p := &feedPage{page.Page, t}
		run(t, p.Page, chromedp.EmulateViewport(320, 568))
		p.visit("/")
		p.Wait(t, started)
		p.push(lacking("secureContext", "webRtc", "language", "storage")...)
		p.wantFits("home")
		p.do(`document.querySelector("#cannotRun").scrollTo(0, 10_000)`)
		if !p.is(`(() => {
			const {top, bottom} = document.getElementById("cannotRun").getBoundingClientRect();
			return top >= 0 && bottom < innerHeight;
		})()`) {
			t.Error("the end of the message cannot be read")
		}
	})
}

// Covers "Plain address in the local network" with the real entry and engine.
func TestPlainAddressInTheLocalNetwork(t *testing.T) {
	var address string
	all, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, each := range all {
		if ip, ok := each.(*net.IPNet); ok && ip.IP.To4() != nil && !ip.IP.IsLoopback() {
			address = ip.IP.String()
		}
	}
	if address == "" {
		t.Skip("this computer has no address in a local network")
	}
	chrome := enginetest.NewProfile(t).Start(t)
	listener, err := net.Listen("tcp4", net.JoinHostPort(address, "0"))
	if err != nil {
		t.Fatal(err)
	}
	served := httptest.NewUnstartedServer(web.New(web.Config{}))
	served.Listener.Close()
	served.Listener = listener
	served.Start()
	t.Cleanup(served.Close)

	p := &feedPage{chrome.Open(t, served.URL+"/"), t}
	p.Wait(t, `document.querySelector("#cannotRun").checkVisibility()`)
	if got := p.text(cannotRun); !strings.Contains(got, text.BrowserMissing("secureContext")) {
		t.Errorf("the page says %q", got)
	}
	p.wantNoWayToConnect()
}

// lateAt sets the time since the page was loaded for the message about scripts.
func (p *feedPage) lateAt(millis string) {
	p.t.Helper()
	enginetest.Eval[any](p.t, p.Page, `{
		const [animation] = document.querySelector("#notStarted").getAnimations();
		animation.pause();
		animation.currentTime = `+millis+`;
	}`)
}

func TestScriptsThatDoNotStart(t *testing.T) {
	// The entry never comes to an end, as with a server that is gone.
	mux := http.NewServeMux()
	mux.Handle("/", web.New(web.Config{Entry: "/entry.js"}))
	mux.HandleFunc("/entry.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Write([]byte("export {};"))
	})
	page := open(t, mux)
	for _, width := range widths {
		p := &feedPage{page, t}
		p.resize(width)
		p.lateAt("9900")
		if p.text(notStarted) != "" || !p.is(`document.querySelector("#notStarted").offsetHeight === 0`) {
			t.Error("the message comes too early")
		}
		p.lateAt("10_100")
		if got := p.text(notStarted); got != text.NotStartedTitle+" "+text.NotStarted {
			t.Errorf("after 10 seconds the page says %q", got)
		}
		p.wantVisible(hostButton+":disabled", true)
		p.wantVisible(codeField+":disabled", true)
		p.wantFits("home")
		p.wantVisible(needsScripts, false)
	}
	// They came late after all.
	enginetest.Eval[any](t, page, `document.documentElement.dataset.drop = "started"`)
	if got := (&feedPage{page, t}).text(notStarted); got != "" {
		t.Errorf("after the start the page says %q", got)
	}
}

func TestScriptsOff(t *testing.T) {
	chrome := enginetest.NewProfile(t).Start(t)
	p := &feedPage{chrome.Open(t, "about:blank"), t}
	served := httptest.NewServer(web.New(web.Config{}))
	t.Cleanup(served.Close)
	if _, err := chromedp.Call(p.Context(), emulation.SetScriptExecutionDisabled, emulation.SetScriptExecutionDisabledParams{Value: true}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pictures, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, width := range widths {
		p.resize(width)
		run(t, p.Page, chromedp.Navigate(served.URL+"/"))
		for _, scheme := range []string{"light", "dark"} {
			emulateScheme(t, p.Page, scheme)
			p.capture(fmt.Sprintf("scriptsOff-%s-%d", scheme, width))
		}
		if got := p.text(needsScripts); got != text.NeedsScripts {
			t.Errorf("the page says %q", got)
		}
		p.wantVisible(notStarted, false)
		p.wantNoWayToConnect()
		p.wantFits("home")
	}
	// Chrome gives up the scripts that the page announces.
	for _, problem := range chrome.Problems() {
		if !strings.HasPrefix(problem, "request failed: "+served.URL+"/_templstack/") {
			t.Error(problem)
		}
	}
}
