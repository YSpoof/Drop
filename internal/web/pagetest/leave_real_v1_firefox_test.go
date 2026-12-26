package pagetest

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"encoding/json/v2"

	"drop/internal/web"
	"drop/internal/web/enginetest"
)

// foxRequest is a request that the server got, with what Firefox says it is for.
type foxRequest struct {
	line, dest string
	at         time.Time
}

// foxMove is a Firefox with one profile and one tab, at one address whose server
// can be replaced.
type foxMove struct {
	*enginetest.Firefox
	t    *testing.T
	site *deployment

	mu       sync.Mutex
	requests []foxRequest

	// How many problems and console lines there were when v2 took over.
	problems, lines int
}

// foxState is what the tab shows and which workers and stores Firefox has.
type foxState struct {
	Page       string
	V1, V2     bool
	Controller string
	// The state that the page is told for its controller.
	ControllerState string
	Registrations   []foxRegistration
	Stores          []string
}

type foxRegistration struct {
	Scope, Installing, Waiting, Active string
}

const hasV1Store = `(await caches.keys()).some((name) => name.startsWith("drop-"))`

// startMove serves the real v1 and starts a Firefox. It is deploy without the
// Chrome that deploy starts.
func startMove(t *testing.T, binary, build string) *foxMove {
	t.Helper()
	m := &foxMove{t: t, site: &deployment{handler: realV1(build)}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.requests = append(m.requests, foxRequest{r.Method + " " + r.URL.Path, r.Header.Get("Sec-Fetch-Dest"), time.Now()})
		m.mu.Unlock()
		m.site.ServeHTTP(w, r)
	}))
	m.site.URL = server.URL
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	// Beside the policy on the page of v1, the names of Google Analytics lead
	// nowhere: a test never counts as a visit of the real site.
	m.Firefox = enginetest.StartFirefox(t, binary, `user_pref("devtools.console.stdout.content", true);`,
		`user_pref("network.dns.localDomains", "api.ipify.org,www.googletagmanager.com,www.google-analytics.com");`)
	m.Timeout = eventTimeout
	return m
}

// within reports whether the condition became true before the time limit, and
// after how long. A document that is being replaced answers with an error.
func (m *foxMove) within(limit time.Duration, start time.Time, condition string) (time.Duration, bool) {
	var asked, failed int
	var last error
	for time.Since(start) < limit {
		var met bool
		err := m.Try("(async () => !!("+condition+"))()", &met)
		if err == nil && met {
			return since(start, time.Now()), true
		}
		if asked++; err != nil {
			failed, last = failed+1, err
		}
		time.Sleep(50 * time.Millisecond)
	}
	m.t.Logf("not true in %d answers, %d of them errors, the last one %.300v: %s", asked, failed, last, condition)
	return since(start, time.Now()), false
}

// must waits for a condition that the rest of a case cannot do without.
func (m *foxMove) must(what, condition string) {
	m.t.Helper()
	if took, ok := m.within(eventTimeout, time.Now(), condition); !ok {
		m.t.Fatalf("no %s after %v: %+v", what, took, m.state())
	}
}

func (m *foxMove) state() (state foxState) {
	err := m.Try(`(async () => {
		const short = (address) => address.replace(location.origin, "");
		const named = (worker) => worker ? short(worker.scriptURL) + " " + worker.state : "";
		const registrations = await navigator.serviceWorker.getRegistrations();
		return {
			page: short(location.href),
			v1: !!(`+showsRealV1+`),
			v2: !!(`+showsV2+`),
			controller: short(navigator.serviceWorker.controller?.scriptURL ?? ""),
			controllerState: navigator.serviceWorker.controller?.state ?? "",
			registrations: registrations.map(({scope, installing, waiting, active}) =>
				({scope: short(scope), installing: named(installing), waiting: named(waiting), active: named(active)})),
			stores: (await caches.keys()).sort(),
		};
	})()`, &state)
	if err != nil {
		state.Page = "no answer: " + err.Error()
	}
	return state
}

// seen lists the requests from start on, without the files of both builds.
func (m *foxMove) seen(start time.Time) (lines []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, got := range m.requests {
		if got.at.Before(start) || strings.Contains(got.line, "/_app/immutable/") || strings.Contains(got.line, "/static/") {
			continue
		}
		lines = append(lines, got.line+" ["+got.dest+"] "+since(start, got.at).String())
	}
	return lines
}

// documents returns the pages that the server was asked for from start on.
// Neither a worker of v1 nor one of v2 stores a page of v2, so each load of one
// asks the server.
func (m *foxMove) documents(start time.Time) (addresses []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, got := range m.requests {
		if !got.at.Before(start) && (got.line == "GET /" || got.dest == "document") {
			addresses = append(addresses, strings.TrimPrefix(got.line, "GET "))
		}
	}
	return addresses
}

// asked waits until the server has got the request, and returns after how long.
func (m *foxMove) asked(line string, start time.Time, limit time.Duration) (time.Duration, bool) {
	for {
		m.mu.Lock()
		at := slices.IndexFunc(m.requests, func(got foxRequest) bool { return got.line == line && !got.at.Before(start) })
		var found time.Time
		if at >= 0 {
			found = m.requests[at].at
		}
		m.mu.Unlock()
		if at >= 0 {
			return since(start, found), true
		}
		if time.Since(start) >= limit {
			return since(start, time.Now()), false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// openV1 visits the site until the app of v1 has its worker, its store and its
// data, and returns that data.
func (m *foxMove) openV1(build string) string {
	m.t.Helper()
	start := time.Now()
	m.Open(m.t, m.site.URL+"/")
	m.t.Logf("the first page of v1 loaded after %v", since(start, time.Now()))
	defer func() {
		if m.t.Failed() {
			m.t.Logf("requests on v1 %q", m.seen(start))
		}
	}()
	m.must("worker of v1", controlledBy(v1Worker))
	m.must("store of v1", hasV1Store)
	m.must("page of v1", showsRealV1)
	m.must("database of v1", `indexedDB.databases().then((all) => all.some(({name}) => name === "drop"))`)
	time.Sleep(time.Second) // the app writes its values one after the other
	page, err := os.ReadFile(filepath.Join(build, "index.html"))
	if err != nil {
		m.t.Fatal(err)
	}
	m.t.Logf("the page of v1 calls %s", regexp.MustCompile(`serviceWorker\.register\([^)]*\)`).Find(page))
	m.t.Logf("on v1: %+v", m.state())
	kept := enginetest.EvalFirefox[string](m.t, m.Firefox, keptData)
	m.t.Logf("v1 kept %s", kept)
	return kept
}

// quiet forgets the problems that the browser has had so far.
func (m *foxMove) quiet() {
	m.t.Helper()
	found := m.Problems(m.t, m.site.URL)
	for _, problem := range found {
		m.t.Logf("on v1: %s", problem)
	}
	m.problems = len(found)
	m.lines = len((&foxPage{Firefox: m.Firefox, t: m.t}).printed())
}

// wantQuiet fails the test for each new problem but those that the Chrome test
// with the real v1 expects too (realProblems).
func (m *foxMove) wantQuiet() {
	m.t.Helper()
	found := m.Problems(m.t, m.site.URL)
	printed := (&foxPage{Firefox: m.Firefox, t: m.t}).printed()
	news := append(found[min(m.problems, len(found)):], printed[m.lines:]...)
	m.problems, m.lines = len(found), len(printed)
	for _, problem := range news {
		expected := slices.ContainsFunc([]string{"/ws", "/_app/version.json", "/images/pwa/", "googletagmanager.com"}, func(part string) bool {
			return strings.Contains(problem, part)
		})
		isError := strings.HasPrefix(problem, "error: ") || strings.HasPrefix(problem, "console.error")
		if isError && !expected {
			m.t.Errorf("console of Firefox: %s", problem)
		} else {
			m.t.Logf("console of Firefox, not counted: %s", problem)
		}
	}
}

// wantDocuments compares the pages that were loaded from start on.
func (m *foxMove) wantDocuments(start time.Time, want ...string) {
	m.t.Helper()
	if got := m.documents(start); !slices.Equal(got, want) {
		m.t.Errorf("documents %q, want %q", got, want)
	}
}

// wantMoved is settle for Firefox: v2 under its own worker, which alone is
// registered and alone has a store, and no further load some seconds later.
func (m *foxMove) wantMoved(start time.Time, documents ...string) {
	m.t.Helper()
	moved := showsV2 + ` && ` + controlledBy(ownWorker)
	if took, ok := m.within(eventTimeout, time.Now(), moved); !ok {
		m.t.Errorf("no v2 under its own worker after %v", took)
	} else {
		m.t.Logf("v2 under its own worker %v after the start", since(start, time.Now()))
	}
	const loadedAt = `performance.timeOrigin`
	var before, after float64
	if err := m.Try(loadedAt, &before); err != nil {
		m.t.Errorf("no document: %v", err)
	}
	time.Sleep(5 * time.Second)
	if err := m.Try(loadedAt, &after); err != nil || after != before {
		m.t.Errorf("the document was replaced: loaded at %.0f, then %.0f (%v)", before, after, err)
	}
	state := m.state()
	m.t.Logf("after the move: %+v", state)
	if !state.V2 || state.Controller != ownWorker {
		m.t.Errorf("the page does not show v2 under its own worker")
	}
	want := []foxRegistration{{Scope: "/", Active: ownWorker + " activated"}}
	if !slices.Equal(state.Registrations, want) {
		m.t.Errorf("registrations %+v, want %+v", state.Registrations, want)
	}
	if len(state.Stores) != 1 || !strings.HasPrefix(state.Stores[0], "dropWeb-") {
		m.t.Errorf("stores %q", state.Stores)
	}
	m.wantDocuments(start, documents...)
	m.wantQuiet()
}

// logData logs whether the databases of v1 are as they were.
func (m *foxMove) logData(before string) {
	m.t.Helper()
	var was, is struct{ IndexedDB map[string]any }
	now := enginetest.EvalFirefox[string](m.t, m.Firefox, keptData)
	for text, into := range map[string]any{before: &was, now: &is} {
		if err := json.Unmarshal([]byte(text), into, json.MatchCaseInsensitiveNames(true)); err != nil {
			m.t.Fatal(err)
		}
	}
	m.t.Logf("databases of v1 unchanged: %t, now kept %s", reflect.DeepEqual(was, is), now)
}

// report says what the server got and, after a failure, what is left behind.
func (m *foxMove) report(start time.Time) {
	m.t.Helper()
	m.t.Logf("requests %q", m.seen(start))
	if !m.t.Failed() {
		return
	}
	m.t.Logf("at the end: %+v", m.state())
	var shows string
	err := m.Try(`document.body.innerText.replace(/\s+/g, " ").trim()`, &shows)
	m.t.Logf("the page shows %.600q %v", shows, err)
	m.t.Logf("console: %q, printed %q", m.Problems(m.t, m.site.URL), (&foxPage{Firefox: m.Firefox, t: m.t}).printed())
}

// move replaces the server of v1 and opens / in the same tab.
func (m *foxMove) move(handler http.Handler) (start time.Time) {
	m.t.Helper()
	m.quiet()
	m.site.replace(handler)
	start = time.Now()
	m.Open(m.t, m.site.URL+"/")
	took, moved := m.within(10*time.Second, start, showsV2)
	if !moved {
		m.t.Errorf("v2 did not appear within %v: %+v", took, m.state())
	}
	m.t.Logf("v2 appeared after %v: %+v", took, m.state())
	return start
}

const hasPageOfV2 = `document.getElementById("trays") !== null`

// withoutOwnWorker is app, but its pages register no worker.
func withoutOwnWorker() http.Handler {
	cfg := web.Config{Manifest: true}
	return web.Headers(cfg, idle(web.New(cfg)))
}

// askForV1Worker logs whether Firefox checks the worker of v1 by itself, and
// starts the check if it does not.
func (m *foxMove) askForV1Worker(start time.Time) {
	m.t.Helper()
	if took, ok := m.asked("GET "+v1Worker, start, 5*time.Second); ok {
		m.t.Logf("Firefox asked for the worker of v1 by itself after %v", took)
		return
	}
	m.t.Logf("Firefox did not ask for the worker of v1 by itself: the test starts the check after %v", since(start, time.Now()))
	// Not awaited: what follows shows what the check did.
	if err := m.Try(`void navigator.serviceWorker.getRegistration("/").then((found) => { found.update(); })`, new(any)); err != nil {
		m.t.Errorf("start the check: %v", err)
	}
}

// wantLeaving wants the leaving script at work under the page of v2: no store of
// v1, and no second load, also after it has stopped waiting for an answer.
func (m *foxMove) wantLeaving(start time.Time) {
	m.t.Helper()
	wait := time.Now()
	left := noV1Stores + ` && ` + controlledBy(v1Worker) + ` && ` + showsV2
	if took, ok := m.within(15*time.Second, wait, left); !ok {
		m.t.Errorf("the leaving script did not take over within %v: %+v", took, m.state())
	} else {
		m.t.Logf("leaving script active %v after the start", since(start, time.Now()))
	}
	var loaded, later float64
	if err := m.Try(`performance.timeOrigin`, &loaded); err != nil {
		m.t.Errorf("no document: %v", err)
	}
	time.Sleep(3 * time.Second) // longer than the worker waits for an answer
	if err := m.Try(`performance.timeOrigin`, &later); err != nil || later != loaded {
		m.t.Errorf("the page was loaded again: %.0f, then %.0f (%v)", loaded, later, err)
	}
	state := m.state()
	m.t.Logf("under the leaving script: %+v", state)
	if !state.V2 || state.Controller != v1Worker || len(state.Stores) != 0 {
		m.t.Errorf("the page does not show v2 under the leaving script without stores")
	}
	m.wantDocuments(start, "/")
	m.wantQuiet()
}

// TestMoveFromRealV1InFirefox is TestMoveFromRealV1 in the Firefox of
// $DROP_FIREFOX, which has one tab here.
func TestMoveFromRealV1InFirefox(t *testing.T) {
	binary := os.Getenv("DROP_FIREFOX")
	if binary == "" {
		t.Skip("set DROP_FIREFOX to a Firefox binary to use the page with it")
	}
	build := realBuild(t)

	t.Run("returning visitor", func(t *testing.T) {
		m := startMove(t, binary, build)
		kept := m.openV1(build)
		start := m.move(app())
		defer m.report(start)
		m.wantMoved(start, "/")
		if took, ok := m.asked("GET "+v1Worker, start, 0); ok {
			t.Logf("Firefox asked for the worker of v1 by itself after %v", took)
		} else {
			t.Log("Firefox did not ask for the worker of v1")
		}
		m.logData(kept)

		t.Run("second visit", func(t *testing.T) {
			m.t = t
			start := time.Now()
			m.Open(t, m.site.URL+"/")
			defer m.report(start)
			took, ok := m.within(2*time.Second, start, showsV2)
			t.Logf("second visit: v2 %t after %v", ok, took)
			if !ok {
				t.Error("v2 did not appear at once")
			}
			m.wantMoved(start, "/")
		})
	})

	// The own worker is held back by a server whose pages register none. Holding
	// the script of the worker itself would hold the job of its registration, and
	// behind that job Firefox does not check the worker of v1 at all.
	t.Run("leaving script alone", func(t *testing.T) {
		m := startMove(t, binary, build)
		m.openV1(build)
		start := m.move(withoutOwnWorker())
		defer m.report(start)
		m.askForV1Worker(start)
		m.wantLeaving(start)

		m.site.replace(app())
		start = time.Now()
		m.Open(t, m.site.URL+"/")
		m.wantMoved(start, "/")
	})

	// The scripts of the page are on their way while the worker for v1 is
	// installed. They pass through the fetch handler of v1, so that worker is busy.
	t.Run("leaving script and a slow page", func(t *testing.T) {
		m := startMove(t, binary, build)
		m.openV1(build)
		m.quiet()
		next, release := withoutOwnWorker(), make(chan struct{})
		free := sync.OnceFunc(func() { close(release) })
		t.Cleanup(free) // before the server closes
		m.site.replace(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if name := path.Base(r.URL.Path); name == "web.js" || name == "runtime.js" {
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			next.ServeHTTP(w, r)
		}))
		start := time.Now()
		defer m.report(start)
		// Open would wait for the load of the page, which its scripts hold back.
		// An error means that the document was gone before the answer.
		if err := m.Try(`void location.assign("/")`, new(any)); err != nil {
			t.Logf("leaving the page of v1: %v", err)
		}
		m.must("page of v2", hasPageOfV2)
		m.askForV1Worker(start)
		time.Sleep(3 * time.Second)
		t.Logf("while the scripts are on their way: %+v", m.state())
		free()
		m.wantLeaving(start)
	})

	t.Run("notice of v1", func(t *testing.T) {
		m := startMove(t, binary, build)
		m.openV1(build)
		m.quiet()
		m.site.replace(app())
		start := time.Now()
		defer m.report(start)
		took, offered := m.within(45*time.Second, start, offersReload)
		if !offered {
			t.Fatalf("v1 offered no reload within %v", took)
		}
		t.Logf("v1 offers its reload after %v: %+v", took, m.state())
		m.wantDocuments(start)
		if took, ok := m.asked("GET "+v1Worker, start, 0); ok {
			t.Logf("Firefox asked for the worker of v1 by itself after %v", took)
		} else {
			t.Log("Firefox did not ask for the worker of v1 while the page stayed")
		}
		time.Sleep(time.Second) // the dialog moves into place
		start2 := time.Now()
		m.Click(t, reloadButton)
		took, moved := m.within(10*time.Second, start2, showsV2)
		if !moved {
			t.Errorf("v2 did not appear within %v of the click: %+v", took, m.state())
		}
		t.Logf("v2 %t %v after the click: %+v", moved, took, m.state())
		m.wantMoved(start2, "/")
	})
}
