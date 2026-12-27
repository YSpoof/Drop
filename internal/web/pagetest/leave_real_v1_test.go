package pagetest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

// realV1 serves a build of the frontend of v1 as the server of v1 did
// (crates/backend/src/assets.rs), without ranges and downloads. One header is
// added: the policy keeps the page of v1 from loading Google Analytics, so a
// test never counts as a visit of the real site.
func realV1(build string) http.Handler {
	root := http.Dir(build)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		file := openFile(root, name)
		if file == nil {
			if strings.Contains(path.Base("/"+name), ".") {
				w.Header().Set("Cache-Control", "no-store")
				http.NotFound(w, r)
				return
			}
			name = "index.html"
			if file = openFile(root, name); file == nil {
				http.NotFound(w, r)
				return
			}
		}
		defer file.Close()
		switch {
		case strings.HasPrefix(name, "_app/immutable/"):
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		case name == "index.html":
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Security-Policy", "script-src 'self' 'unsafe-inline'")
		case name == "service-worker.js":
			w.Header().Set("Cache-Control", "no-cache")
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Without a time of change there is no Last-Modified, as in v1.
		http.ServeContent(w, r, name, time.Time{}, file)
	})
}

// openFile returns the file of the build with this name, or nil.
func openFile(root http.Dir, name string) http.File {
	file, err := root.Open("/" + name)
	if err != nil {
		return nil
	}
	info, err := file.Stat()
	if err != nil || info.IsDir() {
		file.Close()
		return nil
	}
	return file
}

// showsRealV1 is true when the app of v1 has drawn its start page. The page of v2
// does not have the attribute of SvelteKit.
const showsRealV1 = `document.body?.dataset.sveltekitPreloadData === "tap" && document.querySelector("main h2") !== null`

// keptData lists what the page has stored: the keys of localStorage, the
// databases with the keys of their stores, and the files of the stores of the
// worker, counted, with whether the page itself is among them.
const keptData = `(async () => {
	const databases = {};
	for (const {name} of await indexedDB.databases()) {
		const opened = Promise.withResolvers();
		const request = indexedDB.open(name);
		request.onsuccess = () => opened.resolve(request.result);
		request.onerror = () => opened.reject(request.error);
		const database = await opened.promise;
		databases[name] = {};
		for (const store of database.objectStoreNames) {
			const read = Promise.withResolvers();
			const keys = database.transaction(store).objectStore(store).getAllKeys();
			keys.onsuccess = () => read.resolve(keys.result);
			keys.onerror = () => read.reject(keys.error);
			databases[name][store] = await read.promise;
		}
		database.close();
	}
	const stores = {};
	for (const name of await caches.keys()) {
		const files = (await (await caches.open(name)).keys()).map((file) => new URL(file.url).pathname);
		stores[name] = {files: files.length, page: files.includes("/")};
	}
	return JSON.stringify({localStorage: Object.keys(localStorage).sort(), indexedDB: databases, stores});
})()`

// openRealV1 opens an address in a browser that has the real app of v1.
func openRealV1(t *testing.T, p *tab, address string) {
	t.Helper()
	openV1(t, p, address)
	p.until(t, showsRealV1)
	p.until(t, `indexedDB.databases().then((all) => all.some(({name}) => name === "drop"))`)
	time.Sleep(time.Second) // the app writes its values one after the other
}

// within reports whether the condition became true before the time limit, and
// after how long. Unlike until, it lets the test go on to collect what happened.
func (p *tab) within(limit time.Duration, start time.Time, condition string) (time.Duration, bool) {
	for time.Since(start) < limit {
		ctx, cancel := context.WithTimeout(p.Context(), time.Second)
		met, err := chromedp.Run(ctx, chromedp.Evaluate[bool]("(async () => !!("+condition+"))()", chromedp.EvalAwaitPromise))
		cancel()
		if err == nil && met {
			return since(start, time.Now()), true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return since(start, time.Now()), false
}

// requestsSince lists the requests that the server got from start on, without
// the files of both builds.
func (d *deployment) requestsSince(start time.Time) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var lines []string
	for _, got := range d.requests {
		if got.at.Before(start) || strings.Contains(got.line, "/_app/immutable/") || strings.Contains(got.line, "/static/") {
			continue
		}
		lines = append(lines, got.line+" "+since(start, got.at).String())
	}
	return lines
}

// state is what a tab shows and which workers the browser has for it.
func state(t *testing.T, p *tab) string {
	t.Helper()
	return enginetest.Eval[string](t, p.Page, `navigator.serviceWorker.getRegistrations().then(async (all) => JSON.stringify({
		v1: `+showsRealV1+`,
		v2: `+showsV2+`,
		controller: navigator.serviceWorker.controller?.scriptURL,
		workers: all.map(({installing, waiting, active}) => [installing, waiting, active].map((worker) => worker && worker.scriptURL + " " + worker.state)),
		stores: await caches.keys(),
	}))`)
}

// realProblems takes what went wrong in the browser. The server of the test has
// no /ws, the stored manifest of v1 names icons that v2 does not have, and the
// policy stops Google Analytics.
// Everything else fails the test.
func realProblems(t *testing.T, d *deployment) {
	t.Helper()
	for _, problem := range d.browser.Problems() {
		expected := slices.ContainsFunc([]string{"/ws", "/images/pwa/", "googletagmanager.com"}, func(part string) bool {
			return strings.Contains(problem, part)
		})
		if expected {
			t.Logf("expected: %s", problem)
		} else {
			t.Errorf("browser: %s", problem)
		}
	}
}

// realBuild returns the build of v1 that DROP_V1_BUILD names.
func realBuild(t *testing.T) string {
	t.Helper()
	build := os.Getenv("DROP_V1_BUILD")
	if build == "" {
		t.Skip("set DROP_V1_BUILD to the directory of a build of the frontend of v1")
	}
	if _, err := os.Stat(filepath.Join(build, "service-worker.js")); err != nil {
		t.Fatalf("DROP_V1_BUILD is no build of v1: %v", err)
	}
	// The first page of a process takes seconds with the race detector.
	app().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	return build
}

// Covers "Returning visitor", "Stores of v1" and "Data of v1" with the real build
// of v1 that DROP_V1_BUILD names, which TestMoveFromV1 only imitates. The
// imitation stores the page /, so there a new visit shows v1 first and loads
// twice. The real worker does not store it: a new visit gets v2 from the network,
// answers the worker, and is not loaded again.
func TestMoveFromRealV1(t *testing.T) {
	build := realBuild(t)

	t.Run("returning visitor", func(t *testing.T) {
		d := deploy(t, realV1(build))
		old := d.tab(t)
		openRealV1(t, old, "/")
		t.Logf("v1 kept %s", enginetest.Eval[string](t, old.Page, keptData))
		old.Close()

		d.replace(app())
		p := d.tab(t)
		start := time.Now()
		p.visit(t, "/")
		took, moved := p.within(10*time.Second, start, showsV2)
		if !moved {
			t.Errorf("v2 did not appear within %v: %s", took, state(t, p))
		}
		t.Logf("v2 appeared after %v: %s", took, state(t, p))
		defer func() { t.Logf("requests %q, documents %q", d.requestsSince(start), p.loaded()) }()
		settle(t, map[*tab][]string{p: {"/"}})
		t.Logf("worker asked for after %v, page after %v", since(start, d.last("GET "+v1Worker)), since(start, d.last("GET /")))
		t.Logf("after the move %s", enginetest.Eval[string](t, p.Page, keptData))

		start = time.Now()
		p.visit(t, "/")
		p.until(t, showsV2)
		t.Logf("second visit: v2 after %v", since(start, time.Now()))
		settle(t, map[*tab][]string{p: {"/"}})
		realProblems(t, d)
	})

	t.Run("two open tabs", func(t *testing.T) {
		const launched = "/?utm_medium=PWA&utm_source=launcher"
		d := deploy(t, realV1(build))
		first, second := d.tab(t), d.tab(t)
		openRealV1(t, first, "/")
		openRealV1(t, second, launched)
		third := d.tab(t)

		// The worker for v1 comes first: the script of the own worker is held back
		// until the open tabs moved.
		next, tabsMoved := app(), make(chan struct{})
		release := sync.OnceFunc(func() { close(tabsMoved) })
		t.Cleanup(release)
		swapped := time.Now()
		d.replace(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == ownWorker {
				<-tabsMoved
			}
			next.ServeHTTP(w, r)
		}))
		defer func() {
			t.Logf("requests %q", d.requestsSince(swapped))
			t.Logf("documents first %q, second %q, third %q", first.loaded(), second.loaded(), third.loaded())
			realProblems(t, d)
		}()
		// This stands for the check of the browser for a new worker. It has to be
		// ahead of the registration of a page of v2: the browser does one after the
		// other, so it would wait behind the script that is held back. The page does
		// not wait for the end of the check, which may only come after it is gone.
		enginetest.Eval[any](t, first.Page, `void navigator.serviceWorker.getRegistration().then((found) => found.update())`)
		// The new tab opens while the worker for v1 becomes active: the stores are
		// gone, and it waits for the answers of the pages. A tab that opens a moment
		// earlier can wake the worker of v1 while Chrome stops it. That worker then
		// stays for about a minute, and the open tabs move only after that.
		first.until(t, noV1Stores)
		start := d.last("GET " + v1Worker)
		third.visit(t, "/")
		moved := true
		for _, waiting := range []struct {
			name string
			tab  *tab
		}{{"third", third}, {"first", first}, {"second", second}} {
			took, ok := waiting.tab.within(10*time.Second, start, showsV2)
			t.Logf("%s tab: v2 %t after %v, documents %q, %s", waiting.name, ok, took, waiting.tab.loaded(), state(t, waiting.tab))
			moved = moved && ok
		}
		if !moved {
			t.Error("a tab of v1 did not move")
			return
		}
		release()
		settle(t, map[*tab][]string{
			first:  {"/", "/"},
			second: {launched, launched},
			third:  {"/"},
		})
	})
}

// offersReload is true while the dialog is open with which a page of v1 offers to
// load the new version. It gives the button of that dialog the id of reloadButton:
// other dialogs of v1, such as its first setup, can be open below.
const (
	offersReload = `(() => {
		const dialog = [...document.querySelectorAll("dialog[open]")].find((open) => open.querySelector("h1")?.textContent.trim() === "Nova versão disponível");
		const button = dialog?.querySelector(".modal-action button");
		if (button) button.id = "reloadV1";
		return button?.textContent.trim() === "Recarregar";
	})()`
	reloadButton = "#reloadV1"
)

// Covers an open page of v1 of the requirement "Addresses of v1" with the real
// build: it asks for its version every 30 seconds, learns that v2 has another one,
// and its own button loads v2. That is how it moves when the browser registers the
// own worker of v2 before it has the worker for v1.
func TestOpenTabOfRealV1OffersItsReload(t *testing.T) {
	d := deploy(t, realV1(realBuild(t)))
	old := d.tab(t)
	openRealV1(t, old, "/")
	defer realProblems(t, d)

	// The worker for v1 never comes: a check for it fails. Holding the answer back
	// would also block the registration of the page of v2, which would wait behind
	// the check.
	next := app()
	d.replace(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == v1Worker {
			http.Error(w, "not yet", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	}))
	p, asked := d.tab(t), d.asked("GET "+v1Worker)
	start := time.Now()
	p.visit(t, "/")
	p.until(t, showsV2)
	p.until(t, controlledBy(ownWorker))
	t.Logf("own worker after %v", since(start, time.Now()))

	took, offered := old.within(45*time.Second, start, offersReload)
	t.Logf("worker for v1 asked for %d times", d.asked("GET "+v1Worker)-asked)
	if !offered {
		t.Fatalf("the tab of v1 offered no reload within %v: %s", took, state(t, old))
	}
	t.Logf("the tab of v1 offers its reload after %v: %s", took, state(t, old))
	if got := old.loaded(); !slices.Equal(got, []string{"/"}) {
		t.Errorf("documents before the click %q", got)
	}

	call(t, old, page.BringToFront, cdp.Empty{})
	time.Sleep(time.Second) // the dialog moves into place
	x, y := (&feedPage{Page: old.Page, t: t}).middle(reloadButton)
	start = time.Now()
	run(t, old.Page, chromedp.MouseClickXY(x, y))
	took, moved := old.within(10*time.Second, start, showsV2)
	if !moved {
		t.Fatalf("v2 did not appear within %v of the click: %s", took, state(t, old))
	}
	t.Logf("v2 after the click: %v", took)
	settle(t, map[*tab][]string{old: {"/", "/"}, p: {"/"}})
	t.Logf("first tab at the end: %s", state(t, old))
}
