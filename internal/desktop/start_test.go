package desktop

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"drop/internal/config"
	"drop/internal/desktop/instance"
	"drop/internal/desktop/window"
	"drop/internal/rtc"
	"drop/internal/text"
	"drop/internal/transfer"
	"drop/internal/web/assets"
)

// wholeApp is Run with the real steps. The computer has no browser that shows a
// window, and its default browser is the test.
type wholeApp struct {
	*testing.T
	options Options
	edit    func(*steps) // changes the real steps, or nil
	cancel  func()       // ends the app as a signal does
	home    string       // its folder Downloads is that of the system
	stderr  logBuffer
	clock   fakeTimers
	opened  chan string   // the addresses that the default browser gets
	chosen  chan []string // answers the dialogs
	code    chan int      // gets the exit code
}

// shortDir returns a temporary folder for sockets, whose paths hold 107 bytes.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(os.Getenv("GOTMPDIR"), "w")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The last processes of a browser may still write when they are killed.
		eventually(t, "the folder is removed", func() bool { return os.RemoveAll(dir) == nil })
	})
	return dir
}

// newWholeApp returns an app that is not started. It uses the signaling server of
// peer, or none.
func newWholeApp(t *testing.T, peer *feedTest) *wholeApp {
	t.Helper()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "disabled:") // never the bus of the user
	wa := &wholeApp{
		T: t, home: shortDir(t),
		opened: make(chan string, 10), chosen: make(chan []string, 1), code: make(chan int, 1),
	}
	server := "ws://127.0.0.1:1/ws"
	if peer != nil {
		server = peer.cfg.server.URL
	}
	answer := func(ctx context.Context) ([]string, error) {
		select {
		case paths := <-wa.chosen:
			return paths, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	wa.options = Options{
		Stdout: io.Discard, Stderr: &wa.stderr,
		Getenv: func(name string) string {
			if name == serverVariable {
				return server
			}
			return ""
		},
		DataDir:        filepath.Join(wa.home, "data", "Drop"),
		config:         config.Options{Dir: filepath.Join(wa.home, "config"), Home: wa.home},
		addressService: "http://127.0.0.1:1/",
		browsers:       func() []window.Browser { return nil },
		dialogs: &dialogs{
			files: func(ctx context.Context, _, _ string) ([]string, error) { return answer(ctx) },
			folder: func(ctx context.Context, _, _ string) (string, error) {
				paths, err := answer(ctx)
				return strings.Join(paths, ""), err
			},
		},
		openPage: func(_ context.Context, address string) error {
			wa.opened <- address
			return nil
		},
		after: wa.clock.after,
	}
	return wa
}

// start runs the app until the test ends it.
func (wa *wholeApp) start(args ...string) {
	wa.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	wa.cancel = cancel
	options := wa.options.withDefaults()
	options.Args = args
	steps := defaultSteps(options)
	if wa.edit != nil {
		wa.edit(&steps)
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		wa.code <- run(ctx, options, steps)
	}()
	wa.Cleanup(func() {
		cancel()
		receive(wa.T, "end of the app", ended)
	})
}

// second is another start with the same data directory. It returns the exit code.
func (wa *wholeApp) second(args ...string) int {
	wa.Helper()
	options := wa.options
	options.Args = args
	return Run(wa.Context(), options)
}

// tab opens the page in the default browser.
func (wa *wholeApp) tab() *testPage {
	wa.Helper()
	p := openTab(wa.T, receive(wa.T, "address", wa.opened))
	p.snapshot()
	return p
}

// ends waits for the exit code and what the user reads about it.
func (wa *wholeApp) ends(code int, sentence string) {
	wa.Helper()
	if got := receive(wa.T, "exit code", wa.code); got != code {
		wa.Errorf("code = %d, want %d", got, code)
	}
	if sentence != "" {
		sentence += "\n"
	}
	if got := wa.stderr.String(); got != sentence {
		wa.Errorf("stderr = %q, want %q", got, sentence)
	}
}

// isFree checks that nothing holds the lock any more.
func (wa *wholeApp) isFree() {
	wa.Helper()
	free, err := instance.Start(wa.Context(), wa.options.DataDir, nil)
	if err != nil {
		wa.Fatal(err)
	}
	free.Release()
}

func (wa *wholeApp) log() string {
	wa.Helper()
	records, err := os.ReadFile(filepath.Join(wa.options.DataDir, logName))
	if err != nil {
		wa.Fatal(err)
	}
	return string(records)
}

func (wa *wholeApp) stored() config.Config { return config.Open(wa.options.config).Config() }

func isOffer(name string) func(offerReceivedEvent) bool {
	return func(e offerReceivedEvent) bool { return e.Name == name }
}

// The whole app without a browser process: the scenarios "Only Firefox
// installed" and "Quit button".
func TestWholeAppInTheDefaultBrowser(t *testing.T) {
	checkGoroutines(t)
	peer := startFeedIn(t, t.TempDir(), t.TempDir(), withSignaling(t))
	peerPage := peer.attached()
	wa := newWholeApp(t, peer)
	wa.start()
	address := receive(t, "address", wa.opened)
	page := openTab(t, address)
	page.snapshot()
	if info := page.seen[1].(desktopInfoEvent); info.Window != "tab" || !info.DownloadDirOK ||
		info.DownloadDir != filepath.Join(wa.home, "Downloads") || info.SiteOrigin != peer.cfg.server.Origin() {
		t.Errorf("info = %+v", info)
	}

	page.send(hostCommand{})
	code := until[codeEvent](page, nil).Code
	peerPage.send(joinCommand{Code: code})
	until(page, linkOpen)
	until(peerPage, linkOpen)

	page.send(pickFilesCommand{})
	content := strings.Repeat("0123456789abcdef", 1<<12)
	wa.chosen <- []string{writeFile(t, "segredo.bin", content)}
	offered := until(peerPage, isOffer("segredo.bin"))
	peerPage.send(pullCommand{IDs: []string{offered.ID}})
	done := until(peerPage, func(e receivedStateEvent) bool { return e.State == transfer.StateDone })
	if stored, err := os.ReadFile(filepath.Join(peer.downloads, done.SavedAs)); err != nil || string(stored) != content {
		t.Errorf("%d bytes stored, %v", len(stored), err)
	}
	peer.addFile(writeFile(t, "volta.txt", "de volta"))
	page.send(pullCommand{IDs: []string{until(page, isOffer("volta.txt")).ID}})
	until(page, func(e receivedStateEvent) bool { return e.State == transfer.StateDone })
	if stored, err := os.ReadFile(filepath.Join(wa.home, "Downloads", "volta.txt")); err != nil || string(stored) != "de volta" {
		t.Errorf("stored %q, %v", stored, err)
	}
	page.send(addTextCommand{Text: "confidencial"})
	until(peerPage, func(e offerReceivedEvent) bool { return e.Text == "confidencial" })
	// The browser tells no paths, so nothing of a drop is added.
	page.send(droppedCommand{Batch: 1, Count: 2})
	if e := until[dropResultEvent](page, nil); !slices.Equal(e.Refused, []int{0, 1}) {
		t.Errorf("drop = %+v", e)
	}

	page.send(quitCommand{})
	until[quittingEvent](page, nil)
	page.wantClosed()
	if e := until[sessionEndedEvent](peerPage, nil); e.Outcome != rtc.OutcomeEnded {
		t.Errorf("the peer got %+v", e)
	}
	wa.ends(0, "")
	wa.isFree()
	if stored := wa.stored(); stored.Desktop.VisitCount != 1 ||
		stored.TransferStats.UploadFiles != 1 || stored.TransferStats.DownloadFiles != 1 {
		t.Errorf("stored = %+v", stored)
	}
	_, ticket, _ := strings.Cut(address, "/open/")
	for _, secret := range []string{ticket, "code=" + code, "segredo", "volta", "confidencial"} {
		if strings.Contains(wa.log(), secret) {
			t.Errorf("the log holds %q: %s", secret, wa.log())
		}
	}
}

// The page comes from the local server, and only with the cookie.
func TestWholeAppServesThePage(t *testing.T) {
	wa := newWholeApp(t, nil)
	wa.start()
	address := receive(t, "address", wa.opened)
	origin, _, _ := strings.Cut(address, "/open/")
	if resp := load(t, http.MethodGet, origin+"/"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status %d without a cookie", resp.StatusCode)
	}
	cookie := load(t, http.MethodGet, address).Cookies()[0]
	entry := assets.Static.URL("ui/desktop.js")
	for path, kind := range map[string]string{"/": "text/html; charset=utf-8", entry: "text/javascript; charset=utf-8"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, origin+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || path == "/" && !strings.Contains(string(body), `src="`+entry+`"`) {
			t.Errorf("%s: %v, %s", path, err, body)
		}
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != kind ||
			!strings.HasPrefix(resp.Header.Get("Content-Security-Policy"), "default-src 'none'") {
			t.Errorf("%s: status %d, %v", path, resp.StatusCode, resp.Header)
		}
	}
}

// Scenarios "Missing path", "Relative path" and "Lost tab", and "Files opened
// with Drop" as far as it needs no window.
func TestWholeAppSecondStart(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	for _, name := range []string{"a.txt", "foto.jpg"} {
		if err := os.WriteFile(name, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	missing := filepath.Join(work, "x.txt")
	wa := newWholeApp(t, nil)
	wa.start("a.txt", "x.txt")
	first := wa.tab()
	seen := func(p *testPage, isIt func(feedMessage) bool) {
		t.Helper()
		for !slices.ContainsFunc(p.seen, isIt) {
			p.next()
		}
	}
	seen(first, func(m feedMessage) bool { e, ok := m.(ownItemEvent); return ok && e.Name == "a.txt" })
	seen(first, func(m feedMessage) bool { return m == addedProblemEvent{Path: missing, Reason: transfer.ReasonRead} })

	if code := wa.second("foto.jpg"); code != 0 {
		t.Fatalf("code = %d, stderr = %q", code, wa.stderr.String())
	}
	second := wa.tab()
	seen(second, func(m feedMessage) bool { e, ok := m.(ownItemEvent); return ok && e.Name == "foto.jpg" })
	until[detachedEvent](first, nil)
	first.wantClosed()

	// The second start does not count, and the first app runs on.
	second.want()
	second.send(quitCommand{})
	wa.ends(0, "")
	if n := wa.stored().Desktop.VisitCount; n != 1 {
		t.Errorf("%d starts", n)
	}
}

func TestWholeAppFatalErrors(t *testing.T) {
	t.Run("Wrong server address", func(t *testing.T) {
		wa := newWholeApp(t, nil)
		wa.options.Getenv = func(string) string { return "ftp://x" }
		wa.start()
		wa.ends(1, text.ErrServerURL("ftp://x"))
		if _, err := os.Stat(wa.options.config.Dir); err == nil {
			t.Error("a configuration was written")
		}
	})
	t.Run("No browser at all", func(t *testing.T) {
		wa := newWholeApp(t, nil)
		wa.options.openPage = func(context.Context, string) error { return errors.New("no program") }
		wa.start()
		wa.ends(1, text.ErrNoBrowser)
		wa.isFree()
	})
	t.Run("No page connects", func(t *testing.T) {
		wa := newWholeApp(t, nil)
		wa.start()
		receive(t, "address", wa.opened)
		wa.clock.pass(openLimit)
		wa.ends(1, text.ErrPageNotOpened)
		wa.isFree()
	})
	t.Run("Running app does not answer", func(t *testing.T) {
		wa := newWholeApp(t, nil)
		if err := os.MkdirAll(wa.options.DataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		frozen, err := instance.Start(t.Context(), wa.options.DataDir, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer frozen.Release()
		wa.edit = func(s *steps) {
			s.lock = func(ctx context.Context, a *app) error {
				ctx, cancel := context.WithTimeoutCause(ctx, 300*time.Millisecond, instance.ErrNoAnswer)
				defer cancel()
				return lock(ctx, a)
			}
		}
		wa.start()
		wa.ends(1, text.ErrAlreadyRunning)
	})
}

// Scenario "Tab closed" in the whole app, and a signal.
func TestWholeAppEnds(t *testing.T) {
	t.Run("Tab closed", func(t *testing.T) {
		wa := newWholeApp(t, nil)
		wa.start()
		page := wa.tab()
		page.ws.CloseNow()
		// The app notices it some time after the test.
		eventually(t, "end of the app", func() bool {
			wa.clock.pass(awayLimit)
			return len(wa.code) == 1
		})
		wa.ends(0, "")
	})
	t.Run("Signal during the start", func(t *testing.T) {
		wa := newWholeApp(t, nil)
		ctx, cancel := context.WithCancel(t.Context())
		wa.options.openPage = func(ctx context.Context, _ string) error {
			cancel()
			<-ctx.Done()
			return ctx.Err()
		}
		wa.code <- Run(ctx, wa.options)
		wa.ends(0, "")
		wa.isFree()
	})
}

// Scenario "Files opened with Drop" while a browser takes long to start.
func TestWholeAppSecondStartDuringTheStart(t *testing.T) {
	wa := newWholeApp(t, nil)
	browsing, release := make(chan struct{}), make(chan struct{})
	wa.options.browsers = func() []window.Browser {
		close(browsing)
		<-release
		return nil
	}
	missing := filepath.Join(t.TempDir(), "x.txt")
	wa.start(writeFile(t, "a.txt", "a"))
	receive(t, "browse step", browsing)
	code := wa.second(writeFile(t, "b.txt", "b"), missing)
	close(release)
	if code != 0 {
		t.Errorf("code = %d, stderr = %q", code, wa.stderr.String())
	}
	page := wa.tab()
	for _, isIt := range []func(feedMessage) bool{
		func(m feedMessage) bool { e, ok := m.(ownItemEvent); return ok && e.Name == "a.txt" },
		func(m feedMessage) bool { e, ok := m.(ownItemEvent); return ok && e.Name == "b.txt" },
		func(m feedMessage) bool { return m == addedProblemEvent{Path: missing, Reason: transfer.ReasonRead} },
	} {
		for !slices.ContainsFunc(page.seen, isIt) {
			page.next()
		}
	}
	page.send(quitCommand{})
	wa.ends(0, "")
	if n := len(wa.opened); n != 0 {
		t.Errorf("%d more tabs were opened", n)
	}
}

// A signal closes the message of a fatal error.
func TestWholeAppSignalDuringTheMessage(t *testing.T) {
	wa := newWholeApp(t, nil)
	shown := make(chan struct{})
	replaceMessageBox(t, messageLimit, func(ctx context.Context, _ string) error {
		close(shown)
		<-ctx.Done()
		return ctx.Err()
	})
	wa.options.openPage = func(context.Context, string) error { return errors.New("no program") }
	wa.start()
	receive(t, "message", shown)
	wa.isFree()
	if len(wa.code) != 0 {
		t.Error("the app did not wait for the user")
	}
	wa.cancel()
	wa.ends(1, text.ErrNoBrowser)
}

func TestWindowEvents(t *testing.T) {
	for event, want := range map[window.Event]string{
		window.Closed:        "ends",
		window.PageFailed:    text.ErrPageCrashed,
		window.BrowserFailed: text.ErrWindowLost,
		window.PageCrashed:   "",
		window.BrowserLost:   "",
		window.Reopened:      "",
	} {
		got := ""
		a := &app{cancel: func(cause error) {
			got = "ends"
			if failure, ok := errors.AsType[*fatalError](cause); ok {
				got = failure.message
			}
		}}
		a.onWindow(event)
		if got != want {
			t.Errorf("%s: %q, want %q", event, got, want)
		}
	}
}

// panicSink panics when a file is looked up.
type panicSink struct{ transfer.Sink }

func (panicSink) Find(transfer.Content) (transfer.StoredFile, bool) { panic("broken sink") }

// panicTransport panics when the session asks for the public address.
type panicTransport struct{}

func (panicTransport) RoundTrip(*http.Request) (*http.Response, error) { panic("broken transport") }

// recordEnds makes the ends of the parts that run tell their names.
func recordEnds(a *app, record func(name string)) {
	a.atEnd(func(e *ends) {
		for name, end := range map[string]*func(){
			"closeSocket": &e.closeSocket, "closePage": &e.closePage, "endSession": &e.endSession,
			"closeEngine": &e.closeEngine, "saveTotals": &e.saveTotals, "closeBrowser": &e.closeBrowser,
			"closeServer": &e.closeServer, "releaseLock": &e.releaseLock,
		} {
			if call := *end; call != nil {
				*end = func() { record(name); call() }
			}
		}
	})
}

func TestPanicEndsTheApp(t *testing.T) {
	for name, cause := range map[string]func(*testing.T, *feed, *testPage){
		"engine": func(t *testing.T, f *feed, p *testPage) {
			f.wait(func() { f.cfg.sink = panicSink{f.cfg.sink} })
			p.send(clearCommand{}) // the next engine gets the sink
			until[resetEndEvent](p, nil)
			t.Cleanup((&feedTest{T: t, feed: f}).linkTo(memFile{"a.txt", "a"}))
		},
		"session": func(t *testing.T, _ *feed, p *testPage) {
			before := http.DefaultTransport
			http.DefaultTransport = panicTransport{}
			t.Cleanup(func() { http.DefaultTransport = before })
			p.send(hostCommand{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			wa := newWholeApp(t, nil)
			var calls []string // the end runs one after the other
			record := func(name string) { calls = append(calls, name) }
			feeds := make(chan *feed, 1)
			wa.edit = func(s *steps) {
				s.engine = then(startEngine, func(_ context.Context, a *app) error {
					recordEnds(a, record)
					feeds <- a.files.feed
					return nil
				})
				fatal := s.fatal
				s.fatal = func(ctx context.Context, message string) { record("fatal"); fatal(ctx, message) }
			}
			wa.start()
			page := wa.tab()
			cause(t, <-feeds, page)
			until[quittingEvent](page, nil)
			wa.ends(1, text.ErrStopped)
			want := slices.DeleteFunc(slices.Clone(endOrder), func(name string) bool { return name == "closeBrowser" })
			if want = append(want, "fatal"); !slices.Equal(calls, want) {
				t.Errorf("calls = %v, want %v", calls, want)
			}
			if log := wa.log(); !strings.Contains(log, "panic: broken") || !strings.Contains(log, "msg=panic stack=") ||
				strings.Contains(log, "took too long") {
				t.Errorf("log = %s", log)
			}
		})
	}
}
