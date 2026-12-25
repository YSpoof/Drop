package desktop

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"drop/internal/text"
	"drop/internal/transfer"
)

// fakeTimers is a clock that the test moves.
type fakeTimers struct {
	mu      sync.Mutex
	now     time.Duration
	waiting []fakeTimer
}

type fakeTimer struct {
	at   time.Duration
	call func()
}

func (c *fakeTimers) after(d time.Duration, call func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waiting = append(c.waiting, fakeTimer{c.now + d, call})
}

// pass moves the clock and calls what is due.
func (c *fakeTimers) pass(d time.Duration) {
	c.mu.Lock()
	c.now += d
	var due, waiting []fakeTimer
	for _, timer := range c.waiting {
		if timer.at <= c.now {
			due = append(due, timer)
		} else {
			waiting = append(waiting, timer)
		}
	}
	c.waiting = waiting
	c.mu.Unlock()
	for _, timer := range due {
		timer.call()
	}
}

// load requests an address as a browser does for its user, and does not follow
// a redirect.
func load(t *testing.T, method, address string) *http.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), feedLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Sec-Fetch-Site", "none")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

// openTab uses the ticket of an address and connects the page to the feed with
// the cookie that it gets. It reads nothing from the feed.
func openTab(t *testing.T, address string) *testPage {
	t.Helper()
	origin, _, _ := strings.Cut(address, "/open/")
	resp := load(t, http.MethodGet, address)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("status %d, location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	header := http.Header{"Origin": {origin}}
	for _, cookie := range resp.Cookies() {
		header.Add("Cookie", cookie.Name+"="+cookie.Value)
	}
	ctx, cancel := context.WithTimeout(t.Context(), feedLimit)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(origin, "http")+"/feed", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(-1)
	t.Cleanup(func() { ws.CloseNow() })
	return &testPage{t: t, ws: ws}
}

// fallbackTest is a feed whose page is in the default browser, which is the
// test.
type fallbackTest struct {
	*feedTest
	fallback *fallback
	clock    fakeTimers
	opened   chan string // the addresses that the browser gets
	failures chan string // the sentences of the errors that end the app
}

func startFallback(t *testing.T) *fallbackTest {
	t.Helper()
	bt := &fallbackTest{opened: make(chan string, 10), failures: make(chan string, 10)}
	bt.feedTest = startFeed(t, func(ft *feedTest) {
		ft.cfg.pageChanged = func(connected bool) { bt.fallback.pageChanged(connected) }
		ft.cfg.fail = func(message string, _ error) { bt.failures <- message }
	})
	open := func(_ context.Context, address string) error {
		bt.opened <- address
		return nil
	}
	b := newFallback(bt.srv, open, bt.clock.after)
	bt.wait(func() { b.feed, bt.fallback = bt.feed, b })
	return bt
}

func (bt *fallbackTest) start() {
	bt.Helper()
	if err := bt.fallback.start(bt.Context()); err != nil {
		bt.Fatal(err)
	}
}

func (bt *fallbackTest) reopen() {
	bt.Helper()
	if err := bt.fallback.reopen(bt.Context()); err != nil {
		bt.Fatal(err)
	}
}

// tab opens the page at the last address that the browser got.
func (bt *fallbackTest) tab() *testPage {
	bt.Helper()
	p := openTab(bt.T, receive(bt.T, "address", bt.opened))
	p.snapshot()
	return p
}

func (bt *fallbackTest) closeTab(p *testPage) {
	bt.Helper()
	p.ws.CloseNow()
	eventually(bt.T, "end of the connection", bt.noPage)
}

// after moves the clock and tells how often the app was ended.
func (bt *fallbackTest) after(d time.Duration, quits, failures int) {
	bt.Helper()
	bt.clock.pass(d)
	bt.wait(func() {})
	if len(bt.quits) != quits || len(bt.failures) != failures {
		bt.Fatalf("%d quits and %d failures, want %d and %d", len(bt.quits), len(bt.failures), quits, failures)
	}
}

// Requirement "Address of the fallback".
func TestFallbackTicket(t *testing.T) {
	var foreign atomic.Bool
	st := startServer(t, func(srv *Server) {
		srv.connUser = func(netip.AddrPort, netip.AddrPort) (string, error) {
			if foreign.Load() {
				return "another user", nil
			}
			return srv.appUser, nil
		}
	})
	var clock fakeTimers
	var address string
	b := newFallback(st.srv, func(_ context.Context, opened string) error {
		address = opened
		return nil
	}, clock.after)
	request := func(method string) *http.Response {
		t.Helper()
		http.DefaultTransport.(*http.Transport).CloseIdleConnections() // the user is that of a connection
		resp := load(t, method, address)
		st.checkHeaders(resp)
		return resp
	}
	issue := func() {
		t.Helper()
		if err := b.open(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(address, st.srv.Origin()+"/open/") {
			t.Fatalf("address %q", address)
		}
	}
	refused := func(method string, status int) {
		t.Helper()
		resp := request(method)
		if resp.StatusCode != status || len(resp.Cookies()) != 0 {
			t.Errorf("%s: status %d with %d cookies, want %d", method, resp.StatusCode, len(resp.Cookies()), status)
		}
	}
	accepted := func() {
		t.Helper()
		resp := request(http.MethodGet)
		cookies := resp.Cookies()
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" || len(cookies) != 1 {
			t.Fatalf("status %d, location %q, %d cookies", resp.StatusCode, resp.Header.Get("Location"), len(cookies))
		}
		if got, want := cookies[0].String(), st.srv.Cookie().String(); got != want {
			t.Errorf("cookie %q, want %q", got, want)
		}
	}

	t.Run("used twice", func(t *testing.T) {
		issue()
		first := address
		accepted()
		refused(http.MethodGet, http.StatusUnauthorized)
		issue()
		if address == first {
			t.Error("the ticket came again")
		}
	})
	t.Run("another user has the ticket", func(t *testing.T) {
		issue()
		foreign.Store(true)
		refused(http.MethodGet, http.StatusForbidden)
		foreign.Store(false)
		accepted()
	})
	t.Run("only a load uses it", func(t *testing.T) {
		issue()
		refused(http.MethodHead, http.StatusUnauthorized)
		accepted()
	})
	t.Run("30 seconds", func(t *testing.T) {
		issue()
		clock.pass(ticketLife - 1)
		accepted()
		issue()
		clock.pass(ticketLife)
		refused(http.MethodGet, http.StatusUnauthorized)
	})
	t.Run("unknown", func(t *testing.T) {
		address = st.srv.Origin() + "/open/x"
		refused(http.MethodGet, http.StatusUnauthorized)
	})
	if n := st.reached.Load(); n != 0 {
		t.Errorf("%d requests reached the page", n)
	}
}

func TestFallbackTicketIsNotLogged(t *testing.T) {
	st := startServer(t, nil)
	var address string
	b := newFallback(st.srv, func(_ context.Context, opened string) error {
		address = opened
		return nil
	}, new(fakeTimers).after)
	if err := b.open(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		load(t, http.MethodGet, address)
	}
	_, ticket, _ := strings.Cut(address, "/open/")
	if log := st.log.String(); !strings.Contains(log, "reason=ticket") || strings.Contains(log, ticket) {
		t.Errorf("log = %s", log)
	}
}

// Requirement "Address of the fallback": no page connects.
func TestFallbackWithoutAPage(t *testing.T) {
	bt := startFallback(t)
	bt.start()
	bt.after(openLimit/2, 0, 0)
	bt.reopen() // the time counts from the first opening
	bt.after(openLimit/2-1, 0, 0)
	bt.after(1, 0, 1)
	if got := <-bt.failures; got != text.ErrPageNotOpened {
		t.Errorf("sentence %q", got)
	}
}

// Requirement "No way to show a page".
func TestFallbackThatCannotBeOpened(t *testing.T) {
	bt := startFallback(t)
	bt.fallback.openPage = func(context.Context, string) error { return errors.New("no program") }
	if got := asFatal(bt.fallback.start(t.Context())).message; got != text.ErrNoBrowser {
		t.Errorf("sentence %q", got)
	}
}

func TestFallbackPageConnects(t *testing.T) {
	bt := startFallback(t)
	bt.start()
	bt.tab()
	bt.after(openLimit, 0, 0)
	eventually(t, "counted start", func() bool { return bt.stored().Desktop.VisitCount == 1 })
}

// Requirement "End of the fallback".
func TestFallbackEnd(t *testing.T) {
	t.Run("Tab closed", func(t *testing.T) {
		bt := startFallback(t)
		bt.start()
		bt.closeTab(bt.tab())
		bt.after(awayLimit-1, 0, 0)
		bt.after(1, 1, 0)
	})
	t.Run("Tab closed during a transfer", func(t *testing.T) {
		bt := startFallback(t)
		bt.start()
		p := bt.tab()
		bt.emit(offer("a"), received("a", transfer.StatePulled))
		bt.closeTab(p)
		bt.after(awayLimit, 0, 0)
		bt.after(busyAwayLimit-awayLimit-1, 0, 0)
		bt.after(1, 1, 0)
	})
	t.Run("Tab reloaded", func(t *testing.T) {
		bt := startFallback(t)
		bt.start()
		bt.closeTab(bt.tab())
		bt.after(awayLimit-1, 0, 0)
		p := bt.attached() // the browser has the cookie
		bt.after(busyAwayLimit, 0, 0)
		bt.emit(ownFile("a"))
		p.want(ownFile("a"))
		bt.closeTab(p) // counts from now
		bt.after(awayLimit-1, 0, 0)
		bt.after(1, 1, 0)
	})
}

// Requirement "Second start with the fallback".
func TestFallbackSecondStart(t *testing.T) {
	t.Run("Lost tab", func(t *testing.T) {
		bt := startFallback(t)
		bt.start()
		first := bt.tab()
		bt.emit(ownFile("a"))
		first.want(ownFile("a"))
		bt.reopen()
		second := bt.tab()
		want(t, second.seen[5:], ownFile("a"), resetEndEvent{})
		first.want(detachedEvent{})
		first.wantClosed()
		bt.after(busyAwayLimit, 0, 0)
	})
	t.Run("Tab closed just before", func(t *testing.T) {
		bt := startFallback(t)
		bt.start()
		bt.closeTab(bt.tab())
		bt.after(awayLimit-1, 0, 0)
		bt.reopen()
		bt.after(ticketLife-1, 0, 0) // a browser that starts slowly
		p := bt.tab()
		bt.after(openLimit, 0, 0)
		bt.closeTab(p)
		bt.reopen() // and one that never shows the page
		bt.after(openLimit-1, 0, 0)
		bt.after(1, 1, 0)
	})
}
