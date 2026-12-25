package desktop

import (
	"container/list"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"drop/internal/build"
	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/transfer"
)

// feedLimit bounds every wait for something that must happen. The computer can
// be busy.
const feedLimit = time.Minute

// checkGoroutines fails the test when goroutines are left at its end.
func checkGoroutines(t *testing.T) {
	t.Helper()
	before := runtime.NumGoroutine()
	t.Cleanup(func() {
		http.DefaultTransport.(*http.Transport).CloseIdleConnections()
		deadline := time.Now().Add(feedLimit)
		for runtime.NumGoroutine() > before {
			if time.Now().After(deadline) {
				stacks := make([]byte, 1<<20)
				stacks = stacks[:runtime.Stack(stacks, true)]
				t.Errorf("%d goroutines before, %d after:\n%s", before, runtime.NumGoroutine(), stacks)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

// feedTest is a running feed behind the real local server.
type feedTest struct {
	*testing.T
	*feed
	srv       *Server
	configDir string
	downloads string
	quits     chan struct{} // gets a value for each quit
	over      bool          // end was called
	ahead     time.Duration // of the clock of the state; owned by the loop
}

// startFeed runs a feed until the test ends or end is called. edit changes it
// before its start and may be nil. A command of the system that edit does not
// replace fails the test.
func startFeed(t *testing.T, edit func(*feedTest)) *feedTest {
	t.Helper()
	checkGoroutines(t)
	return startFeedIn(t, t.TempDir(), t.TempDir(), edit)
}

func startFeedIn(t *testing.T, configDir, downloads string, edit func(*feedTest)) *feedTest {
	t.Helper()
	ft := &feedTest{T: t, configDir: configDir, downloads: downloads, quits: make(chan struct{}, 10)}
	server, err := config.ParseServer(func(string) string { return "ws://127.0.0.1:1/ws" })
	if err != nil {
		t.Fatal(err)
	}
	sink, err := transfer.NewFileSink(downloads, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sink.Close() })
	unexpected := func(context.Context) error {
		t.Error("an action of the system that no command asked for")
		return nil
	}
	info := newDesktopInfo(server)
	info.Window, info.ComputerName = "app", "notebook-ana"
	info.DownloadDir, info.DownloadDirOK = downloads, true
	ft.feed = newFeed(feedConfig{
		store:          config.Open(config.Options{Dir: configDir, Home: configDir}),
		server:         server,
		addressService: "http://127.0.0.1:1/",
		log:            slog.New(slog.DiscardHandler),
		info:           info,
		sink:           sink,
		quit:           func() { ft.quits <- struct{}{} },
		fail:           func(message string, err error) { t.Errorf("the app fails: %s (%v)", message, err) },

		prepareDownloads: func(context.Context) error { return nil },
		pickFiles:        unexpected, pickFolder: unexpected,
		pickDownloadDir: unexpected, resetDownloadDir: unexpected,
		dropped:       func(ctx context.Context, _ int64, _ int) []int { _ = unexpected(ctx); return nil },
		showInFolder:  func(ctx context.Context, _, _ string) error { return unexpected(ctx) },
		openDownloads: func(ctx context.Context, _ string) error { return unexpected(ctx) },
		openLink:      func(ctx context.Context, _ string) error { return unexpected(ctx) },
	})
	ft.state.now = func() time.Time { return time.Now().Add(ft.ahead) }
	if edit != nil {
		edit(ft)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /feed", ft.feed)
	if ft.srv, err = NewServer(mux, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	// The tests of the server have the real lookup, which reads the whole table
	// of connections.
	ft.srv.connUser = func(_, _ netip.AddrPort) (string, error) { return ft.srv.appUser, nil }
	ft.start()
	served := make(chan error, 1)
	go func() { served <- ft.srv.Serve() }()
	t.Cleanup(func() {
		ft.end()
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	return ft
}

// end ends the feed and the server in the order of design D2.
func (ft *feedTest) end() {
	if ft.over {
		return
	}
	ft.over = true
	ft.closePage()
	ft.leaveSession()
	ft.closeEngines()
	ft.saveTotals()
	ctx, cancel := context.WithTimeout(context.Background(), feedLimit)
	defer cancel()
	ft.srv.Shutdown(ctx)
}

// withSignaling starts a signaling server without a STUN server, and returns the
// change that makes a feed use it.
func withSignaling(t *testing.T) func(*feedTest) {
	t.Helper()
	hub := signaling.NewHub(signaling.HubConfig{Version: "test", ICEServers: []signaling.ICEServer{{URLs: []string{}}}})
	handler := signaling.NewServer(hub, signaling.ServerOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	var running sync.WaitGroup
	running.Go(func() { handler.Run(ctx) })
	web := httptest.NewServer(handler)
	t.Cleanup(func() {
		cancel()
		web.Close()
		running.Wait()
	})
	server, err := config.ParseServer(func(string) string { return "ws" + strings.TrimPrefix(web.URL, "http") })
	if err != nil {
		t.Fatal(err)
	}
	return func(ft *feedTest) { ft.cfg.server = server }
}

// emit makes the current engine report events.
func (ft *feedTest) emit(events ...any) {
	ft.wait(func() {
		for _, event := range events {
			ft.onEvent(ft.state.engine, event)
		}
	})
}

// pass moves the clock of the state, on which transfersEnded and stats wait.
func (ft *feedTest) pass(d time.Duration) {
	ft.wait(func() { ft.ahead += d })
}

// noPage reports whether no page is active.
func (ft *feedTest) noPage() (gone bool) {
	ft.wait(func() { gone = ft.page == nil })
	return gone
}

// stored reads the configuration file as another program does.
func (ft *feedTest) stored() config.Config {
	return config.Open(config.Options{Dir: ft.configDir, Home: ft.configDir}).Config()
}

// eventually waits until isIt reports true.
func eventually(t *testing.T, what string, isIt func() bool) {
	t.Helper()
	deadline := time.Now().Add(feedLimit)
	for !isIt() {
		if time.Now().After(deadline) {
			t.Fatalf("it did not happen: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// receive waits for a value.
func receive[T any](t *testing.T, what string, from <-chan T) T {
	t.Helper()
	select {
	case v := <-from:
		return v
	case <-time.After(feedLimit):
		t.Fatalf("it did not come: %s", what)
		panic("unreachable")
	}
}

// testPage is a client on /feed.
type testPage struct {
	t    *testing.T
	ws   *websocket.Conn
	seen []feedMessage // everything that was read
}

// open connects a page. It reads nothing.
func (ft *feedTest) open() *testPage {
	ft.Helper()
	ctx, cancel := context.WithTimeout(ft.Context(), feedLimit)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws://"+ft.srv.host+"/feed", &websocket.DialOptions{HTTPHeader: http.Header{
		"Origin": {ft.srv.Origin()}, "Cookie": {ft.srv.Cookie().String()},
	}})
	if err != nil {
		ft.Fatal(err)
	}
	ws.SetReadLimit(-1)
	ft.Cleanup(func() { ws.CloseNow() })
	return &testPage{t: ft.T, ws: ws}
}

// attached connects a page and reads its snapshot.
func (ft *feedTest) attached() *testPage {
	ft.Helper()
	p := ft.open()
	p.snapshot()
	return p
}

func (p *testPage) sendText(text string) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.t.Context(), feedLimit)
	defer cancel()
	if err := p.ws.Write(ctx, websocket.MessageText, []byte(text)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *testPage) send(commands ...feedMessage) {
	p.t.Helper()
	for _, command := range commands {
		p.sendText(string(encoded(p.t, command)))
	}
}

// read returns the next message, or the error that ended the connection.
func (p *testPage) read() (feedMessage, error) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.t.Context(), feedLimit)
	defer cancel()
	_, data, err := p.ws.Read(ctx)
	if ctx.Err() != nil {
		p.t.Fatalf("no message after\n%s", lines(p.t, p.seen))
	}
	if err != nil {
		return nil, err
	}
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		p.t.Fatal(err)
	}
	for _, event := range allEvents {
		if event.messageType() == head.Type {
			m := reflect.New(reflect.TypeOf(event))
			if err := json.Unmarshal(data, m.Interface()); err != nil {
				p.t.Fatal(err)
			}
			p.seen = append(p.seen, m.Elem().Interface().(feedMessage))
			return p.seen[len(p.seen)-1], nil
		}
	}
	p.t.Fatalf("%s is no event", data)
	return nil, nil
}

func (p *testPage) next() feedMessage {
	p.t.Helper()
	m, err := p.read()
	if err != nil {
		p.t.Fatalf("%v after\n%s", err, lines(p.t, p.seen))
	}
	return m
}

// timed reports whether m comes some time after its cause.
func timed(m any) bool {
	switch m.(type) {
	case statsEvent, transfersEndedEvent:
		return true
	default:
		return false
	}
}

// want compares the next messages. It skips the timed ones that it does not name.
func (p *testPage) want(events ...any) {
	p.t.Helper()
	var got []feedMessage
	for len(got) < len(events) {
		if m := p.next(); !timed(m) || timed(events[len(got)]) {
			got = append(got, m)
		}
	}
	want(p.t, got, events...)
}

// wantClosed reads the end of the connection.
func (p *testPage) wantClosed() {
	p.t.Helper()
	if m, err := p.read(); err == nil {
		p.t.Errorf("got %s after the last message", encoded(p.t, m))
	}
}

// snapshot reads the next messages, which must be from reset to resetEnd.
func (p *testPage) snapshot() []feedMessage {
	p.t.Helper()
	p.want(resetEvent{})
	out := []feedMessage{resetEvent{}}
	for out[len(out)-1] != (resetEndEvent{}) {
		out = append(out, p.next())
	}
	return out
}

// sync returns what comes before the answer to a command that is sent now,
// without the timed messages.
func (p *testPage) sync() []feedMessage {
	p.t.Helper()
	p.sendText(`{"type":"sync"}`)
	var out []feedMessage
	for {
		m := p.next()
		if m == (commandFailedEvent{Command: "sync", Reason: reasonInvalid}) {
			return out
		}
		if !timed(m) {
			out = append(out, m)
		}
	}
}

// refuses sends a command and wants no other answer than this one.
func (p *testPage) refuses(command feedMessage, reason string) {
	p.t.Helper()
	p.send(command)
	want(p.t, p.sync(), commandFailedEvent{Command: command.messageType(), Reason: reason})
}

// until skips messages up to one of type T for which isIt reports true. A nil
// isIt takes any.
func until[T feedMessage](p *testPage, isIt func(T) bool) T {
	p.t.Helper()
	for {
		if m, ok := p.next().(T); ok && (isIt == nil || isIt(m)) {
			return m
		}
	}
}

func hasItem(messages []feedMessage) bool {
	for _, m := range messages {
		switch m.(type) {
		case ownItemEvent, offerReceivedEvent, desktopFolderEvent, sessionStartedEvent, serverEvent, codeEvent,
			linkStateEvent, sessionEndedEvent:
			return true
		}
	}
	return false
}

func TestFeedMessageThatIsNotACommand(t *testing.T) {
	p := startFeed(t, nil).attached()
	for text, command := range map[string]string{
		`hello`: "", `[]`: "", `{}`: "", `{"type":7}`: "", ``: "",
		`{"type":"save","ids":["a"]}`:    "save",
		`{"type":"join","code":"48"}`:    "join",
		`{"type":"stop","id":"a"}`:       "stop",
		`{"type":"openLink","url":"/x"}`: "openLink",
	} {
		p.sendText(text)
		want(t, p.sync(), commandFailedEvent{Command: command, Reason: reasonInvalid})
	}
}

func TestFeedMessageAboveTheLimit(t *testing.T) {
	ft := startFeed(t, nil)
	p := ft.attached()
	ids := make([]string, 100_000)
	for i := range ids {
		ids[i] = fmt.Sprintf("%032x", i)
	}
	p.send(pullCommand{IDs: ids})
	want(t, p.sync())
	ctx, cancel := context.WithTimeout(t.Context(), feedLimit)
	defer cancel()
	_ = p.ws.Write(ctx, websocket.MessageText, []byte(strings.Repeat(" ", maxCommandSize+1)))
	p.wantClosed()
	ft.attached()
}

// Scenario "Full state on each connection" and "Second start during a reload".
func TestFeedStateOnConnecting(t *testing.T) {
	ft := startFeed(t, nil)
	first := ft.open()
	want(t, first.snapshot(), resetEvent{}, ft.cfg.info, pageValuesEvent{Values: map[string]string{}}, statsEvent{},
		settingsEvent{}, resetEndEvent{})
	first.ws.CloseNow()
	eventually(t, "end of the first connection", ft.noPage)

	problem := transfer.AddedProblem{AddedID: "x", Path: "/missing", Reason: transfer.ReasonRead}
	ft.emit(downloaded("a")...)
	ft.emit(problem)
	p := ft.open()
	got := p.snapshot()
	want(t, got[5:], offer("a"), received("a", transfer.StateDone), resetEndEvent{})
	p.want(problem)
	again := ft.open()
	want(t, again.snapshot()[5:], offer("a"), received("a", transfer.StateDone), resetEndEvent{})
	for _, m := range again.sync() {
		if _, ok := m.(addedProblemEvent); ok {
			t.Error("the problem came again")
		}
	}
}

func TestFeedTwoTabs(t *testing.T) {
	ft := startFeed(t, nil)
	first := ft.attached()
	second := ft.attached()
	first.want(detachedEvent{})
	first.wantClosed()
	ft.emit(ownFile("a"))
	second.want(ownFile("a"))

	third := ft.attached()
	second.want(detachedEvent{})
	second.wantClosed()
	third.send(setNameCommand{Name: "Ana"})
	third.want(settingsEvent{Name: "Ana"})
}

// A page that was replaced has no effect any more, also while its connection
// still ends.
func TestFeedCommandOfAReplacedPage(t *testing.T) {
	ft := startFeed(t, nil)
	first := ft.attached()
	ft.wait(func() { ft.page = nil }) // as connect does, but without detached
	first.send(quitCommand{}, setNameCommand{Name: "Ana"})
	second := ft.attached()
	first.send(setNameCommand{Name: "Bia"})
	// The answer comes when the feed has read the command before it.
	ctx, cancel := context.WithTimeout(t.Context(), feedLimit)
	defer cancel()
	if err := first.ws.Ping(first.ws.CloseRead(ctx)); err != nil {
		t.Fatal(err)
	}
	want(t, second.sync())
	var name string
	ft.wait(func() { name = ft.state.settings.Name })
	if name != "" || len(ft.quits) != 0 {
		t.Errorf("name = %q, %d quits", name, len(ft.quits))
	}
}

func TestPageQueue(t *testing.T) {
	p := &page{ready: make(chan struct{}, 1), progress: map[string]*list.Element{}}
	progress := func(id string, bytes int64) feedMessage { return progressEvent{ID: id, Bytes: bytes, Size: 100} }
	take := func(n int) (out []feedMessage) {
		for range n {
			m, _ := p.next()
			out = append(out, m)
		}
		return out
	}
	p.push(progress("a", 1), progress("b", 1), ownStateEvent{ID: "a"}, progress("a", 2))
	if n := p.push(progress("a", 3)); n != 3 {
		t.Errorf("%d messages wait", n)
	}
	want(t, take(1), progress("b", 1))
	p.push(progress("b", 2))
	want(t, take(3), ownStateEvent{ID: "a"}, progress("a", 3), progress("b", 2))
	if m, last := p.next(); m != nil || last {
		t.Errorf("got %v, %v from an empty queue", m, last)
	}
	p.push(progress("a", 4))
	p.finish(detachedEvent{})
	want(t, take(1), detachedEvent{})
	if m, last := p.next(); m != nil || !last {
		t.Errorf("got %v, %v at the end", m, last)
	}
}

func TestFeedPageIsStopped(t *testing.T) {
	const texts = 1000
	long := transfer.OwnItem{AddedID: "x", Kind: transfer.KindText, Text: strings.Repeat("a", 16_000)}
	// fill reports 16 MB of texts, more than the sockets hold, and progress.
	fill := func(ft *feedTest) {
		ft.emit(offer("file"), received("file", transfer.StateReceiving))
		for i := range texts {
			long.ID = fmt.Sprint(i)
			ft.emit(long, transfer.Progress{ID: "file", Bytes: int64(i), Size: texts})
		}
	}

	t.Run("no data for the limit", func(t *testing.T) {
		ft := startFeed(t, func(ft *feedTest) { ft.writeLimit = 500 * time.Millisecond })
		ft.open()
		fill(ft) // does not wait for the page
		eventually(t, "end of the connection", ft.noPage)
		got := ft.attached().seen
		if last := got[7]; last != (progressEvent{ID: "file", Bytes: texts - 1, Size: texts}) {
			t.Errorf("progress = %v", last)
		}
	})
	t.Run("too many messages wait", func(t *testing.T) {
		ft := startFeed(t, func(ft *feedTest) { ft.maxWaiting, ft.writeLimit = 100, time.Hour })
		ft.open()
		fill(ft)
		eventually(t, "end of the connection", ft.noPage)
		// The limit does not count the snapshot, or no page could ever connect.
		if n := len(ft.attached().seen); n < texts {
			t.Errorf("%d messages in the snapshot", n)
		}
	})
	t.Run("only the last progress", func(t *testing.T) {
		ft := startFeed(t, nil)
		p := ft.open()
		fill(ft)
		var count int
		until(p, func(m progressEvent) bool {
			count++
			return m.Bytes == texts-1
		})
		if count == texts {
			t.Error("no progress was left out")
		}
	})
}

func TestFeedInformationAboutTheApp(t *testing.T) {
	t.Run("this computer", func(t *testing.T) {
		server, err := config.ParseServer(func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		info := newDesktopInfo(server)
		if info.Platform != runtime.GOOS || info.Version != build.Version || info.ComputerName == "" ||
			info.SiteOrigin != "https://drop.lzart.com.br" {
			t.Errorf("info = %+v", info)
		}
	})
	t.Run("Windows", func(t *testing.T) {
		ft := startFeed(t, func(ft *feedTest) { ft.state.info.Platform = "windows" })
		p := ft.attached()
		info := p.seen[1].(desktopInfoEvent)
		if info.Platform != "windows" || info.Window != "app" || info.MenuEntry != nil {
			t.Errorf("info = %+v", info)
		}
		p.refuses(setMenuEntryCommand{On: true}, reasonUnsupported)
	})
	t.Run("Download folder changed", func(t *testing.T) {
		dir := t.TempDir()
		changed := false
		ft := startFeed(t, func(ft *feedTest) {
			ft.cfg.pickDownloadDir = func(context.Context) error {
				return ft.setDownloads(dir, true, true, func() { changed = true })
			}
			ft.cfg.resetDownloadDir = func(context.Context) error {
				return ft.setDownloads(filepath.Join(dir, "x"), false, false, func() {})
			}
		})
		p := ft.attached()
		p.send(pickDownloadDirCommand{})
		info := ft.cfg.info
		info.DownloadDir, info.DownloadDirSet = dir, true
		p.want(info)
		if !changed {
			t.Error("the sink did not learn of it")
		}
		eventually(t, "stored folder", func() bool { return ft.stored().DownloadDir == dir })
		p.send(resetDownloadDirCommand{})
		info.DownloadDir, info.DownloadDirSet, info.DownloadDirOK = filepath.Join(dir, "x"), false, false
		p.want(info)
		eventually(t, "folder of the system", func() bool { return ft.stored().DownloadDir == "" })
	})
	t.Run("New release", func(t *testing.T) {
		ft := startFeed(t, nil)
		p := ft.attached()
		server := rtc.Server{State: rtc.ServerConnected, ClientVersion: build.ClientVersion + 1}
		ft.emit(server, server)
		info := ft.cfg.info
		info.UpdateLink = ft.cfg.server.AppDownloadLink(runtime.GOOS)
		p.want(info, server, server)
		server.ClientVersion = build.ClientVersion - 1
		ft.emit(rtc.Server{State: rtc.ServerDisconnected}, server)
		p.want(rtc.Server{State: rtc.ServerDisconnected}, ft.cfg.info, server)
	})
	t.Run("Menu entry", func(t *testing.T) {
		result := make(chan error, 2)
		ft := startFeed(t, func(ft *feedTest) {
			ft.cfg.setMenuEntry = func(context.Context, bool) error { return <-result }
		})
		p := ft.attached()
		result <- nil
		p.send(setMenuEntryCommand{On: true})
		info, on := ft.cfg.info, true
		info.MenuEntry = &on
		p.want(info)
		result <- errors.New("read-only")
		p.send(setMenuEntryCommand{})
		p.want(commandFailedEvent{Command: "setMenuEntry", Reason: reasonSystem})
	})
}
