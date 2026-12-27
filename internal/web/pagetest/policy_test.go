package pagetest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"drop/internal/signaling"
	"drop/internal/web"
	"drop/internal/web/assets"
	"drop/internal/web/enginetest"
)

// site is the web app in a browser, with the messages of its console.
type site struct {
	browser *enginetest.Browser
	page    *enginetest.Page

	mu       sync.Mutex
	messages []string
}

func (s *site) console() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.messages)
}

// openSite serves the web app and the signaling server behind the security
// headers, as cmd/server does, and opens the page.
func openSite(t *testing.T) *site {
	t.Helper()
	browser := enginetest.NewProfile(t).Start(t)
	s := &site{browser: browser, page: browser.Open(t, "about:blank")}

	server := signaling.NewServer(signaling.NewHub(signaling.HubConfig{}), signaling.ServerOptions{})
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.Run(ctx)
	}()
	cfg := web.Config{ServiceWorker: true, Manifest: true}
	mux := http.NewServeMux()
	mux.Handle("GET /ws", server)
	mux.HandleFunc("GET /testWorker.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Write([]byte(`postMessage("started");`))
	})
	mux.Handle("/", web.New(cfg))
	served := httptest.NewServer(web.Headers(cfg, mux))
	t.Cleanup(func() {
		stop()
		<-done
		served.CloseClientConnections() // Chrome keeps some open
		served.Close()
	})

	err := chromedp.Listen(s.page.Context(), func(ev any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch ev := ev.(type) {
		case *runtime.EventConsoleAPICalled:
			for _, arg := range ev.Args {
				s.messages = append(s.messages, string(arg.Value)+arg.Description)
			}
		case *log.EventEntryAdded:
			// ui/install.js keeps the offer to install, which Chrome remarks.
			if !strings.HasPrefix(ev.Entry.Text, "Banner not shown:") {
				s.messages = append(s.messages, ev.Entry.Text)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	stubAddressService(t, s.page)
	run(t, s.page, chromedp.Navigate(served.URL+"/?c=4821"))
	s.page.Wait(t, `document.documentElement.dataset.drop === "started"`)
	enginetest.Eval[any](t, s.page, `{
		window.violations = [];
		document.addEventListener("securitypolicyviolation", (event) => violations.push(event.effectiveDirective));
	}`)
	return s
}

// Covers "Normal use" for each kind of thing that the page loads. The harness
// fails the test when a request fails.
func TestPolicyAllowsThePage(t *testing.T) {
	s := openSite(t)
	for name, check := range map[string]string{
		"style": `getComputedStyle(document.querySelector("header")).display === "flex"`,
		"font":  `document.fonts.load("700 16px 'Open Sans'").then((faces) => faces.length === 1)`,
		"QR code": `(async () => {
			const image = new Image();
			image.src = "/qr?c=4821";
			await image.decode();
			return image.naturalWidth > 0;
		})()`,
		"WebSocket": `(async () => {
			const {promise, resolve} = Promise.withResolvers();
			const socket = new WebSocket("ws://" + location.host + "/ws");
			socket.onopen = () => resolve(true);
			socket.onerror = () => resolve(false);
			const opened = await promise;
			socket.close();
			return opened;
		})()`,
		"worker": `(async () => {
			const {promise, resolve} = Promise.withResolvers();
			const worker = new Worker("/testWorker.js", {type: "module"});
			worker.onmessage = () => resolve(true);
			worker.onerror = () => resolve(false);
			const started = await promise;
			worker.terminate();
			return started;
		})()`,
	} {
		if !enginetest.Eval[bool](t, s.page, check) {
			t.Errorf("%s: blocked", name)
		}
	}

	enginetest.Eval[any](t, s.page, `{
		const link = document.createElement("a");
		link.href = URL.createObjectURL(new Blob(["saved"]));
		link.download = "a.txt";
		link.click();
	}`)
	if download := s.browser.Download(t); download.Name != "a.txt" {
		t.Errorf("saved as %q", download.Name)
	}

	// The service worker answers the frame that js/download.js adds.
	mode := enginetest.Eval[string](t, s.page, `(async () => {
		const {createDownloads} = await import("`+assets.Static.URL("js/download.js")+`");
		const downloads = createDownloads();
		const sink = await downloads.open({name: "b.txt", size: 8});
		await sink.write(new TextEncoder().encode("streamed"));
		await sink.end();
		return downloads.mode;
	})()`)
	download := s.browser.Download(t)
	content, err := os.ReadFile(download.Path)
	if mode != "stream" || download.Name != "b.txt" || string(content) != "streamed" {
		t.Errorf("mode %s: %q with %q, %v", mode, download.Name, content, err)
	}

	manifest, err := chromedp.Call(s.page.Context(), page.GetAppManifest, page.GetAppManifestParams{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(manifest.URL, "/manifest.json") || manifest.Data == "" || len(manifest.Errors) > 0 {
		t.Errorf("manifest %q with errors %v", manifest.URL, manifest.Errors)
	}

	if got := enginetest.Eval[[]string](t, s.page, `violations`); len(got) > 0 {
		t.Errorf("violations: %q", got)
	}
	if got := s.console(); len(got) > 0 {
		t.Errorf("console: %q", got)
	}
}

// Covers "Injected script", with an inline style and eval beside it.
func TestPolicyRefusesInjectedMarkup(t *testing.T) {
	s := openSite(t)
	enginetest.Eval[any](t, s.page, `{
		window.ran = [];
		const script = document.createElement("script");
		script.textContent = "ran.push('script')";
		document.body.append(script);
		const box = document.createElement("div");
		box.innerHTML = '<button onclick="ran.push(\'attribute\')"></button><p style="color: red">a</p>';
		document.body.append(box);
		box.firstElementChild.click();
		setTimeout("ran.push('eval')", 0);
	}`)
	s.page.Wait(t, `violations.length >= 4`)
	got := enginetest.Eval[[]string](t, s.page, `violations.toSorted()`)
	if want := []string{"script-src", "script-src-attr", "script-src-elem", "style-src-attr"}; !slices.Equal(got, want) {
		t.Errorf("violations %q, want %q", got, want)
	}
	if ran := enginetest.Eval[[]string](t, s.page, `ran`); len(ran) > 0 {
		t.Errorf("the page ran %q", ran)
	}
}

// Covers "Security headers" against another origin, in both directions: the page
// loads no script and no frame from it and sends it no form, and it cannot show
// the page in a frame.
func TestPolicyRefusesAnotherOrigin(t *testing.T) {
	s := openSite(t)
	var asked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/framing" {
			asked.Add(1)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!doctype html><link rel="icon" href="data:,"><iframe src="%s"></iframe>`, r.URL.Query().Get("page"))
	}))
	t.Cleanup(other.Close)

	enginetest.Eval[any](t, s.page, `{
		const add = (name, fields) => {
			const element = Object.assign(document.createElement(name), fields);
			document.body.append(element);
			return element;
		};
		add("script", {src: "`+other.URL+`/script.js"});
		add("iframe", {src: "`+other.URL+`/frame"});
		add("form", {action: "`+other.URL+`/form", method: "POST"}).submit();
	}`)
	s.page.Wait(t, `violations.length >= 3`)
	got := enginetest.Eval[[]string](t, s.page, `violations.toSorted()`)
	if want := []string{"form-action", "frame-src", "script-src-elem"}; !slices.Equal(got, want) {
		t.Errorf("violations %q, want %q", got, want)
	}
	if !enginetest.Eval[bool](t, s.page, `document.getElementById("trays") !== null`) {
		t.Error("the form left the page")
	}
	if n := asked.Load(); n > 0 {
		t.Errorf("the other origin got %d requests", n)
	}
	s.browser.Problems() // the refused script and frame

	page := enginetest.Eval[string](t, s.page, `location.origin`)
	s.browser.Open(t, other.URL+"/framing?page="+url.QueryEscape(page))
	problems := strings.Join(s.browser.Problems(), "\n")
	if !strings.Contains(problems, "ERR_BLOCKED_BY_RESPONSE") {
		t.Errorf("another origin shows the page in a frame: %q", problems)
	}
}
