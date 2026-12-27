package window

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// secret is the value of the cookie in the tests.
const secret = "5ec4e7c0ff1e"

// site is a small local server that records the requests for documents.
type site struct {
	*httptest.Server
	requests chan string // path and cookie
}

func newSite(t *testing.T, body string) *site {
	t.Helper()
	s := &site{requests: make(chan string, 100)}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/favicon.ico":
			http.NotFound(w, r)
			return
		case "/file":
			w.Header().Set("Content-Disposition", `attachment; filename="report.bin"`)
			w.Header().Set("Content-Type", "application/octet-stream")
		case "/away":
			http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusFound)
		default:
			w.Header().Set("Content-Type", "text/html")
		}
		s.requests <- r.URL.Path + " " + r.Header.Get("Cookie")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(s.Close)
	return s
}

// expectLoad waits for a request of the page and checks its cookie.
func (s *site) expectLoad(t *testing.T) {
	t.Helper()
	if got, want := receive(t, s.requests), "/ drop="+secret; got != want {
		t.Errorf("request %q, want %q", got, want)
	}
}

// shown is a window in a test, with the events that it reported.
type shown struct {
	*Window
	events chan Event
}

func (s *shown) expect(t *testing.T, want ...Event) {
	t.Helper()
	for _, w := range want {
		if got := receive(t, s.events); got != w {
			t.Fatalf("event %q, want %q", got, w)
		}
	}
}

func (s *shown) expectNothing(t *testing.T) {
	t.Helper()
	select {
	case got := <-s.events:
		t.Errorf("unexpected event %q", got)
	case <-time.After(300 * time.Millisecond):
	}
}

// browserOf returns the browser that shows the window now.
func (s *shown) browserOf(t *testing.T) *running {
	t.Helper()
	return receive(t, s.current)
}

// end closes the window and checks that nothing of it is left.
func (s *shown) end(t *testing.T) {
	t.Helper()
	begin := time.Now()
	s.Close(t.Context())
	if took := time.Since(begin); took > closeLimit+killLimit+slack {
		t.Errorf("the end took %v", took)
	}
	expectNothingLeft(t, s.running)
	if len(s.events) != 0 {
		t.Errorf("an event after the end: %q", <-s.events)
	}
	expectNoGoroutines(t)
}

// expectNoGoroutines checks that no goroutine of a window is left.
func expectNoGoroutines(t *testing.T) {
	t.Helper()
	var stacks []byte
	if !waitUntil(5*time.Second, func() bool {
		stacks = make([]byte, 1<<20)
		stacks = stacks[:runtime.Stack(stacks, true)]
		for _, owner := range []string{"window.(*pipe)", "window.(*process)", "window.(*running)", "window.(*Window)"} {
			if bytes.Contains(stacks, []byte(owner)) {
				return false
			}
		}
		return true
	}) {
		t.Errorf("goroutines are left:\n%s", stacks)
	}
}

func openWindow(t *testing.T, browser Browser, options Options) *shown {
	t.Helper()
	s := &shown{events: make(chan Event, 100)}
	options.Report = func(event Event) { s.events <- event }
	w, err := Open(t.Context(), []Browser{browser}, options)
	if err != nil {
		t.Fatal(err)
	}
	s.Window = w
	t.Cleanup(func() { w.Close(context.Background()) })
	if err := w.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

// openReal opens a page in the installed browser.
func openReal(t *testing.T, body string, change func(*Options)) (*shown, *site) {
	t.Helper()
	browser, _ := realBrowser(t)
	server := newSite(t, body)
	options := testOptions(t)
	options.Args = []string{"--headless"}
	options.URL = server.URL + "/"
	if change != nil {
		change(&options)
	}
	s := openWindow(t, browser, options)
	server.expectLoad(t)
	evaluate(t, s.browserOf(t), "new Promise(done => document.readyState === 'complete' ? done('') : addEventListener('load', () => done('')))")
	return s, server
}

// evaluate runs an expression in the page and returns its text. It waits for a
// promise.
func evaluate(t *testing.T, r *running, expression string) string {
	t.Helper()
	var evaluated struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	params := map[string]any{"expression": expression, "returnByValue": true, "awaitPromise": true, "userGesture": true}
	if err := r.pipe.call(t.Context(), r.session, "Runtime.evaluate", params, &evaluated); err != nil {
		t.Fatal(err)
	}
	if evaluated.Exception != nil {
		t.Fatalf("%s: %s", expression, evaluated.Exception.Text)
	}
	return evaluated.Result.Value
}

// pagesOf returns the addresses of all pages of a browser.
func pagesOf(t *testing.T, r *running) []string {
	t.Helper()
	var targets struct {
		Infos []targetInfo `json:"targetInfos"`
	}
	if err := r.pipe.call(t.Context(), "", "Target.getTargets", nil, &targets); err != nil {
		t.Fatal(err)
	}
	var pages []string
	for _, info := range targets.Infos {
		if info.Type == "page" {
			pages = append(pages, info.URL)
		}
	}
	return pages
}

func TestCookieBeforeTheFirstPage(t *testing.T) {
	s, server := openReal(t, "<title>Drop</title>", nil)
	r := s.browserOf(t)
	if got := evaluate(t, r, "location.href + '|' + document.cookie"); got != server.URL+"/|" {
		t.Errorf("address and cookie that a script sees: %q", got)
	}
	var cookies struct {
		Cookies []struct {
			Name     string `json:"name"`
			Value    string `json:"value"`
			Domain   string `json:"domain"`
			Path     string `json:"path"`
			SameSite string `json:"sameSite"`
			HTTPOnly bool   `json:"httpOnly"`
			Session  bool   `json:"session"`
		} `json:"cookies"`
	}
	if err := r.pipe.call(t.Context(), r.session, "Network.getCookies", nil, &cookies); err != nil {
		t.Fatal(err)
	}
	if len(cookies.Cookies) != 1 {
		t.Fatalf("cookies %+v", cookies)
	}
	c := cookies.Cookies[0]
	if c.Name != "drop" || c.Value != secret || c.Domain != "127.0.0.1" || c.Path != "/" || c.SameSite != "Strict" || !c.HTTPOnly || !c.Session {
		t.Errorf("cookie %+v", c)
	}
	s.expectNothing(t)
	s.end(t)
}

func TestNothingSecretInTheArguments(t *testing.T) {
	s, server := openReal(t, "Drop", nil)
	r := s.browserOf(t)
	port := server.URL[strings.LastIndexByte(server.URL, ':')+1:]
	files, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, file := range files {
		line, _ := os.ReadFile(file)
		pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(file)))
		if pgid, _ := syscall.Getpgid(pid); pgid != r.process.pid && !bytes.Contains(line, []byte(r.profile)) {
			continue
		}
		seen++
		if bytes.Contains(line, []byte(secret)) || bytes.Contains(line, []byte("127.0.0.1")) || bytes.Contains(line, []byte(port)) {
			t.Errorf("arguments %q", line)
		}
	}
	if seen < 3 {
		t.Errorf("the test sees only %d processes of the browser", seen)
	}
	s.end(t)
}

func TestApplicationWindow(t *testing.T) {
	t.Run("size of the first window", func(t *testing.T) {
		s, _ := openReal(t, "Drop", nil)
		r := s.browserOf(t)
		var window struct {
			Bounds struct {
				Width  int `json:"width"`
				Height int `json:"height"`
			} `json:"bounds"`
		}
		if err := r.pipe.call(t.Context(), "", "Browser.getWindowForTarget", map[string]string{"targetId": r.target}, &window); err != nil {
			t.Fatal(err)
		}
		if window.Bounds.Width != 1024 || window.Bounds.Height != 768 {
			t.Errorf("window %+v", window.Bounds)
		}
		s.end(t)
	})
	t.Run("second page at the start", func(t *testing.T) {
		browser, _ := realBrowser(t)
		options := testOptions(t)
		options.Args = []string{"--headless"}
		r, err := launch(t.Context(), browser, options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.kill)
		if err := r.pipe.call(t.Context(), "", "Target.createTarget", map[string]string{"url": "data:text/html,Welcome"}, nil); err != nil {
			t.Fatal(err)
		}
		if got := len(pagesOf(t, r)); got != 2 {
			t.Fatalf("%d pages before", got)
		}
		if err := r.attach(t.Context()); err != nil {
			t.Fatal(err)
		}
		eventually(t, "only the window is left", func() bool { return slices.Equal(pagesOf(t, r), []string{firstPage}) })
		if isClosed(r.detached) {
			t.Error("the window was closed")
		}
		r.close(t.Context())
		expectNothingLeft(t, r)
	})
}

func TestClosingTheWindow(t *testing.T) {
	s, _ := openReal(t, "Drop", nil)
	r := s.browserOf(t)
	if err := r.pipe.send("", "Target.closeTarget", map[string]string{"targetId": r.target}); err != nil {
		t.Fatal(err)
	}
	s.expect(t, Closed)
	if err := s.Raise(t.Context()); !errors.Is(err, errWindowGone) {
		t.Errorf("raise after the end: %v", err)
	}
	s.end(t)
}

// TestClosingWhileThePageLoads closes the window while the server has not
// answered yet.
func TestClosingWhileThePageLoads(t *testing.T) {
	browser, _ := realBrowser(t)
	asked := make(chan struct{}, 10)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()
	options := testOptions(t)
	options.Args = []string{"--headless"}
	options.URL = server.URL + "/"
	events := make(chan Event, 10)
	options.Report = func(event Event) { events <- event }
	w, err := Open(t.Context(), []Browser{browser}, options)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close(context.Background())
	r := w.running
	closed := make(chan time.Time, 1)
	go func() {
		<-asked
		closed <- time.Now()
		_ = r.pipe.send("", "Target.closeTarget", map[string]string{"targetId": r.target})
	}()
	if err := w.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, events); got != Closed {
		t.Errorf("event %q", got)
	}
	if took := time.Since(receive(t, closed)); took > slack {
		t.Errorf("the closed window was noticed after %v", took)
	}
}

// TestRefusedPage shows that a page with an error of the server is no loaded
// page, whatever its scripts say about it.
func TestRefusedPage(t *testing.T) {
	browser, _ := realBrowser(t)
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(status)
			fmt.Fprint(w, "<script>performance.getEntriesByType = () => [{responseStatus: 200}]</script>Forbidden")
		}))
		defer server.Close()
		options := testOptions(t)
		options.Args = []string{"--headless"}
		options.URL = server.URL + "/"
		options.Report = func(event Event) { t.Errorf("event %q", event) }
		w, err := Open(t.Context(), []Browser{browser}, options)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Load(t.Context()); err == nil || !strings.Contains(err.Error(), strconv.Itoa(status)) {
			t.Errorf("status %d: error %v", status, err)
		}
		w.Close(t.Context())
		expectNothingLeft(t, w.running)
	}
}

func TestQuestionDoesNotStopTheEnd(t *testing.T) {
	s, _ := openReal(t, "<script>onbeforeunload = e => e.preventDefault()</script><button>x", nil)
	r := s.browserOf(t)
	for _, kind := range []string{"mousePressed", "mouseReleased"} {
		params := map[string]any{"type": kind, "x": 20, "y": 20, "button": "left", "clickCount": 1}
		if err := r.pipe.call(t.Context(), r.session, "Input.dispatchMouseEvent", params, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := evaluate(t, r, "String(navigator.userActivation.hasBeenActive)"); got != "true" {
		t.Errorf("the page saw a click: %s", got)
	}
	s.end(t)
}

func TestReloadKeepsTheWindow(t *testing.T) {
	s, server := openReal(t, "Drop", nil)
	r := s.browserOf(t)
	for range 2 {
		evaluate(t, r, "void location.reload()")
		server.expectLoad(t)
	}
	s.expectNothing(t)
	if s.browserOf(t) != r {
		t.Error("the browser was started again")
	}
	s.end(t)
}

func TestCrashedPageIsLoadedAgain(t *testing.T) {
	now := make(chan time.Time, 1)
	now <- time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	later := func(d time.Duration) { now <- (<-now).Add(d) }
	s, server := openReal(t, "Drop", func(o *Options) {
		o.Now = func() time.Time { n := <-now; now <- n; return n }
	})
	r := s.browserOf(t)
	crash := func() {
		t.Helper()
		if err := r.pipe.send(r.session, "Page.crash", nil); err != nil {
			t.Fatal(err)
		}
	}
	for range 4 {
		crash()
		s.expect(t, PageCrashed)
		server.expectLoad(t)
		eventually(t, "the page is shown", func() bool {
			return evaluate(t, r, "document.body?.textContent ?? ''") == "Drop"
		})
		later(4 * time.Minute) // the fourth crash is 12 minutes after the first
	}
	later(-4 * time.Minute)
	crash()
	s.expect(t, PageFailed)
	s.end(t)
}

func TestKilledBrowserIsStartedOnce(t *testing.T) {
	s, server := openReal(t, "Drop", nil)
	first := s.browserOf(t)
	syscall.Kill(first.process.pid, syscall.SIGKILL)
	s.expect(t, BrowserLost)
	server.expectLoad(t) // with the cookie
	s.expect(t, Reopened)
	expectNothingLeft(t, &running{process: first.process, profile: "no other profile"})
	second := s.browserOf(t)
	if first == second || second.browser != first.browser {
		t.Errorf("started %v after %v", second.browser, first.browser)
	}
	// The browser reports the address of its page a moment after the load.
	eventually(t, "the new browser shows only the page", func() bool {
		return slices.Equal(pagesOf(t, second), []string{server.URL + "/"})
	})
	syscall.Kill(second.process.pid, syscall.SIGKILL)
	s.expect(t, BrowserFailed)
	s.end(t)
}

func TestFrozenBrowserIsReplaced(t *testing.T) {
	t.Run("after the end of its pipe", func(t *testing.T) {
		s, server := openReal(t, "Drop", nil)
		r := s.browserOf(t)
		syscall.Kill(-r.process.pid, syscall.SIGSTOP)
		begin := time.Now()
		r.pipe.close()
		s.expect(t, BrowserLost)
		if took := time.Since(begin); took < exitLimit || took > exitLimit+killLimit+slack {
			t.Errorf("the browser was given up after %v", took)
		}
		server.expectLoad(t)
		s.expect(t, Reopened)
		s.end(t)
	})
	t.Run("without an answer", func(t *testing.T) {
		s, server := openReal(t, "Drop", nil)
		syscall.Kill(-s.browserOf(t).process.pid, syscall.SIGSTOP)
		if err := s.Raise(t.Context()); !errors.Is(err, errHangs) {
			t.Errorf("raise: %v", err)
		}
		s.expect(t, BrowserLost)
		server.expectLoad(t)
		s.expect(t, Reopened)
		s.end(t)
	})
}

func TestBrowserThatEndsWithoutAnError(t *testing.T) {
	s, _ := openReal(t, "Drop", nil)
	if err := s.browserOf(t).pipe.send("", "Browser.close", nil); err != nil {
		t.Fatal(err)
	}
	s.expect(t, Closed)
	s.end(t)
}
