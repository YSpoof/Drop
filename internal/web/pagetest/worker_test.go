package pagetest

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/web"
	"drop/internal/web/assets"
	"drop/internal/web/enginetest"
)

// moduleOf returns an expression for a module of the interface.
func moduleOf(name string) string {
	return `(await import("` + assets.Static.URL("ui/"+name) + `"))`
}

// Covers the requirement "Cached files" with "Client download".
func TestWorkerKeepsTheFilesOfItsBuild(t *testing.T) {
	d := deploy(t, app())
	p := d.tab(t)
	p.open(t, "/")
	store := "dropWeb-" + buildOf(t, app())
	if got := stores(t, p); !slices.Equal(got, []string{store}) {
		t.Fatalf("stores %q, want %q", got, store)
	}
	kept := enginetest.Eval[[]string](t, p.Page, `caches.open("`+store+`").then((store) => store.keys()).then((keys) => keys.map((key) => new URL(key.url).pathname))`)
	for _, name := range []string{"ui/web.js", "ui/answer.js", "media/openSans.woff2", "media/icons.svg", "media/icon512.png"} {
		if !slices.Contains(kept, assets.Static.URL(name)) {
			t.Errorf("%s is not stored", name)
		}
	}
	for _, address := range kept {
		if address == "/" || strings.Contains(address, "/runtime.js") || strings.HasSuffix(address, ".webp") {
			t.Errorf("%s is stored", address)
		}
	}

	p.open(t, "/?c=4821")
	enginetest.Eval[any](t, p.Page, `Promise.all(["/qr?c=4821", "/manifest.json", "/health", "/downloads/drop"].map((address) => fetch(address)))`)
	d.browser.Problems() // two of them do not exist here
	fromStore := map[string]bool{}
	for address, answer := range p.answers() {
		if !answer.FromServiceWorker {
			continue
		}
		fromStore[address] = answer.ServiceWorkerResponseSource == network.ServiceWorkerResponseSourceCacheStorage && answer.CacheStorageCacheName == store
		if !fromStore[address] || !slices.Contains(kept, address) {
			t.Errorf("%s: answered by the worker from %q %q", address, answer.ServiceWorkerResponseSource, answer.CacheStorageCacheName)
		}
	}
	// Chrome takes icons.svg from its memory, without the worker.
	for _, name := range []string{"ui/answer.js", "ui/web.js", "media/font.css", "media/openSans.woff2"} {
		if !fromStore[assets.Static.URL(name)] {
			t.Errorf("%s did not come from the store", name)
		}
	}
	if got := stores(t, p); !slices.Equal(got, []string{store}) {
		t.Errorf("stores %q after the second page", got)
	}
}

// Covers "Server not reachable".
func TestWorkerShowsNoStoredPage(t *testing.T) {
	d := deploy(t, app())
	p := d.tab(t)
	p.open(t, "/")
	d.replace(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	ctx, cancel := context.WithTimeout(p.Context(), eventTimeout)
	defer cancel()
	if err := chromedp.Do(ctx, chromedp.Navigate(d.URL+"/")); err == nil {
		t.Error("the page loaded without a server")
	}
	if !enginetest.Eval[bool](t, p.Page, `document.getElementById("trays") === null`) {
		t.Error("the browser shows a stored page")
	}
	d.browser.Problems() // the failed request
}

// Covers "Page load after a deployment", "Update during a session" and "Old
// stores".
func TestWorkerUpdate(t *testing.T) {
	built := app()
	end := make(chan struct{})
	withTransfer := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/transfer" {
				next.ServeHTTP(w, r)
				return
			}
			w.Write([]byte("first "))
			w.(http.Flusher).Flush()
			<-end
			w.Write([]byte("last"))
		})
	}
	d := deploy(t, withTransfer(built))
	first := d.tab(t)
	first.open(t, "/")
	enginetest.Eval[any](t, first.Page, `(async () => {
		await (await caches.open("dropShare")).put("/web-share-catcher/a", new Response("unread"));
		await caches.open("dropWeb-older");
		await caches.open("drop-1766600000000");
		const answer = await fetch("/transfer");
		window.transfer = answer.text();
	})()`)

	d.replace(withTransfer(nextBuild(t, built)))
	second := d.tab(t)
	second.visit(t, "/")
	second.until(t, started)
	if got := enginetest.Eval[string](t, second.Page, `document.querySelector("script[src*='ui/web.js']").getAttribute("src")`); got != nextFilesPath+"/ui/web.js" {
		t.Errorf("the page after the deployment loads %s", got)
	}
	want := []string{"dropShare", "dropWeb-" + nextBuildName}
	second.until(t, `(await caches.keys()).toSorted().join() === "`+strings.Join(want, ",")+`"`)
	second.until(t, controlledBy(ownWorker))
	if !enginetest.Eval[bool](t, second.Page, `caches.match("/web-share-catcher/a").then((entry) => entry !== undefined)`) {
		t.Error("the unread shared file is gone")
	}

	close(end)
	if got := enginetest.Eval[string](t, first.Page, `window.transfer`); got != "first last" {
		t.Errorf("the open page received %q", got)
	}
	for name, p := range map[string]*tab{"open": first, "new": second} {
		if got := p.loaded(); len(got) != 1 {
			t.Errorf("the %s page was loaded %d times: %q", name, len(got), got)
		}
	}
}

// Covers "Without a service worker": a configuration without one, and a browser
// that refuses it.
func TestPageWithoutWorker(t *testing.T) {
	check := func(t *testing.T, handler http.Handler, script string) {
		d := deploy(t, handler)
		p := d.tab(t)
		if script != "" {
			call(t, p, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: script})
		}
		p.visit(t, "/")
		p.until(t, started+` && document.readyState === "complete"`)
		if got := enginetest.Eval[int](t, p.Page, `(async () => `+moduleOf("shared.js")+`.addShared(() => { throw new Error("no files") }))()`); got != 0 {
			t.Errorf("%d shared files", got)
		}
		for _, worker := range []string{ownWorker, v1Worker} {
			if d.asked("GET "+worker) > 0 {
				t.Errorf("the page asked for %s", worker)
			}
		}
	}
	t.Run("switched off", func(t *testing.T) { check(t, web.New(web.Config{}), "") })
	t.Run("refused", func(t *testing.T) {
		check(t, app(), `Object.defineProperty(Navigator.prototype, "serviceWorker", {get() { throw new DOMException("refused", "SecurityError"); }});
			CacheStorage.prototype.has = async () => { throw new DOMException("refused", "SecurityError"); };`)
	})
}
