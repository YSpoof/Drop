package pagetest

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"

	"drop/internal/web"
	"drop/internal/web/assets"
	"drop/internal/web/enginetest"
)

const (
	hasFont = `Array.from(document.styleSheets).some((sheet) => {
		try { return sheet.href.endsWith("/font.css") && sheet.cssRules.length > 0; } catch { return false; }
	})`
	hasMark = `sessionStorage.getItem("reloadedForStyles") !== null`
)

// cutStyles is a site where a stylesheet of the next documents fails. It cuts
// each request of such a document, because browsers repeat one by themselves.
type cutStyles struct {
	next      http.Handler
	left      atomic.Int64 // documents
	isCut     atomic.Bool
	documents atomic.Int64
	delay     time.Duration // of the stylesheet
}

func (c *cutStyles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch path.Base(r.URL.Path) {
	case "/":
		c.documents.Add(1)
		c.isCut.Store(c.left.Add(-1) >= 0)
	case "font.css":
		time.Sleep(c.delay)
		if c.isCut.Load() {
			panic(http.ErrAbortHandler)
		}
	}
	c.next.ServeHTTP(w, r)
}

// styledSite is the web app with its real entry, which app replaces. It has no
// worker, which would keep the stylesheets.
func styledSite(failures int64) *cutStyles {
	cfg := web.Config{Manifest: true}
	c := &cutStyles{next: web.Headers(cfg, web.New(cfg))}
	c.left.Store(failures)
	return c
}

const always = 1 << 30

// styledTab is a tab that asks the site for each file again.
func styledTab(t *testing.T, site http.Handler) *tab {
	t.Helper()
	p := deploy(t, site).tab(t)
	call(t, p, network.SetCacheDisabled, network.SetCacheDisabledParams{CacheDisabled: true})
	return p
}

// wantStarts visits the page and compares what the tab loaded, also some time
// after the start, and whether the page has the stylesheet and the mark.
func wantStarts(t *testing.T, p *tab, documents int, styled, marked bool) {
	t.Helper()
	p.visit(t, "/?c=4821")
	p.until(t, started)
	time.Sleep(5 * time.Second)
	if got := p.loaded(); !slices.Equal(got, slices.Repeat([]string{"/?c=4821"}, documents)) {
		t.Errorf("documents %q, want %d", got, documents)
	}
	if !enginetest.Eval[bool](t, p.Page, started) {
		t.Error("the page has not started")
	}
	if got := enginetest.Eval[bool](t, p.Page, hasFont); got != styled {
		t.Errorf("has the stylesheet: %t, want %t", got, styled)
	}
	if got := enginetest.Eval[bool](t, p.Page, hasMark); got != marked {
		t.Errorf("has the mark: %t, want %t", got, marked)
	}
	for _, problem := range p.site.browser.Problems() {
		// The interface asks for the signaling server, which is not here.
		if !strings.Contains(problem, "font.css") && !strings.Contains(problem, "/ws") {
			t.Error(problem)
		}
	}
}

// Covers "Stylesheet that did not arrive": each failure gets its one reload.
func TestStylesheetThatFailsOnce(t *testing.T) {
	site := styledSite(1)
	p := styledTab(t, site)
	wantStarts(t, p, 2, true, false)
	wantStarts(t, p, 1, true, false)
	site.left.Store(1)
	wantStarts(t, p, 2, true, false)
}

func TestStylesheetThatAlwaysFails(t *testing.T) {
	site := styledSite(always)
	p := styledTab(t, site)
	wantStarts(t, p, 2, false, true)
	wantStarts(t, p, 1, false, true)
	site.left.Store(0)
	wantStarts(t, p, 1, true, false)
}

// WebKit runs module scripts while stylesheets are still on their way, as each
// browser does with async ones.
func TestStylesheetAfterTheEntry(t *testing.T) {
	for name, failures := range map[string]int64{"arrives": 0, "fails once": 1} {
		t.Run(name, func(t *testing.T) {
			site := styledSite(failures)
			site.delay = 2 * time.Second
			styled := site.next
			site.next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/" {
					styled.ServeHTTP(w, r)
					return
				}
				r.Header.Del("Accept-Encoding")
				answer := httptest.NewRecorder()
				styled.ServeHTTP(answer, r)
				entry := `src="` + assets.Static.URL("ui/web.js") + `"`
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Write([]byte(strings.Replace(answer.Body.String(), entry, "async "+entry, 1)))
			})
			wantStarts(t, styledTab(t, site), int(failures)+1, true, false)
		})
	}
}

func TestStylesheetFailsWithoutStorage(t *testing.T) {
	p := styledTab(t, styledSite(always))
	call(t, p, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: `
		Object.defineProperty(window, "sessionStorage", {get() { throw new DOMException("refused", "SecurityError"); }});`})
	p.visit(t, "/")
	p.until(t, started)
	time.Sleep(5 * time.Second)
	if got := p.loaded(); !slices.Equal(got, []string{"/"}) {
		t.Errorf("documents %q, want one", got)
	}
	p.site.browser.Problems() // the failed request
}

func TestStylesheetThatFailsOnceInFirefox(t *testing.T) {
	binary := os.Getenv("DROP_FIREFOX")
	if binary == "" {
		t.Skip("set DROP_FIREFOX to a Firefox binary to use the page with it")
	}
	site := newLiveSiteOf(t, web.Config{Manifest: true})
	cut := &cutStyles{next: site.pages}
	cut.left.Store(always)
	site.pages = cut
	p := openFirefox(t, binary, site, int(widths[1]),
		`user_pref("browser.cache.disk.enable", false);`, `user_pref("browser.cache.memory.enable", false);`)
	p.Open(t, site.url)
	p.waitFor("a started page without styles", started+` && !(`+hasFont+`) && `+hasMark)
	time.Sleep(5 * time.Second)
	if got := cut.documents.Load(); got != 2 {
		t.Errorf("%d documents while the stylesheet always fails, want 2", got)
	}

	cut.left.Store(0)
	p.open("/")
	p.waitFor("no mark", `!(`+hasMark+`)`)
	before := cut.documents.Load()
	cut.left.Store(1)
	p.Open(t, site.url)
	p.waitFor("a started page with styles", started+` && `+hasFont+` && !(`+hasMark+`)`)
	if got := cut.documents.Load() - before; got != 2 {
		t.Errorf("%d documents after one failure, want 2", got)
	}
}
