package window

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestReloadsAreCounted(t *testing.T) {
	var r reloads
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, step := range []struct {
		after time.Duration
		want  bool
	}{
		{0, true}, {time.Minute, true}, {2 * time.Minute, true},
		{3 * time.Minute, false}, {reloadSpan - 1, false},
		{reloadSpan, true}, {reloadSpan + 1, false}, {reloadSpan + time.Minute, true},
	} {
		if got := r.take(start.Add(step.after)); got != step.want {
			t.Errorf("crash after %v: reload %v", step.after, got)
		}
	}
}

// scripted is a window whose browser is a test: it answers every command and
// records it.
type scripted struct {
	*shown
	browser  *peer
	process  *process
	commands chan received
	// navigate gets the answers to the next loads. Without one a load succeeds.
	navigate chan func(id int64)
}

func openScripted(t *testing.T) *scripted {
	t.Helper()
	p, browser := newTestPipe(t)
	s := &scripted{
		shown:    &shown{events: make(chan Event, 100)},
		browser:  browser,
		process:  &process{exited: make(chan struct{}), reaped: true}, // nothing to kill
		commands: make(chan received, 100),
		navigate: make(chan func(int64), 10),
	}
	go func() {
		for {
			c, ok := browser.next()
			if !ok {
				return
			}
			s.commands <- c
			if c.Method == "Page.navigate" && len(s.navigate) > 0 {
				(<-s.navigate)(c.ID)
				continue
			}
			reply(browser.out, c.ID, answers[c.Method])
		}
	}()
	options := testOptions(t)
	options.Report = func(event Event) { s.events <- event }
	options.Now = time.Now
	r := newRunning(p, s.process, options)
	// A new start fails.
	r.browser = Browser{Chrome, "/missing"}
	if err := r.attach(t.Context()); err != nil {
		t.Fatal(err)
	}
	stopped, stop := context.WithCancel(context.Background())
	s.Window = &Window{
		options: options, running: r, stopped: stopped, stop: stop,
		current: make(chan *running), done: make(chan struct{}),
	}
	if err := s.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.stop()
		receive(t, s.done)
	})
	return s
}

// exit ends the process of the browser in the way that a stand-in does.
func (s *scripted) exit(t *testing.T, standInName string) {
	t.Helper()
	cmd := exec.Command(standIn(t, standInName))
	_ = cmd.Run() // the state has the exit code
	s.process.state = cmd.ProcessState
	close(s.process.exited)
	s.browser.out.Close()
}

// refuse is the answer to a load that fails.
func (s *scripted) refuse(id int64) {
	reply(s.browser.out, id, `{"errorText":"net::ERR_CONNECTION_REFUSED"}`)
}

// showAt reports the address that the window shows.
func (s *scripted) showAt(address string) {
	s.browser.write(`{"method":"Target.targetInfoChanged","params":{"targetInfo":{"targetId":"T","type":"page","url":%q}}}`, address)
}

// stray leaves the page.
func (s *scripted) stray() {
	s.showAt("http://127.0.0.1:1/")
	s.showAt("about:blank")
}

// sent returns the methods of the commands up to now.
func (s *scripted) sent() (methods []string) {
	for len(s.commands) > 0 {
		methods = append(methods, (<-s.commands).Method)
	}
	return methods
}

func TestOrderOfTheStart(t *testing.T) {
	s := openScripted(t)
	want := []string{
		"Target.getTargets", "Target.attachToTarget",
		"Fetch.enable", "Browser.setDownloadBehavior", "Browser.setPermission", "Target.setDiscoverTargets",
		"Network.setCookie", "Page.navigate",
	}
	if got := s.sent(); !slices.Equal(got, want) {
		t.Errorf("commands\n%q, want\n%q", got, want)
	}
	s.browser.write(`{"method":"Target.detachedFromTarget","params":{"sessionId":"S"}}`)
	s.expect(t, Closed)
}

func TestCookieBeforeEachReload(t *testing.T) {
	s := openScripted(t)
	s.sent()
	for range maxReloads {
		s.browser.write(`{"method":"Target.targetCrashed","params":{"targetId":"T","status":"crashed","errorCode":5}}`)
		s.expect(t, PageCrashed)
		for _, want := range []string{"Network.setCookie", "Page.navigate"} {
			if got := receive(t, s.commands); got.Method != want || got.SessionID != "S" {
				t.Errorf("command %+v, want %s", got, want)
			}
		}
	}
	s.browser.write(`{"method":"Target.targetCrashed","params":{"targetId":"other"}}`)
	s.expectNothing(t)
	s.browser.write(`{"method":"Target.targetCrashed","params":{"targetId":"T"}}`)
	s.expect(t, PageFailed)
}

func TestEndOfTheBrowser(t *testing.T) {
	detach := `{"method":"Target.detachedFromTarget","params":{"sessionId":"S"}}`
	t.Run("window closed, then an exit with an error", func(t *testing.T) {
		s := openScripted(t)
		s.browser.write("%s", detach)
		s.exit(t, "exit")
		s.expect(t, Closed)
	})
	t.Run("exit with an error before the window is reported as closed", func(t *testing.T) {
		s := openScripted(t)
		cmd := exec.Command(standIn(t, "exit"))
		_ = cmd.Run()
		s.process.state = cmd.ProcessState
		close(s.process.exited)
		time.Sleep(200 * time.Millisecond)
		s.browser.write("%s", detach)
		s.expect(t, Closed)
	})
	t.Run("exit without an error", func(t *testing.T) {
		s := openScripted(t)
		s.exit(t, "exit0")
		s.expect(t, Closed)
	})
	t.Run("exit with an error and no new start", func(t *testing.T) {
		s := openScripted(t)
		s.exit(t, "exit")
		s.expect(t, BrowserLost, BrowserFailed)
	})
	t.Run("another session ends", func(t *testing.T) {
		s := openScripted(t)
		s.browser.write(`{"method":"Target.detachedFromTarget","params":{"sessionId":"other"}}`)
		s.expectNothing(t)
	})
}

func TestStrayingIsNoticedOnce(t *testing.T) {
	s := openScripted(t)
	s.sent()
	s.showAt(firstPage) // it has not arrived yet
	s.stray()
	s.showAt("about:blank")
	s.showAt("http://127.0.0.1:1/?c=4821")
	// The answer to this request shows that the events before it were handled.
	s.browser.write(`{"method":"Fetch.requestPaused","params":{"requestId":"R","frameId":"F","request":{"url":"http://127.0.0.1:1/"}}}`)
	var got []string
	for range 3 {
		got = append(got, receive(t, s.commands).Method)
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"Fetch.continueRequest", "Network.setCookie", "Page.navigate"}) {
		t.Errorf("commands %q", got)
	}
	// The window follows events again when it hands out its browser. A second
	// return would be waiting now, or over when it does so again.
	r := s.browserOf(t)
	waiting := len(r.strayed)
	s.browserOf(t)
	if more := s.sent(); waiting != 0 || len(more) != 0 {
		t.Errorf("a second return: %d waiting, commands %q", waiting, more)
	}
}

func TestFailedReturnToThePage(t *testing.T) {
	t.Run("once", func(t *testing.T) {
		s := openScripted(t)
		s.sent()
		s.navigate <- s.refuse
		s.stray()
		s.expect(t, PageCrashed)
		s.browserOf(t) // the page is loaded
		if got := s.sent(); !slices.Equal(got, []string{"Network.setCookie", "Page.navigate", "Network.setCookie", "Page.navigate"}) {
			t.Errorf("commands %q", got)
		}
		s.expectNothing(t)
	})
	t.Run("always", func(t *testing.T) {
		s := openScripted(t)
		for range 1 + maxReloads {
			s.navigate <- s.refuse
		}
		s.stray()
		s.expect(t, PageCrashed, PageCrashed, PageCrashed, PageFailed)
	})
}

// TestCrashDuringALoadCountsOnce crashes the page again while it is loaded after
// a crash.
func TestCrashDuringALoadCountsOnce(t *testing.T) {
	s := openScripted(t)
	s.navigate <- func(id int64) {
		crashPage(s.browser.out)
		s.refuse(id)
	}
	crashPage(s.browser.out)
	s.expect(t, PageCrashed, PageCrashed)
	s.expectNothing(t)
}

func TestPageThatBecomesOneLaterIsClosed(t *testing.T) {
	s := openScripted(t)
	s.sent()
	other := func(event, kind string) {
		s.browser.write(`{"method":%q,"params":{"targetInfo":{"targetId":"W","type":%q,"url":"about:blank"}}}`, event, kind)
	}
	other("Target.targetCreated", "other")
	other("Target.targetInfoChanged", "page")
	if got := receive(t, s.commands); got.Method != "Target.closeTarget" || string(got.Params) != `{"targetId":"W"}` {
		t.Errorf("command %+v", got)
	}
	s.expectNothing(t)
	if got := s.sent(); len(got) != 0 {
		t.Errorf("more commands %q", got)
	}
}

func TestDocumentsOfOtherOrigins(t *testing.T) {
	s := openScripted(t)
	s.sent()
	for address, want := range map[string]string{
		"http://127.0.0.1:1/":              "Fetch.continueRequest",
		"http://127.0.0.1:1/qr?x=1":        "Fetch.continueRequest",
		"http://127.0.0.1:2/":              "Fetch.failRequest",
		"http://127.0.0.1/":                "Fetch.failRequest",
		"https://127.0.0.1:1/":             "Fetch.failRequest",
		"http://localhost:1/":              "Fetch.failRequest",
		"http://127.0.0.1:1@evil.example/": "Fetch.failRequest",
		"http://127.0.0.1:1.evil.example/": "Fetch.failRequest",
		"file:///etc/passwd":               "Fetch.failRequest",
		"data:text/html,x":                 "Fetch.failRequest",
		"about:blank":                      "Fetch.failRequest",
		"":                                 "Fetch.failRequest",
	} {
		s.browser.write(`{"method":"Fetch.requestPaused","params":{"requestId":"R","frameId":"F","request":{"url":%q}}}`, address)
		if got := receive(t, s.commands); got.Method != want {
			t.Errorf("%q: %s", address, got.Method)
		}
	}
	s.expectNothing(t) // the requests came from a frame
}

func TestStandInWindows(t *testing.T) {
	for _, test := range []struct {
		standIn string
		want    []Event
	}{
		{"background", []Event{Closed}},
		{"left", []Event{Closed}},
		{"leaves", []Event{Closed}},
		{"crashes", []Event{BrowserLost, Reopened, BrowserFailed}},
		{"breaks", []Event{BrowserLost, BrowserFailed}},
		{"mute", []Event{BrowserLost, Reopened}},
		{"slips", []Event{Closed}},
		{"recloses", []Event{BrowserLost, Closed}},
		{"freezes", []Event{PageCrashed, BrowserLost, Reopened}},
		{"dawdles", []Event{PageCrashed, BrowserLost, Reopened}},
	} {
		t.Run(test.standIn, func(t *testing.T) {
			options := testOptions(t)
			options.cookieLimit = shortLimit
			s := openWindow(t, Browser{Chrome, standIn(t, test.standIn)}, options)
			s.expect(t, test.want...)
			s.expectNothing(t)
			s.end(t)
		})
	}
}

// shortLimit is a limit for the cookie that a stand-in keeps also on a busy
// computer.
const shortLimit = 2 * time.Second

func TestSlowDiskIsNoHang(t *testing.T) {
	options := testOptions(t)
	options.cookieLimit = shortLimit
	begin := time.Now()
	s := openWindow(t, Browser{Chrome, standIn(t, "slow")}, options)
	if took := time.Since(begin); took < shortLimit {
		t.Errorf("the cookie was set at the first try, after %v", took)
	}
	s.expectNothing(t)
	s.end(t)
}

func TestClosingDuringTheFirstStart(t *testing.T) {
	options := testOptions(t)
	_, err := Open(t.Context(), []Browser{{Chrome, standIn(t, "closes")}, {Edge, standIn(t, "current")}}, options)
	if !errors.Is(err, ErrClosed) || errors.Is(err, ErrNoBrowser) {
		t.Errorf("error %v", err)
	}
	if _, err := os.Stat(filepath.Join(options.DataDir, "browser", "edge")); err == nil {
		t.Error("the next browser was tried")
	}
	expectNoGoroutines(t)
}

func TestRaiseDuringANewStart(t *testing.T) {
	t.Run("it waits for the new window", func(t *testing.T) {
		s := openWindow(t, Browser{Chrome, standIn(t, "mute")}, testOptions(t))
		s.expect(t, BrowserLost)
		if err := s.Raise(t.Context()); err != nil {
			t.Error(err)
		}
		s.expect(t, Reopened)
		s.end(t)
	})
	t.Run("the new browser does not answer", func(t *testing.T) {
		s := openWindow(t, Browser{Chrome, standIn(t, "stalls")}, testOptions(t))
		s.expect(t, BrowserLost)
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		if err := s.Raise(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error %v", err)
		}
		s.end(t)
	})
	t.Run("the new start fails", func(t *testing.T) {
		s := openWindow(t, Browser{Chrome, standIn(t, "breaks")}, testOptions(t))
		s.expect(t, BrowserLost)
		if err := s.Raise(t.Context()); !errors.Is(err, errWindowGone) {
			t.Errorf("error %v", err)
		}
		s.expect(t, BrowserFailed)
		s.end(t)
	})
}

func TestCloseWithoutTime(t *testing.T) {
	s := openWindow(t, Browser{Chrome, standIn(t, "stubborn")}, testOptions(t))
	over, cancel := context.WithCancel(t.Context())
	cancel()
	begin := time.Now()
	s.Close(over)
	if took := time.Since(begin); took > closeLimit {
		t.Errorf("the end took %v", took)
	}
	expectNothingLeft(t, s.running)
	s.end(t) // a second call does nothing
}

func TestCloseDuringANewStart(t *testing.T) {
	s := openWindow(t, Browser{Chrome, standIn(t, "stalls")}, testOptions(t))
	s.expect(t, BrowserLost)
	time.Sleep(200 * time.Millisecond) // the new browser does not answer
	s.end(t)
}
