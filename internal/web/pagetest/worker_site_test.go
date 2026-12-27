package pagetest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/serviceworker"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"drop/internal/web"
	"drop/internal/web/assets"
	"drop/internal/web/enginetest"
)

const (
	ownWorker     = "/_templstack/serviceWorker.js"
	v1Worker      = "/service-worker.js"
	workerBuild   = "/_templstack/serviceWorkerBuild.js"
	nextBuildName = "nextBuild"
	eventTimeout  = 20 * time.Second
)

// request is a request to the server, such as "GET /".
type request struct {
	line string
	at   time.Time
}

// deployment is one address whose server can be replaced, in one browser.
type deployment struct {
	URL     string
	browser *enginetest.Browser

	mu           sync.Mutex
	handler      http.Handler
	requests     []request
	workerErrors []string
}

// deploy serves handler at a new address and starts a browser. An uncaught
// error of a service worker fails the test.
func deploy(t *testing.T, handler http.Handler) *deployment {
	t.Helper()
	profile := enginetest.NewProfile(t)
	d := &deployment{handler: handler}
	server := httptest.NewServer(d)
	d.URL = server.URL
	t.Cleanup(func() {
		server.CloseClientConnections() // Chrome keeps some open
		server.Close()
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, message := range d.workerErrors {
			t.Errorf("service worker: %s", message)
		}
	})
	d.browser = profile.Start(t) // closed before the server
	return d
}

func (d *deployment) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.requests = append(d.requests, request{r.Method + " " + r.URL.Path, time.Now()})
	handler := d.handler
	d.mu.Unlock()
	handler.ServeHTTP(w, r)
}

func (d *deployment) replace(handler http.Handler) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.handler = handler
}

// asked returns how often the server got a request, such as "GET /".
func (d *deployment) asked(line string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	count := 0
	for _, got := range d.requests {
		if got.line == line {
			count++
		}
	}
	return count
}

// last returns when the server got the latest request of this kind.
func (d *deployment) last(line string) time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, got := range slices.Backward(d.requests) {
		if got.line == line {
			return got.at
		}
	}
	return time.Time{}
}

// tab is a tab with the documents and files that it loaded.
type tab struct {
	*enginetest.Page
	site *deployment

	mu        sync.Mutex
	documents []string // addresses of the documents, in order
	files     []*network.Response
}

// tab opens an empty tab.
func (d *deployment) tab(t *testing.T) *tab {
	t.Helper()
	p := &tab{Page: d.browser.Open(t, "about:blank"), site: d}
	err := chromedp.Listen(p.Context(), func(ev any) {
		switch ev := ev.(type) {
		case *page.EventFrameNavigated:
			if ev.Frame.ParentID == "" {
				p.mu.Lock()
				defer p.mu.Unlock()
				p.documents = append(p.documents, ev.Frame.URL)
			}
		case *network.EventResponseReceived:
			p.mu.Lock()
			defer p.mu.Unlock()
			p.files = append(p.files, ev.Response)
		case *serviceworker.EventWorkerErrorReported:
			d.mu.Lock()
			defer d.mu.Unlock()
			d.workerErrors = append(d.workerErrors, ev.ErrorMessage.ErrorMessage)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	call(t, p, serviceworker.Enable, cdp.Empty{})
	// The harness pauses each new worker and releases it when Chrome reports it.
	// Chrome does not report a service worker that it starts again while it stops:
	// that one would stay paused, and every page of the site would wait for it.
	call(t, p, target.SetAutoAttach, target.SetAutoAttachParams{AutoAttach: true, Flatten: new(true)})
	return p
}

func call[P, R any](t *testing.T, p *tab, command cdp.Command[P, R], params P) R {
	t.Helper()
	ctx, cancel := context.WithTimeout(p.Context(), p.Timeout)
	defer cancel()
	result, err := chromedp.Call(ctx, command, params)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// visit goes to an address of the site and does not wait until it has loaded.
func (p *tab) visit(t *testing.T, address string) {
	t.Helper()
	p.mu.Lock()
	p.documents, p.files = nil, nil
	p.mu.Unlock()
	if result := call(t, p, page.Navigate, page.NavigateParams{URL: p.site.URL + address}); result.ErrorText != "" {
		t.Fatalf("%s: %s", address, result.ErrorText)
	}
}

// until waits for a condition that may become true only in a later document of
// the tab, and returns how long it took.
func (p *tab) until(t *testing.T, condition string) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < eventTimeout {
		ctx, cancel := context.WithTimeout(p.Context(), time.Second)
		// An error means that the document is being replaced.
		met, err := chromedp.Run(ctx, chromedp.Evaluate[bool]("(async () => !!("+condition+"))()", chromedp.EvalAwaitPromise))
		cancel()
		if err == nil && met {
			return time.Since(start)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("waited %v for %s, documents %q", eventTimeout, condition, p.loaded())
	return 0
}

// loaded returns the documents since the last visit, without the origin.
func (p *tab) loaded() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var addresses []string
	for _, address := range p.documents {
		addresses = append(addresses, strings.TrimPrefix(address, p.site.URL))
	}
	return addresses
}

// answers returns the answers since the last visit by their path.
func (p *tab) answers() map[string]*network.Response {
	p.mu.Lock()
	defer p.mu.Unlock()
	byPath := map[string]*network.Response{}
	for _, file := range p.files {
		address, _, _ := strings.Cut(strings.TrimPrefix(file.URL, p.site.URL), "?")
		byPath[address] = file
	}
	return byPath
}

// open visits an address and waits until the page of v2 has started and its own
// worker controls it.
func (p *tab) open(t *testing.T, address string) {
	t.Helper()
	p.visit(t, address)
	p.until(t, started)
	p.until(t, controlledBy(ownWorker))
}

func controlledBy(worker string) string {
	return `navigator.serviceWorker.controller?.state === "activated" && navigator.serviceWorker.controller.scriptURL === location.origin + "` + worker + `"`
}

// app is the web app as cmd/server serves it, but idle.
func app() http.Handler {
	cfg := web.Config{ServiceWorker: true, Manifest: true}
	return web.Headers(cfg, idle(web.New(cfg)))
}

// idle replaces the entry of the web app by one that only says that it has
// started. The interface would take the shared files and join the code of an
// address before a test looks.
func idle(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != assets.Static.URL("ui/web.js") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/javascript")
		w.Write([]byte(`document.documentElement.dataset.drop = "started";`))
	})
}

// stores returns the names of the stores of the browser.
func stores(t *testing.T, p *tab) []string {
	t.Helper()
	names := enginetest.Eval[[]string](t, p.Page, `caches.keys()`)
	slices.Sort(names)
	return names
}

// buildOf returns the version that the worker of h gives to its store.
func buildOf(t *testing.T, h http.Handler) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, workerBuild, nil))
	found := regexp.MustCompile(`version = "([^"]+)"`).FindStringSubmatch(w.Body.String())
	if found == nil {
		t.Fatalf("no version in %s: %d %s", workerBuild, w.Code, w.Body)
	}
	return found[1]
}

// filesPath is the directory of the files of this build, without a slash at the
// end.
var filesPath = path.Dir(path.Dir(assets.Static.URL("ui/web.js")))

const nextFilesPath = "/static/" + nextBuildName

// nextBuild answers like h after a deployment of a changed program: the build
// and the directory of its files have other names, and the old names are gone.
func nextBuild(t *testing.T, h http.Handler) http.Handler {
	t.Helper()
	renamed := strings.NewReplacer(filesPath, nextFilesPath, buildOf(t, h), nextBuildName)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, filesPath) {
			http.NotFound(w, r)
			return
		}
		r = r.Clone(r.Context())
		r.URL.Path = strings.Replace(r.URL.Path, nextFilesPath, filesPath, 1)
		for _, name := range []string{"Accept-Encoding", "If-None-Match", "Range"} {
			r.Header.Del(name)
		}
		answer := httptest.NewRecorder()
		h.ServeHTTP(answer, r)
		for name, values := range answer.Header() {
			for _, value := range values {
				w.Header().Add(name, renamed.Replace(value))
			}
		}
		w.Header().Del("Content-Length")
		w.Header().Del("Etag")
		w.WriteHeader(answer.Code)
		renamed.WriteString(w, answer.Body.String())
	})
}
