package pagetest

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"drop/internal/web"
	"drop/internal/web/enginetest"
)

// v1 serves testdata/v1 with the cache rules of the server of v1. module says
// how the page registers the worker: SvelteKit 3 as a module, SvelteKit 2 as a
// classic script.
func v1(module bool) http.Handler {
	files := http.FileServer(http.Dir("testdata/v1"))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		switch {
		case r.URL.Path == "/_app/immutable/app.js":
			script, err := os.ReadFile("testdata/v1/_app/immutable/app.js")
			if err != nil {
				panic(err)
			}
			if !module {
				script = bytes.Replace(script, []byte(`, { type: "module" }`), nil, 1)
			}
			w.Header().Set("Content-Type", "text/javascript")
			w.Write(script)
			return
		case path.Ext(r.URL.Path) == "":
			r.URL.Path = "/" // the page answers every address
		}
		files.ServeHTTP(w, r)
	})
}

const (
	showsV1    = `document.getElementById("v1") !== null`
	showsV2    = `document.getElementById("trays") !== null && ` + started
	noV1Stores = `(await caches.keys()).every((name) => !name.startsWith("drop-"))`
)

// openV1 opens an address in a browser that has the worker and the pages of v1.
func openV1(t *testing.T, p *tab, address string) {
	t.Helper()
	p.visit(t, address)
	p.until(t, controlledBy(v1Worker))
	if !enginetest.Eval[bool](t, p.Page, `caches.keys().then((names) => names.join().startsWith("drop-"))`) {
		t.Fatal("v1 stored nothing")
	}
}

// settle waits for the end of the move. want holds the documents that each tab loaded
// since its last visit, also some time later.
func settle(t *testing.T, want map[*tab][]string) {
	t.Helper()
	for p := range want {
		p.until(t, showsV2)
		p.until(t, controlledBy(ownWorker))
	}
	time.Sleep(3 * time.Second)
	for p, documents := range want {
		if got := p.loaded(); !slices.Equal(got, documents) {
			t.Errorf("documents %q, want %q", got, documents)
		}
		if got := stores(t, p); len(got) != 1 || !strings.HasPrefix(got[0], "dropWeb-") {
			t.Errorf("stores %q", got)
		}
		if got := enginetest.Eval[[]string](t, p.Page, `navigator.serviceWorker.getRegistrations().then((all) => all.map(({active}) => new URL(active.scriptURL).pathname))`); !slices.Equal(got, []string{ownWorker}) {
			t.Errorf("registered workers %q", got)
		}
	}
}

func since(start, end time.Time) time.Duration { return end.Sub(start).Round(10 * time.Millisecond) }

// Covers "Returning visitor", "Stores of v1" and "Data of v1" for both types of
// the worker of v1.
func TestMoveFromV1(t *testing.T) {
	// The first page of a process takes seconds with the race detector.
	app().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	for name, module := range map[string]bool{"module worker": true, "classic worker": false} {
		t.Run(name, func(t *testing.T) {
			d := deploy(t, v1(module))
			old := d.tab(t)
			openV1(t, old, "/")
			old.Close()

			d.replace(app())
			p := d.tab(t)
			start := time.Now()
			p.visit(t, "/")
			p.until(t, showsV2)
			took := time.Since(start)
			if took > 10*time.Second {
				t.Errorf("v2 appeared after %v", took)
			}
			settle(t, map[*tab][]string{p: {"/", "/"}})
			t.Logf("worker asked for after %v, page after %v, v2 appeared after %v",
				since(start, d.last("GET "+v1Worker)), since(start, d.last("GET /")), since(start, start.Add(took)))

			start = time.Now()
			p.visit(t, "/")
			p.until(t, showsV2)
			t.Logf("second visit: v2 after %v", since(start, time.Now()))
			settle(t, map[*tab][]string{p: {"/"}})
		})
	}
}

// The worker loads all open pages of v1 again, and none hangs. A page at another
// address than / goes to /.
func TestMoveOfTwoPages(t *testing.T) {
	d := deploy(t, v1(true))
	first, second := d.tab(t), d.tab(t)
	openV1(t, first, "/share?code=0312")
	openV1(t, second, "/?utm_medium=PWA&utm_source=launcher")

	d.replace(app())
	third := d.tab(t)
	third.visit(t, "/")
	settle(t, map[*tab][]string{
		first:  {"/share?code=0312", "/"},
		second: {"/?utm_medium=PWA&utm_source=launcher", "/?utm_medium=PWA&utm_source=launcher"},
		third:  {"/", "/"},
	})
}

// Covers "Share link in a browser with v1".
func TestShareLinkBesideTheMove(t *testing.T) {
	d := deploy(t, v1(true))
	p := d.tab(t)
	openV1(t, p, "/")
	d.replace(app())
	p.visit(t, "/?c=4821")
	settle(t, map[*tab][]string{p: {"/?c=4821"}})
}

const slow = 10 * time.Second

// slowScripts is the web app, but the scripts that start the interface and the
// framework come only after the time slow, so nothing but answer.js runs before.
// Holding back every script would use up the connections that Chrome opens to a
// server without HTTP/2.
func slowScripts() http.Handler {
	next, release := app(), time.Now().Add(slow)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name := path.Base(r.URL.Path); name == "web.js" || name == "runtime.js" {
			time.Sleep(time.Until(release))
		}
		next.ServeHTTP(w, r)
	})
}

// leaveBeside registers the worker for v1 while pages of v2 still wait for their
// scripts, which Chrome does not do by itself, and waits until it has asked them.
func leaveBeside(t *testing.T, p *tab, others ...*tab) {
	t.Helper()
	start := time.Now()
	for _, waiting := range append(others, p) {
		waiting.until(t, `document.querySelector("script[src*='ui/web.js']") !== null`)
	}
	enginetest.Eval[any](t, p.Page, `caches.open("drop-1766600000000").then(() => navigator.serviceWorker.register("`+v1Worker+`")).then(() => {})`)
	p.until(t, controlledBy(v1Worker)+` && `+noV1Stores)
	time.Sleep(2 * time.Second) // longer than the worker waits for an answer
	if enginetest.Eval[bool](t, p.Page, showsV2) || time.Since(start) > slow {
		t.Error("the scripts were there before the worker for v1 had asked")
	}
}

// Covers "Slow network": the page answers and is not loaded again. Its address
// has no code, because the worker does not ask a share link.
func TestSlowPageAnswers(t *testing.T) {
	d := deploy(t, app())
	p := d.tab(t)
	d.replace(slowScripts())
	p.visit(t, "/")
	leaveBeside(t, p)
	settle(t, map[*tab][]string{p: {"/"}})
}

// A page of a share link is not loaded again although it does not answer, as when
// its thread is busy. The page without a code shows that nothing answers here.
func TestShareLinkThatDoesNotAnswer(t *testing.T) {
	d := deploy(t, app())
	link, home := d.tab(t), d.tab(t)
	next := slowScripts()
	d.replace(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path.Base(r.URL.Path) == "answer.js" {
			w.Header().Set("Content-Type", "text/javascript")
			return
		}
		next.ServeHTTP(w, r)
	}))
	home.visit(t, "/")
	link.visit(t, "/?c=4821")
	leaveBeside(t, link, home)
	settle(t, map[*tab][]string{link: {"/?c=4821"}, home: {"/", "/"}})
}

// Our own worker can be switched off, and the visitors of v1 still move.
func TestMoveWithoutOwnWorker(t *testing.T) {
	d := deploy(t, v1(true))
	p := d.tab(t)
	openV1(t, p, "/")
	d.replace(web.New(web.Config{Manifest: true}))
	p.visit(t, "/")
	p.until(t, showsV2+` && `+noV1Stores)
	time.Sleep(3 * time.Second)
	if got := p.loaded(); !slices.Equal(got, []string{"/", "/"}) {
		t.Errorf("documents %q", got)
	}
	p.visit(t, "/")
	p.until(t, showsV2)
}

// Covers "Two tabs" of the requirement "Open v1 pages beside a page of v2".
func TestShareLinkBesideAPageOfV1(t *testing.T) {
	d := deploy(t, v1(true))
	old := d.tab(t)
	openV1(t, old, "/")
	d.replace(app())
	p := d.tab(t)
	p.visit(t, "/?c=4821")
	p.until(t, controlledBy(ownWorker))
	old.visit(t, "/")
	settle(t, map[*tab][]string{old: {"/"}, p: {"/?c=4821"}})
}
