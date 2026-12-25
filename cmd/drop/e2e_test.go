package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"drop/internal/build"
	"drop/internal/config"
	"drop/internal/signaling"
	"drop/internal/text"
	"drop/internal/tui"
)

// network is a signaling server and an address service.
type network struct{ server, ipService string }

func startNetwork(t *testing.T) network {
	t.Helper()
	server := signaling.NewServer(signaling.NewHub(signaling.HubConfig{
		Version: "test", ClientVersion: build.ClientVersion,
		// An empty list would make the hub name its default server.
		ICEServers: []signaling.ICEServer{{URLs: []string{}}},
	}), signaling.ServerOptions{})
	ctx, stop := context.WithCancel(context.Background())
	var running sync.WaitGroup
	running.Go(func() { server.Run(ctx) })
	web := httptest.NewServer(server)
	ipService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, publicAddress)
	}))
	t.Cleanup(func() {
		stop()
		running.Wait()
		web.Close()
		ipService.Close()
	})
	return network{server: webSocketAddress(web), ipService: ipService.URL}
}

func webSocketAddress(server *httptest.Server) string {
	return "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
}

// withoutSignals returns the network for a device that can pair and never gets
// a link: its signals are lost.
func (n network) withoutSignals(t *testing.T) network {
	t.Helper()
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer client.CloseNow()
		server, _, err := websocket.Dial(r.Context(), n.server, nil)
		if err != nil {
			return
		}
		defer server.CloseNow()
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		forward := func(from, to *websocket.Conn) {
			defer cancel()
			for {
				kind, data, err := from.Read(ctx)
				if err != nil {
					return
				}
				if !bytes.Contains(data, []byte(`"type":"signal"`)) && to.Write(ctx, kind, data) != nil {
					return
				}
			}
		}
		var back sync.WaitGroup
		back.Go(func() { forward(server, client) })
		forward(client, server)
		back.Wait()
	}))
	t.Cleanup(relay.Close)
	return network{server: webSocketAddress(relay), ipService: n.ipService}
}

// program is a run of the whole program in quick mode, as on a device of its
// own.
type program struct {
	name           string
	downloads      string
	config         config.Options
	stdout, stderr *output
	leave          context.CancelFunc
	ended          chan struct{}
	// Read these only after ended is closed.
	code    int
	session *session
}

func (n network) start(t *testing.T, name string, args ...string) *program {
	t.Helper()
	return n.startIn(t, t.TempDir(), name, args...)
}

// startIn is start with a download folder.
func (n network) startIn(t *testing.T, downloads, name string, args ...string) *program {
	t.Helper()
	p := &program{
		name:      name,
		downloads: downloads,
		stdout:    &output{written: make(chan struct{}, 1)},
		stderr:    &output{written: make(chan struct{}, 1)},
		ended:     make(chan struct{}),
	}
	env := map[string]string{"DROP_WS_URL": n.server}
	p.config = config.Options{
		Dir: t.TempDir(), Home: t.TempDir(),
		Getenv:   func(name string) string { return env[name] },
		Hostname: func() (string, error) { return name, nil },
	}
	quick := func(ctx context.Context, l launch) error {
		create := newSessions(l, n.ipService)
		return quickMode(ctx, l, func(dir string, emit func(tui.Event)) tui.Session {
			p.session = create(dir, emit).(*session)
			return p.session
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.leave = cancel
	go func() {
		defer close(p.ended)
		p.code = run(ctx, append([]string{"--quick", "--out", p.downloads}, args...), strings.NewReader(""), p.stdout, p.stderr,
			deps{isTerminal: isTerminal, stat: os.Stat, config: p.config, quick: quick})
	}()
	t.Cleanup(func() {
		cancel()
		<-p.ended
		if p.session != nil {
			<-p.session.released // Its folders are deleted next.
		}
		if t.Failed() {
			t.Logf("%s:\nstdout:\n%s\nstderr:\n%s", p.name, p.stdout, p.stderr)
		}
	})
	return p
}

// await waits until the stream matches the pattern, and returns its first group.
func (p *program) await(t *testing.T, stream *output, pattern string) string {
	t.Helper()
	limit := time.After(waitLimit)
	for {
		if match := regexp.MustCompile("(?m)" + pattern).FindStringSubmatch(stream.String()); match != nil {
			return match[len(match)-1]
		}
		select {
		case <-stream.written:
		case <-limit:
			t.Fatalf("%s does not print %q", p.name, pattern)
		}
	}
}

// awaitCode returns the code of a host.
func (p *program) awaitCode(t *testing.T) string {
	t.Helper()
	return p.await(t, p.stdout, `^Código: (\d{4})\n`)
}

func (p *program) awaitReceived(t *testing.T, name string) {
	t.Helper()
	p.await(t, p.stdout, "^"+regexp.QuoteMeta("Recebido: "+name+" ("))
}

func (p *program) expectExit(t *testing.T, want int) {
	t.Helper()
	select {
	case <-p.ended:
	case <-time.After(waitLimit):
		t.Fatalf("%s does not end", p.name)
	}
	if p.code != want {
		t.Errorf("exit code of %s = %d, want %d", p.name, p.code, want)
	}
}

// expectNoErrors fails when a program printed a problem.
func expectNoErrors(t *testing.T, programs ...*program) {
	t.Helper()
	for _, p := range programs {
		if stderr := p.stderr.String(); stderr != "" {
			t.Errorf("stderr of %s = %q", p.name, stderr)
		}
	}
}

func (p *program) expectFile(t *testing.T, name string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(p.downloads, filepath.FromSlash(name)))
	if err != nil {
		t.Error(err)
	} else if !bytes.Equal(got, want) {
		t.Errorf("%s has other content (%d bytes, want %d)", name, len(got), len(want))
	}
}

func (p *program) expectTotals(t *testing.T, want config.TransferStats) {
	t.Helper()
	if got := config.Open(p.config).Config().TransferStats; got != want {
		t.Errorf("totals of %s = %+v, want %+v", p.name, got, want)
	}
}

func randomContent(size int) []byte {
	content := make([]byte, size)
	rand.Read(content)
	return content
}

func writeFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

// largeFile returns the path of a file named large, which takes no space on the
// disk. Its transfer is far from complete when a test ends it.
func largeFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "large")
	writeFile(t, path, nil)
	if err := os.Truncate(path, 512<<20); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEndToEndFile(t *testing.T) {
	t.Parallel()
	n := startNetwork(t)
	content := randomContent(3 << 20)
	path := filepath.Join(t.TempDir(), "a.bin")
	writeFile(t, path, content)

	host := n.start(t, "host", "--host", path)
	guest := n.start(t, "guest", "--code", host.awaitCode(t))
	host.expectExit(t, 0)
	guest.expectExit(t, 0)
	expectNoErrors(t, host, guest)
	guest.expectFile(t, "a.bin", content)
	size := int64(len(content))
	host.expectTotals(t, config.TransferStats{UploadFiles: 1, UploadBytes: size})
	guest.expectTotals(t, config.TransferStats{DownloadFiles: 1, DownloadBytes: size})
}

// Both sides send a file. The guest has that of the host already and confirms it
// at once, while the host still looks for the file of the guest: its download
// folder is full of files that could be that one.
func TestEndToEndBothSend(t *testing.T) {
	t.Parallel()
	n := startNetwork(t)
	hostFile, guestFile := filepath.Join(t.TempDir(), "a.bin"), filepath.Join(t.TempDir(), "b.bin")
	content := randomContent(100_000)
	writeFile(t, hostFile, content)
	writeFile(t, guestFile, content)
	info, err := os.Stat(hostFile)
	if err != nil {
		t.Fatal(err)
	}
	guestDownloads, hostDownloads := t.TempDir(), t.TempDir()
	held := filepath.Join(guestDownloads, "a.bin")
	writeFile(t, held, content)
	if err := os.Chtimes(held, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	const others = 5000
	writeFile(t, filepath.Join(hostDownloads, "b.bin"), nil)
	for i := 1; i < others; i++ {
		writeFile(t, filepath.Join(hostDownloads, fmt.Sprintf("b (%d).bin", i)), nil)
	}

	host := n.startIn(t, hostDownloads, "host", "--host", hostFile)
	guest := n.startIn(t, guestDownloads, "guest", "--code", host.awaitCode(t), guestFile)
	host.expectExit(t, 0)
	guest.expectExit(t, 0)
	expectNoErrors(t, host, guest)
	host.expectFile(t, fmt.Sprintf("b (%d).bin", others), content)
	host.expectTotals(t, config.TransferStats{DownloadFiles: 1, DownloadBytes: int64(len(content))})
}

// Requirement "Command-line paths", scenario "Folder argument".
func TestEndToEndFolder(t *testing.T) {
	t.Parallel()
	n := startNetwork(t)
	folder := filepath.Join(t.TempDir(), "photos")
	if err := os.MkdirAll(filepath.Join(folder, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	add := func(name string) {
		files[name] = randomContent(100_000)
		writeFile(t, filepath.Join(filepath.Dir(folder), filepath.FromSlash(name)), files[name])
	}
	add("photos/a.jpg")
	add("photos/sub/b.jpg")

	host := n.start(t, "host", "--host", folder)
	guest := n.start(t, "guest", "--code", host.awaitCode(t))
	guest.awaitReceived(t, "photos/a.jpg")
	guest.awaitReceived(t, "photos/sub/b.jpg")
	add("photos/sub/c.jpg")
	guest.awaitReceived(t, "photos/sub/c.jpg")
	host.leave()
	host.expectExit(t, 0)
	guest.expectExit(t, 0)
	expectNoErrors(t, host, guest)
	for name, content := range files {
		guest.expectFile(t, name, content)
	}
}

// Requirement "Exit codes", scenario "Peer leaves before the end".
func TestEndToEndReceiverLeavesEarly(t *testing.T) {
	t.Parallel()
	n := startNetwork(t)
	host := n.start(t, "host", "--host", largeFile(t))
	guest := n.start(t, "guest", "--code", host.awaitCode(t))
	host.await(t, host.stdout, "^Enviando: large$")
	guest.leave()
	guest.expectExit(t, 0)
	host.expectExit(t, 1)
	host.await(t, host.stderr, "^"+regexp.QuoteMeta(text.ErrorLine(text.NotDelivered(1)))+"$")
}

// A download that failed is tried again when its sender takes the file back and
// offers it once more.
func TestEndToEndOfferedAgainAfterAFailure(t *testing.T) {
	t.Parallel()
	n := startNetwork(t)
	dir := t.TempDir()
	folder := filepath.Join(dir, "photos")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	content := randomContent(100_000)
	path, away := filepath.Join(folder, "a.jpg"), filepath.Join(dir, "a.jpg")
	writeFile(t, path, content)

	rename := func(from, to string) {
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}

	// The folder of the file cannot be created where a file has its name.
	downloads := t.TempDir()
	obstacle := filepath.Join(downloads, "photos")
	writeFile(t, obstacle, nil)
	host := n.start(t, "host", "--host", folder)
	guest := n.startIn(t, downloads, "guest", "--code", host.awaitCode(t))
	guest.await(t, guest.stderr, "^"+regexp.QuoteMeta(text.DownloadFailed("photos/a.jpg", text.FailReason("write")))+"$")
	if err := os.Remove(obstacle); err != nil {
		t.Fatal(err)
	}
	rename(path, away)
	// When a later file has arrived, the host has noticed that this one is gone.
	writeFile(t, filepath.Join(folder, "b.jpg"), content)
	guest.awaitReceived(t, "photos/b.jpg")
	rename(away, path)
	guest.awaitReceived(t, "photos/a.jpg")
	host.leave()
	host.expectExit(t, 0)
	guest.expectExit(t, 0)
	guest.expectFile(t, "photos/a.jpg", content)
}

// Requirement "Failed first connection", scenarios "Host in quick mode" and
// "Guest in quick mode". It takes the 30 seconds after which a guest gives up,
// so go test -short leaves it out.
func TestEndToEndFirstGuestWithoutALink(t *testing.T) {
	if testing.Short() {
		t.Skip("takes 30 seconds")
	}
	t.Parallel()
	n := startNetwork(t)
	content := randomContent(100_000)
	path := filepath.Join(t.TempDir(), "a.bin")
	writeFile(t, path, content)

	host := n.start(t, "host", "--host", path)
	code := host.awaitCode(t)
	blocked := n.withoutSignals(t).start(t, "blocked guest", "--code", code)
	blocked.expectExit(t, 1)
	blocked.await(t, blocked.stderr, "^"+regexp.QuoteMeta(text.ErrorLine(text.SessionEnded(tui.OutcomeUnreachable)))+"$")
	host.await(t, host.stderr, "^"+regexp.QuoteMeta(text.WaitingReason(tui.OutcomeUnreachable))+"$")

	guest := n.start(t, "guest", "--code", code)
	guest.expectExit(t, 0)
	guest.expectFile(t, "a.bin", content)
	host.expectExit(t, 0)
}

// session returns a session of a device of its own, without a user interface.
func (n network) session(t *testing.T) (*session, <-chan tui.Event) {
	t.Helper()
	events := make(chan tui.Event, 100_000)
	return n.sessionTo(t, func(e tui.Event) { events <- e }), events
}

func (n network) sessionTo(t *testing.T, emit func(tui.Event)) *session {
	t.Helper()
	server, err := config.ParseServer(func(string) string { return n.server })
	if err != nil {
		t.Fatal(err)
	}
	l := newRig(t, options{}).launch
	l.server = server
	s := newSessions(l, n.ipService)(l.downloadDir, emit).(*session)
	t.Cleanup(func() {
		if s.link != nil {
			s.link.End()
			<-s.link.Done()
		}
		s.Close()
	})
	return s
}

// expectEnd ends a session, which has to be over before waitLimit, and expects
// its last event.
func expectEnd(t *testing.T, s *session, events <-chan tui.Event) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	s.End(ctx)
	if ctx.Err() != nil {
		t.Fatal("the session does not end")
	}
	var last tui.Event
	for len(events) > 0 {
		last = <-events
	}
	if want := ended(tui.OutcomeEnded); last != want {
		t.Errorf("last event %#v, want %#v", last, want)
	}
}

// wait waits until reached yields a value or is closed.
func wait(t *testing.T, what string, reached <-chan struct{}) {
	t.Helper()
	select {
	case <-reached:
	case <-time.After(waitLimit):
		t.Fatal("no " + what)
	}
}

// silentServer accepts connections and never answers. It reports each one.
func silentServer(t *testing.T) (address string, reached <-chan struct{}) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan struct{}, 100)
	var conns []net.Conn
	var accepting sync.WaitGroup
	accepting.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conns = append(conns, conn)
			accepted <- struct{}{}
		}
	})
	t.Cleanup(func() {
		listener.Close()
		accepting.Wait()
		for _, conn := range conns {
			conn.Close()
		}
	})
	return listener.Addr().String(), accepted
}

// The outcome is that of the user, so nothing ran into its own time limit.
func TestEndToEndEndWhileConnecting(t *testing.T) {
	t.Parallel()
	t.Run("dial", func(t *testing.T) {
		n := startNetwork(t)
		address, reached := silentServer(t)
		n.server = "ws://" + address + "/ws"
		s, events := n.session(t)
		s.Host()
		wait(t, "dial", reached)
		expectEnd(t, s, events)
	})
	t.Run("hello", func(t *testing.T) {
		n := startNetwork(t)
		address, reached := silentServer(t)
		n.ipService = "http://" + address
		s, events := n.session(t)
		s.Host()
		wait(t, "request for the public address", reached)
		expectEnd(t, s, events)
	})
}

// A peer that has stopped reading cannot hold up the user who leaves.
func TestEndToEndEndDuringAStalledTransfer(t *testing.T) {
	t.Parallel()
	n := startNetwork(t)
	stalled, release := make(chan struct{}), make(chan struct{})
	guest := n.sessionTo(t, func(e tui.Event) {
		if e, ok := e.(tui.ReceivedStateEvent); ok && e.State == tui.ReceivedReceiving {
			close(stalled)
			<-release // This stops the engine of the guest.
		}
	})
	defer close(release)
	host, hostEvents := n.session(t)
	host.AddFile(largeFile(t))
	host.Host()
	guest.SetAutoDownload(true)
	guest.Join(awaitEvent(t, hostEvents, func(tui.CodeEvent) bool { return true }).Code)
	wait(t, "stalled transfer", stalled)

	ctx, cancel := context.WithTimeout(t.Context(), quickEndLimit)
	defer cancel()
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		host.End(ctx)
	}()
	wait(t, "return of End", returned)
	// It can be back before everything is released, and then says nothing more.
	seen := len(hostEvents)
	wait(t, "end of the session", host.released)
	if got := len(hostEvents); got != seen {
		t.Errorf("%d events after the end", got-seen)
	}
}

// The commands that quick mode does not use, and the end of a host.
func TestEndToEndCommands(t *testing.T) {
	t.Parallel()
	n := startNetwork(t)
	host, hostEvents := n.session(t)
	guest, guestEvents := n.session(t)

	dir := t.TempDir()
	added := map[string]string{} // by name
	for _, name := range []string{"pulled", "dismissed", "removed"} {
		writeFile(t, filepath.Join(dir, name), []byte(name))
		added[name] = host.AddFile(filepath.Join(dir, name))
	}
	added["large"] = host.AddFile(largeFile(t))
	host.Host()
	code := awaitEvent(t, hostEvents, func(tui.CodeEvent) bool { return true }).Code
	guest.Join(code)
	offers := map[string]string{}
	for range added {
		e := awaitEvent(t, guestEvents, func(tui.OfferReceivedEvent) bool { return true })
		offers[e.Name] = e.ID
	}

	guest.Pull(offers["pulled"])
	awaitEvent(t, guestEvents, func(e tui.ReceivedStateEvent) bool {
		return e.ID == offers["pulled"] && e.State == tui.ReceivedDone && e.SavedAs == "pulled"
	})
	guest.Pull(offers["large"])
	awaitEvent(t, guestEvents, func(e tui.ReceivedStateEvent) bool {
		return e.ID == offers["large"] && e.State == tui.ReceivedReceiving
	})
	guest.Stop(offers["large"])
	awaitEvent(t, guestEvents, func(e tui.ReceivedStateEvent) bool {
		return e.ID == offers["large"] && e.State == tui.ReceivedAvailable
	})
	awaitEvent(t, hostEvents, func(e tui.OwnStateEvent) bool {
		return e.AddedID == added["large"] && e.State == tui.OwnOffered
	})
	guest.Dismiss(offers["dismissed"])
	awaitEvent(t, hostEvents, func(e tui.OwnStateEvent) bool {
		return e.AddedID == added["dismissed"] && e.State == tui.OwnDeclined
	})
	host.Remove(added["removed"])
	awaitEvent(t, guestEvents, func(e tui.OfferRemovedEvent) bool { return e.ID == offers["removed"] })

	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	host.End(ctx)
	awaitEvent(t, guestEvents, func(e tui.SessionEndedEvent) bool { return e.Outcome == tui.OutcomeEnded })
	guest.End(ctx)

	// Requirement "Waiting screen", scenario "Code given up".
	late, lateEvents := n.session(t)
	late.Join(code)
	awaitEvent(t, lateEvents, func(e tui.SessionEndedEvent) bool {
		return e.Outcome == tui.OutcomeJoinFailed && e.Reason == signaling.JoinInvalid
	})
	late.End(ctx)
}

// awaitEvent returns the next event of type E that matches, and drops those
// before it.
func awaitEvent[E any](t *testing.T, events <-chan tui.Event, match func(E) bool) E {
	t.Helper()
	limit := time.After(waitLimit)
	for {
		select {
		case e := <-events:
			if e, ok := e.(E); ok && match(e) {
				return e
			}
		case <-limit:
			var none E
			t.Fatalf("no matching %T", none)
		}
	}
}
