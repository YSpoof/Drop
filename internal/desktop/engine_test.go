package desktop

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/transfer"
)

// feedPair is two apps with their pages, which can make a session.
type feedPair struct {
	*testing.T
	host, guest         *feedTest
	hostPage, guestPage *testPage
	signaling           func(*feedTest)
}

func startPair(t *testing.T, edit func(host, guest *feedTest)) *feedPair {
	t.Helper()
	checkGoroutines(t)
	fp := &feedPair{T: t, signaling: withSignaling(t)}
	fp.host = startFeedIn(t, t.TempDir(), t.TempDir(), fp.signaling)
	fp.guest = startFeedIn(t, t.TempDir(), t.TempDir(), fp.signaling)
	if edit != nil {
		edit(fp.host, fp.guest)
	}
	fp.hostPage, fp.guestPage = fp.host.attached(), fp.guest.attached()
	return fp
}

func linkOpen(e linkStateEvent) bool { return e.State == rtc.LinkConnected }

// connect starts a session and returns what each side learns of the other.
func (fp *feedPair) connect() (toHost, toGuest linkStateEvent) {
	fp.Helper()
	fp.hostPage.send(hostCommand{})
	fp.guestPage.send(joinCommand{Code: until[codeEvent](fp.hostPage, nil).Code})
	return until(fp.hostPage, linkOpen), until(fp.guestPage, linkOpen)
}

// writeFile creates a file to send and returns its path.
func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A file and a text go from the page of one app to that of another one.
func TestFeedWholeTransfer(t *testing.T) {
	fp := startPair(t, nil)
	host, guest := fp.hostPage, fp.guestPage
	content := strings.Repeat("0123456789abcdef", 1<<16) // 1 MiB
	fp.host.addFile(writeFile(t, "a+b ç.bin", content))
	own := until[ownItemEvent](host, nil)
	fp.connect()

	offered := until[offerReceivedEvent](guest, nil)
	if offered.Name != "a+b ç.bin" || *offered.Size != int64(len(content)) {
		t.Errorf("offer = %+v", offered)
	}
	guest.send(pullCommand{IDs: []string{offered.ID}})
	done := until(guest, func(e receivedStateEvent) bool { return e.State == transfer.StateDone })
	stored, err := os.ReadFile(filepath.Join(fp.guest.downloads, done.SavedAs))
	if err != nil || string(stored) != content {
		t.Errorf("%d bytes stored as %q, %v", len(stored), done.SavedAs, err)
	}
	until(host, func(e ownStateEvent) bool { return e.ID == own.ID && e.State == transfer.StateDelivered })

	// A text does not count, neither in the totals nor in transfersEnded.
	host.send(addTextCommand{Text: "Oi"})
	if text := until[offerReceivedEvent](guest, nil); text.Kind != transfer.KindText || text.Text != "Oi" {
		t.Errorf("text = %+v", text)
	}
	size := int64(len(content))
	sent, got := config.TransferStats{UploadFiles: 1, UploadBytes: size}, config.TransferStats{DownloadFiles: 1, DownloadBytes: size}
	wantSeen := func(p *testPage, wanted feedMessage) {
		t.Helper()
		for !slices.Contains(p.seen, wanted) {
			p.next()
		}
	}
	fp.host.pass(quietTime)
	fp.guest.pass(quietTime)
	wantSeen(host, statsEvent(sent))
	wantSeen(guest, statsEvent(got))
	wantSeen(host, transfersEndedEvent{Delivered: 1})
	wantSeen(guest, transfersEndedEvent{Received: 1})

	guest.send(endCommand{})
	for _, p := range []*testPage{host, guest} {
		if e := until[sessionEndedEvent](p, nil); e.Outcome != rtc.OutcomeEnded {
			t.Errorf("end = %+v", e)
		}
	}
	// Scenario "Next session with another device": nothing is offered again.
	host.send(clearCommand{})
	guest.send(clearCommand{})
	if hasItem(append(host.sync(), guest.sync()...)[1:]) {
		t.Error("the lists are not empty")
	}
	fp.connect()
	host.send(addTextCommand{Text: "last"})
	if e := until[offerReceivedEvent](guest, nil); e.Text != "last" {
		t.Errorf("offer from the earlier session: %+v", e)
	}

	fp.host.end()
	if e := until[sessionEndedEvent](guest, nil); e.Outcome != rtc.OutcomeEnded {
		t.Errorf("end = %+v", e)
	}
	fp.guest.end()
	for ft, totals := range map[*feedTest]config.TransferStats{fp.host: sent, fp.guest: got} {
		if stored := ft.stored().TransferStats; stored != totals {
			t.Errorf("stored totals = %+v, want %+v", stored, totals)
		}
	}
}

// Requirement "Statistics".
func TestFeedStatistics(t *testing.T) {
	const size = 10 << 20
	fp := startPair(t, nil)
	fp.host.addFile(writeFile(t, "a.bin", strings.Repeat("a", size)))
	fp.connect()
	id := until[offerReceivedEvent](fp.guestPage, nil).ID

	// Scenario "File received while the page reloads".
	fp.guestPage.send(pullCommand{IDs: []string{id}})
	until(fp.guestPage, func(e receivedStateEvent) bool { return e.State == transfer.StatePulled })
	fp.guestPage.ws.CloseNow()
	until(fp.hostPage, func(e ownStateEvent) bool { return e.State == transfer.StateDelivered })
	want := config.TransferStats{DownloadFiles: 1, DownloadBytes: size}
	eventually(t, "stored totals", func() bool { return fp.guest.stored().TransferStats == want })
	page := fp.guest.attached()
	if !slices.Contains(page.seen, feedMessage(statsEvent(want))) {
		t.Errorf("got\n%s", lines(t, page.seen))
	}

	// Scenario "Peer restarted".
	fp.guest.end()
	until[sessionEndedEvent](fp.hostPage, nil)
	again := startFeedIn(t, fp.guest.configDir, fp.guest.downloads, fp.signaling)
	page = again.attached()
	fp.guest, fp.guestPage = again, page
	fp.connect()
	offered := until[offerReceivedEvent](page, nil)
	until(page, func(e receivedStateEvent) bool { return e.ID == offered.ID && e.State == transfer.StateDone })
	until(fp.hostPage, func(e ownStateEvent) bool { return e.State == transfer.StateDelivered })
	sent := statsEvent{UploadFiles: 1, UploadBytes: size}
	if got := fp.host.attached().seen[3]; got != sent {
		t.Errorf("stats of the sender = %+v", got)
	}
	if got := again.attached(); got.seen[3] != statsEvent(want) {
		t.Errorf("stats of the receiver = %+v", got.seen[3])
	} else {
		// Scenario "Reset".
		got.send(resetStatsCommand{})
		until(got, func(e statsEvent) bool { return e == statsEvent{} })
	}
	eventually(t, "reset totals", func() bool { return again.stored().TransferStats == config.TransferStats{} })
}

// Requirement "Same-network mark".
func TestFeedSameNetworkMark(t *testing.T) {
	address := func(text string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, text) }
	}
	for _, tt := range []struct {
		name        string
		host, guest http.HandlerFunc
		lan         bool
	}{
		{"same address", address("8.8.8.8"), address("8.8.8.8\n"), true},
		{"other address", address("8.8.8.8"), address("8.8.4.4"), false},
		{"nonsense", address("<html>8.8.8.8</html>"), address("<html>8.8.8.8</html>"), false},
		{"no answer", address("8.8.8.8"), func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var asked atomic.Int32
			serve := func(handler http.HandlerFunc) string {
				service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					asked.Add(1)
					handler(w, r)
				}))
				t.Cleanup(service.Close)
				return service.URL
			}
			hostService, guestService := serve(tt.host), serve(tt.guest)
			fp := startPair(t, func(host, guest *feedTest) {
				host.wait(func() { host.cfg.addressService = hostService })
				guest.wait(func() {
					guest.cfg.addressService = guestService
					if tt.name == "no answer" {
						guest.addressLimit = 200 * time.Millisecond
					}
				})
			})
			toHost, toGuest := fp.connect()
			for _, e := range []linkStateEvent{toHost, toGuest} {
				if e.LAN == nil || *e.LAN != tt.lan {
					t.Errorf("link = %s", encoded(t, e))
				}
			}
			if !tt.lan {
				return
			}
			// The address is asked for again before the next connection.
			fp.hostPage.send(endCommand{})
			until[sessionEndedEvent](fp.hostPage, nil)
			until[sessionEndedEvent](fp.guestPage, nil)
			before := asked.Load()
			fp.connect()
			if n := asked.Load() - before; n != 2 {
				t.Errorf("asked %d times for a session", n)
			}
		})
	}
}

// Requirement "Settings of the feed", and "Default device name" of session-feed.
func TestFeedDeviceName(t *testing.T) {
	long := strings.Repeat("ção ", 5000)
	fp := startPair(t, nil)
	cli := config.Open(config.Options{Dir: fp.guest.configDir, Home: fp.guest.configDir})
	if err := cli.Update(func(cfg *config.Config) { cfg.DeviceName = "Notebook da Ana" }); err != nil {
		t.Fatal(err)
	}
	fp.guest.end()
	fp.guest = startFeedIn(t, fp.guest.configDir, fp.guest.downloads, fp.signaling)
	fp.guestPage = fp.guest.attached()
	if got := fp.guestPage.seen[4]; got != (settingsEvent{Name: "Notebook da Ana"}) {
		t.Errorf("settings = %+v", got)
	}
	names := func(host, guest string) {
		t.Helper()
		toHost, toGuest := fp.connect()
		if toHost.PeerName != guest || toGuest.PeerName != host {
			t.Errorf("names = %q and %q, want %q and %q", toGuest.PeerName, toHost.PeerName, host, guest)
		}
		fp.guestPage.send(endCommand{})
		until[sessionEndedEvent](fp.hostPage, nil)
		until[sessionEndedEvent](fp.guestPage, nil)
	}
	names("notebook-ana", "Notebook da Ana")

	fp.hostPage.send(setNameCommand{Name: long})
	fp.guestPage.send(setNameCommand{Name: ""})
	if got := until[settingsEvent](fp.hostPage, nil); got.Name != long {
		t.Errorf("a name of %d bytes became one of %d", len(long), len(got.Name))
	}
	names(strings.TrimSpace(long[:len("ção ")*10]), "notebook-ana")
}

// The whole app without a window: the page ends it.
func TestAppWithAFeed(t *testing.T) {
	checkGoroutines(t)
	server := withSignaling(t)
	dir, downloads := t.TempDir(), t.TempDir()
	peer := startFeedIn(t, t.TempDir(), t.TempDir(), server)
	peerPage := peer.attached()

	ta := newTestApp(t)
	mux := http.NewServeMux()
	var srv *Server
	ta.replace("listen", func(_ context.Context, a *app) error {
		var err error
		if srv, err = NewServer(mux, a.log); err != nil {
			return err
		}
		go srv.Serve()
		a.atEnd(func(e *ends) { e.closeServer = func() { srv.Shutdown(context.Background()) } })
		return nil
	})
	sink, err := transfer.NewFileSink(downloads, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	client := &feedTest{T: t}
	ta.replace("engine", func(_ context.Context, a *app) error {
		client.feed = a.startFeed(mux, feedConfig{
			store: config.Open(config.Options{Dir: dir, Home: dir}), server: peer.cfg.server,
			addressService: peer.cfg.addressService, info: peer.cfg.info, sink: sink,
			prepareDownloads: func(context.Context) error { return nil },
		})
		return nil
	})
	last := make(chan feedMessage, 1)
	ta.replace("show", func(context.Context, *app) error {
		client.srv = srv
		page := client.attached()
		page.send(hostCommand{})
		peerPage.send(joinCommand{Code: until[codeEvent](page, nil).Code})
		until(page, linkOpen)
		until(peerPage, linkOpen)
		page.send(setNameCommand{Name: "Ana"}, quitCommand{})
		go func() {
			for {
				if _, err := page.read(); err != nil {
					last <- page.seen[len(page.seen)-1]
					return
				}
			}
		}()
		return nil
	})
	if code := ta.run(t.Context()); code != 0 {
		t.Errorf("code = %d", code)
	}
	if m := receive(t, "end of the connection", last); m != (quittingEvent{}) {
		t.Errorf("the page got last %s", encoded(t, m))
	}
	if e := until[sessionEndedEvent](peerPage, nil); e.Outcome != rtc.OutcomeEnded {
		t.Errorf("the peer got %+v", e)
	}
	client.configDir = dir
	if name := client.stored().DeviceName; name != "Ana" {
		t.Errorf("stored name = %q", name)
	}
	if log := ta.log(t, logName); strings.Contains(log, slog.LevelWarn.String()) {
		t.Errorf("log = %s", log)
	}
}
