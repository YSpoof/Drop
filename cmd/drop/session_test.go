package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"drop/internal/build"
	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/text"
	"drop/internal/transfer"
	"drop/internal/tui"
)

const (
	// waitLimit is how long a test waits for one thing. A busy computer needs
	// long for some of them.
	waitLimit = 3 * time.Minute
	// publicAddress is what the stand-in for the address service answers.
	publicAddress = "203.0.113.7"
)

// newTestSession returns a session without a link, which reports to emit.
func newTestSession(t *testing.T, downloadDir string, emit func(tui.Event)) *session {
	t.Helper()
	l := newRig(t, options{}).launch
	s := newSessions(l, "")(downloadDir, emit).(*session)
	t.Cleanup(s.Close)
	return s
}

// next returns the next event, which has to come.
func next(t *testing.T, events <-chan tui.Event) tui.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	select {
	case e := <-events:
		return e
	case <-ctx.Done():
		t.Fatal("no event")
		return nil
	}
}

func TestTranslate(t *testing.T) {
	for _, tt := range []struct {
		from transfer.Event
		want tui.Event
	}{
		{rtc.Server{State: rtc.ServerConnected, ClientVersion: 2, Version: "v"}, tui.ServerEvent{Connected: true, ClientVersion: 2, Version: "v"}},
		{rtc.Server{State: rtc.ServerDisconnected}, tui.ServerEvent{}},
		{rtc.Code{Code: "4821"}, tui.CodeEvent{Code: "4821"}},
		{rtc.JoinFailed{Reason: signaling.JoinAway}, nil},
		{transfer.LinkOpened{DeviceID: "d"}, nil},
		{transfer.LinkEnded{}, nil},
		{transfer.OffersEnded{}, tui.OffersEndedEvent{}},
		{
			rtc.LinkState{State: rtc.LinkConnected, DeviceID: "d", PeerName: "n", LAN: true, Peer: transfer.PeerNew},
			tui.LinkStateEvent{State: tui.LinkConnected, DeviceID: "d", PeerName: "n", LAN: true, Peer: "new"},
		},
		{
			rtc.LinkState{State: rtc.LinkWaiting, Reason: rtc.ReasonUpdateNeeded, PeerVersion: 3},
			tui.LinkStateEvent{State: tui.LinkWaiting, Reason: tui.OutcomeUpdateNeeded, PeerVersion: 3},
		},
		{
			rtc.SessionEnded{Outcome: rtc.OutcomeJoinFailed, Reason: signaling.JoinRateLimited, RetryAfter: 60, PeerVersion: 3},
			tui.SessionEndedEvent{Outcome: tui.OutcomeJoinFailed, Reason: "rateLimited", RetryAfter: 60, PeerVersion: 3},
		},
		{
			transfer.OwnItem{ID: "1", AddedID: "a", Kind: transfer.KindFile, Name: "n", Size: 5, Text: "t"},
			tui.OwnItemEvent{ID: "1", AddedID: "a", Kind: tui.KindFile, Name: "n", Size: 5, Text: "t"},
		},
		{transfer.OwnItemRemoved{ID: "1", AddedID: "a"}, tui.OwnItemRemovedEvent{ID: "1", AddedID: "a"}},
		{
			transfer.OwnState{ID: "1", AddedID: "a", State: transfer.StateFailed, Reason: transfer.ReasonRead},
			tui.OwnStateEvent{ID: "1", AddedID: "a", State: tui.OwnFailed, Reason: "read"},
		},
		{
			transfer.AddedProblem{AddedID: "a", Path: "p", Reason: transfer.ReasonWatch},
			tui.AddedProblemEvent{AddedID: "a", Path: "p", Reason: "watch"},
		},
		{
			transfer.OfferReceived{ID: "2", Kind: transfer.KindText, Name: "n", Size: 5, Held: 3, Text: "t", Replaces: "1"},
			tui.OfferReceivedEvent{ID: "2", Kind: tui.KindText, Name: "n", Size: 5, Held: 3, Text: "t", Replaces: "1"},
		},
		{transfer.OfferRemoved{ID: "1"}, tui.OfferRemovedEvent{ID: "1"}},
		{
			transfer.ReceivedState{ID: "1", State: transfer.StateFailed, Reason: transfer.ReasonSpace, SavedAs: "s"},
			tui.ReceivedStateEvent{ID: "1", State: tui.ReceivedFailed, Reason: "space", SavedAs: "s"},
		},
		{transfer.Progress{ID: "1", Own: true, Bytes: 2, Size: 5}, tui.ProgressEvent{ID: "1", Own: true, Bytes: 2, Size: 5}},
	} {
		if got := translate(tt.from); got != tt.want {
			t.Errorf("translate(%#v) = %#v, want %#v", tt.from, got, tt.want)
		}
	}
}

// The states and outcomes pass through the session as they are.
func TestNamesOfTheEngine(t *testing.T) {
	for _, names := range [][2][]string{
		{
			{tui.OwnOffered, tui.OwnQueued, tui.OwnSending, tui.OwnSent, tui.OwnDelivered, tui.OwnDeclined, tui.OwnFailed},
			{string(transfer.StateOffered), string(transfer.StateQueued), string(transfer.StateSending),
				string(transfer.StateSent), string(transfer.StateDelivered), string(transfer.StateDeclined), string(transfer.StateFailed)},
		},
		{
			{tui.ReceivedAvailable, tui.ReceivedPulled, tui.ReceivedReceiving, tui.ReceivedInterrupted,
				tui.ReceivedDone, tui.ReceivedFailed, tui.ReceivedDismissed},
			{string(transfer.StateAvailable), string(transfer.StatePulled), string(transfer.StateReceiving), string(transfer.StateInterrupted),
				string(transfer.StateDone), string(transfer.StateFailed), string(transfer.StateDismissed)},
		},
		{
			{tui.LinkConnecting, tui.LinkConnected, tui.LinkReconnecting, tui.LinkWaiting},
			{rtc.LinkConnecting, rtc.LinkConnected, rtc.LinkReconnecting, rtc.LinkWaiting},
		},
		{
			{tui.OutcomeEnded, tui.OutcomeLost, tui.OutcomeUnreachable, tui.OutcomeUpdateNeeded, tui.OutcomeReplaced,
				tui.OutcomeJoinFailed, tui.OutcomeServerUnreachable, tui.OutcomeServerUnsupported, tui.OutcomeNoCode},
			{rtc.OutcomeEnded, rtc.OutcomeLost, rtc.OutcomeUnreachable, rtc.OutcomeUpdateNeeded, rtc.OutcomeReplaced,
				rtc.OutcomeJoinFailed, rtc.OutcomeServerUnreachable, rtc.OutcomeServerUnsupported, rtc.OutcomeNoCode},
		},
		{{tui.KindFile, tui.KindText}, {transfer.KindFile, transfer.KindText}},
	} {
		if !slices.Equal(names[0], names[1]) {
			t.Errorf("the interface has %q, the engine %q", names[0], names[1])
		}
	}
}

// panicSource is a file whose reading panics, in a worker of the engine.
type panicSource struct{ transfer.Source }

func (panicSource) Open(int64) (io.ReadCloser, error) { panic("boom") }

func newPanicSource(t *testing.T) transfer.Source {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.bin")
	writeFile(t, path, []byte("content"))
	source, err := transfer.NewFileSource(path, "a.bin")
	if err != nil {
		t.Fatal(err)
	}
	return panicSource{source}
}

// A panic anywhere in the engine or in the session becomes one FailureEvent, the
// last event, and the session can still be ended.
func TestSessionPanics(t *testing.T) {
	n := startNetwork(t)
	for _, tt := range []struct {
		name, detail string
		fail         func(t *testing.T, s *session, events <-chan tui.Event)
	}{
		{"in emit", "boom", func(_ *testing.T, s *session, _ <-chan tui.Event) {
			s.emit = func(emit func(tui.Event)) func(tui.Event) {
				return func(e tui.Event) {
					if _, ok := e.(tui.CodeEvent); ok {
						panic("boom")
					}
					emit(e)
				}
			}(s.emit)
			s.Host()
		}},
		{"for an unknown event", "no event of the interface for struct {}", func(_ *testing.T, s *session, _ <-chan tui.Event) {
			s.Host()
			s.Emit(struct{}{})
		}},
		{"in hello", "runtime error: invalid memory address or nil pointer dereference",
			func(_ *testing.T, s *session, _ <-chan tui.Event) {
				s.store = nil
				s.Host()
			}},
		{"in a worker during a transfer", "boom", func(t *testing.T, s *session, events <-chan tui.Event) {
			guest, _ := n.session(t)
			guest.SetAutoDownload(true)
			s.AddSource(newPanicSource(t))
			s.Host()
			guest.Join(awaitEvent(t, events, func(tui.CodeEvent) bool { return true }).Code)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, events := n.session(t)
			tt.fail(t, s, events)
			failure := awaitEvent(t, events, func(tui.FailureEvent) bool { return true })
			if failure.Detail != tt.detail {
				t.Errorf("detail = %q, want %q", failure.Detail, tt.detail)
			}
			ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
			defer cancel()
			s.End(ctx)
			if ctx.Err() != nil {
				t.Error("the session does not end")
			}
			if len(events) != 0 {
				t.Errorf("event %#v after the failure", <-events)
			}
		})
	}
}

// Requirement "Terminal restored", scenario "Internal failure", with a panic
// inside the engine.
func TestQuickEnginePanic(t *testing.T) {
	n := startNetwork(t)
	guest, _ := n.session(t)
	guest.SetAutoDownload(true)
	r := newRig(t, options{quick: true, host: true})
	k := r.terminal(t)
	source := newPanicSource(t)
	r.deps.newSession = func(_ string, emit func(tui.Event)) tui.Session {
		s := n.sessionTo(t, func(e tui.Event) {
			emit(e)
			if e, ok := e.(tui.CodeEvent); ok {
				guest.Join(e.Code)
			}
		})
		s.AddSource(source)
		return s
	}
	result := make(chan error, 1)
	go func() { result <- runQuick(context.Background(), r.launch, r.deps) }()
	select {
	case err := <-result:
		if want := text.ErrInternal("boom"); errorText(err) != want {
			t.Errorf("error = %v, want %q", err, want)
		}
	case <-time.After(waitLimit):
		t.Fatal("quick mode does not end")
	}
	if !k.restored {
		t.Error("terminal not restored")
	}
}

func TestSessionWithoutAFolder(t *testing.T) {
	events := make(chan tui.Event, 10)
	s := newTestSession(t, filepath.Join(t.TempDir(), "missing"), func(e tui.Event) { events <- e })
	if _, ok := next(t, events).(tui.FailureEvent); !ok {
		t.Error("no failure")
	}
	s.SetAutoDownload(true)
	s.Host()
	s.End(t.Context())
}

// No event follows the return of End, also when it did not wait for the end of
// everything.
func TestSessionEndInTime(t *testing.T) {
	var events int // guarded by the session
	s := newTestSession(t, t.TempDir(), func(tui.Event) { events++ })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.End(ctx)
	s.mu.Lock()
	before := events
	s.mu.Unlock()
	s.onEvent(rtc.Code{Code: "4821"})
	s.fail("late")
	<-s.released
	if events != before {
		t.Errorf("%d events after the end", events-before)
	}
}

func TestSessionHello(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, publicAddress)
	}))
	defer service.Close()
	l := newRig(t, options{}).launch
	if err := l.store.Update(func(c *config.Config) { c.DeviceName = "notebook-ana" }); err != nil {
		t.Fatal(err)
	}
	s := newSessions(l, service.URL)(t.TempDir(), func(tui.Event) {}).(*session)
	defer s.Close()
	want := signaling.Hello{
		Kind: signaling.KindCLI, Version: build.Version, DeviceID: l.store.Config().DeviceID,
		Name: "notebook-ana", PublicIPv4: publicAddress,
	}
	if got := s.hello(t.Context()); got != want {
		t.Errorf("hello = %+v, want %+v", got, want)
	}
	service.Close()
	want.PublicIPv4 = ""
	if got := s.hello(t.Context()); got != want {
		t.Errorf("hello without an answer = %+v, want %+v", got, want)
	}
}

// Requirement "Transfer totals".
func TestSessionTotals(t *testing.T) {
	note := tui.OfferReceivedEvent{ID: "1", Kind: tui.KindText}
	for _, tt := range []struct {
		name   string
		events []tui.Event
		want   config.TransferStats
	}{
		{"sent", []tui.Event{
			ownItem("1", "a", "a.txt", 5), ownState("1", tui.OwnSending), ownState("1", tui.OwnSent), ownState("1", tui.OwnDelivered),
		}, config.TransferStats{UploadBytes: 5, UploadFiles: 1}},
		{"sent, and offered again", []tui.Event{
			ownItem("1", "a", "a.txt", 5), ownState("1", tui.OwnSending), ownState("1", tui.OwnDelivered),
			ownState("1", tui.OwnOffered), ownState("1", tui.OwnDelivered),
		}, config.TransferStats{UploadBytes: 5, UploadFiles: 1}},
		{"sent to two peers", []tui.Event{
			ownItem("1", "a", "a.txt", 5), ownState("1", tui.OwnSending), ownState("1", tui.OwnDelivered),
			ownState("1", tui.OwnOffered), ownState("1", tui.OwnSending), ownState("1", tui.OwnDelivered),
		}, config.TransferStats{UploadBytes: 10, UploadFiles: 2}},
		{"pulled again by the same peer", []tui.Event{
			ownItem("1", "a", "a.txt", 5), ownState("1", tui.OwnSending), ownState("1", tui.OwnDelivered),
			ownState("1", tui.OwnQueued), ownState("1", tui.OwnSending), ownState("1", tui.OwnSent), ownState("1", tui.OwnDelivered),
		}, config.TransferStats{UploadBytes: 5, UploadFiles: 1}},
		{"the peer has it", []tui.Event{ownItem("1", "a", "a.txt", 5), ownState("1", tui.OwnDelivered)}, config.TransferStats{}},
		{"not sent", []tui.Event{
			ownItem("1", "a", "a.txt", 5), ownState("1", tui.OwnSending), ownFailed("1", "read"),
		}, config.TransferStats{}},
		{"received", []tui.Event{
			offer("1", "a.txt", 7), received("1", tui.ReceivedPulled), received("1", tui.ReceivedReceiving), done("1", "a.txt"),
		}, config.TransferStats{DownloadBytes: 7, DownloadFiles: 1}},
		{"already in the folder", []tui.Event{offer("1", "a.txt", 7), done("1", "a.txt")}, config.TransferStats{}},
		{"cancelled", []tui.Event{
			offer("1", "a.txt", 7), received("1", tui.ReceivedPulled), received("1", tui.ReceivedReceiving), received("1", tui.ReceivedAvailable),
		}, config.TransferStats{}},
		{"text", []tui.Event{note, done("1", "")}, config.TransferStats{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := newRig(t, options{}).launch.store
			counts := totals{own: map[string]*counted{}, received: map[string]*counted{}}
			for _, e := range tt.events {
				if add := counts.count(e); add != nil {
					add(store)
				}
			}
			if got := store.Config().TransferStats; got != tt.want {
				t.Errorf("totals = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// Requirement "Count of starts", scenario "Interactive start".
func TestInteractiveStart(t *testing.T) {
	h := newHarness(t)
	h.deps.interactive = withSessions(interactiveMode, "")
	stdin := &terminal{}
	stdin.WriteString("q")
	h.stdin = stdin
	if code := h.run(); code != 0 {
		t.Errorf("exit code = %d, stderr %q", code, h.stderr.String())
	}
	if !strings.Contains(h.stdout.String(), "\x1b[?1049h") {
		t.Error("no screen was opened")
	}
	if got := config.Open(h.deps.config).Config().CLI.VisitCount; got != 1 {
		t.Errorf("visitCount = %d, want 1", got)
	}
}
