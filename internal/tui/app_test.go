package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/clipboard"
	"drop/internal/config"
	"drop/internal/text"
)

// harness drives the root model without a terminal. It runs the commands as
// Bubble Tea does, except the ones of tea.Sequence, in a synctest bubble: time
// passes only while the test sleeps.
type harness struct {
	t        *testing.T
	app      *app
	sessions *FakeSessions
	// copied is what the clipboard was given. copyErr makes it fail.
	copied  []string
	copyErr error
	// quits counts the tea.Quit commands.
	quits int

	mu    sync.Mutex
	inbox []tea.Msg // results of commands
}

// testDeps are dependencies that touch only temporary folders.
func testDeps(t *testing.T, start Start, sessions *FakeSessions) Deps {
	t.Helper()
	server, err := config.ParseServer(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if start.DownloadDir == "" {
		start.DownloadDir = t.TempDir()
	}
	return Deps{
		Config: config.Open(config.Options{
			Dir:      t.TempDir(),
			Home:     t.TempDir(),
			Getenv:   func(string) string { return "" },
			Hostname: func() (string, error) { return "notebook-ana", nil },
		}),
		Server:          server,
		Copy:            func(context.Context, string) error { return nil },
		NewSession:      sessions.New,
		ProtocolVersion: 2,
		Start:           start,
	}
}

// drive runs test against an interface of 80x24 that was started with start.
// change, which may be nil, changes the dependencies before the start.
func drive(t *testing.T, start Start, change func(*Deps), test func(h *harness)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		h := &harness{t: t, sessions: &FakeSessions{}}
		deps := testDeps(t, start, h.sessions)
		deps.Copy = func(_ context.Context, content string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.copyErr == nil {
				h.copied = append(h.copied, content)
			}
			return h.copyErr
		}
		if change != nil {
			change(&deps)
		}
		h.app = newApp(deps)
		defer h.app.close()
		h.exec(h.app.Init())
		h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
		test(h)
	})
}

// exec runs a command and handles its message at the next settle.
func (h *harness) exec(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		msg := cmd()
		h.mu.Lock()
		defer h.mu.Unlock()
		h.inbox = append(h.inbox, msg)
	}()
}

// settle handles messages until every command has ended or waits.
func (h *harness) settle() {
	for {
		synctest.Wait()
		h.mu.Lock()
		inbox := h.inbox
		h.inbox = nil
		h.mu.Unlock()
		if len(inbox) == 0 {
			return
		}
		for _, msg := range inbox {
			switch msg := msg.(type) {
			case nil:
			case tea.QuitMsg:
				h.quits++
			case tea.BatchMsg:
				for _, cmd := range msg {
					h.exec(cmd)
				}
			default:
				_, cmd := h.app.Update(msg)
				h.exec(cmd)
			}
		}
	}
}

// send gives a message to the interface.
func (h *harness) send(msg tea.Msg) {
	h.t.Helper()
	_, cmd := h.app.Update(msg)
	h.exec(cmd)
	h.settle()
}

// press presses keys by their names, such as "q", "C", "enter" and "ctrl+c".
func (h *harness) press(names ...string) {
	h.t.Helper()
	for _, name := range names {
		h.send(keyPress(name))
	}
}

// emit reports events of the newest session.
func (h *harness) emit(events ...Event) {
	h.t.Helper()
	h.sessions.Last().Emit(events...)
	h.settle()
}

// do makes a transition as if the current screen had returned it.
func (h *harness) do(next transition) {
	h.t.Helper()
	h.exec(next(h.app))
	h.settle()
}

// text returns what is on the screen, without styles.
func (h *harness) text() string {
	return ansi.Strip(h.app.View().Content)
}

// wantScreen checks the type of the current screen.
func (h *harness) wantScreen(want screen) {
	h.t.Helper()
	if got := reflect.TypeOf(h.app.screen); got != reflect.TypeOf(want) {
		h.t.Fatalf("screen = %v, want %v", got, reflect.TypeOf(want))
	}
}

// wantEnded checks how many sessions exist and that each ended exactly once.
func (h *harness) wantEnded(sessions int) {
	h.t.Helper()
	synctest.Wait()
	if len(h.sessions.All) != sessions {
		h.t.Errorf("%d sessions were started, want %d", len(h.sessions.All), sessions)
	}
	for i, s := range h.sessions.All {
		ends := 0
		for _, call := range s.Calls() {
			if call == "end" {
				ends++
			}
		}
		if ends != 1 {
			h.t.Errorf("session %d ended %d times, calls %q", i+1, ends, s.Calls())
		}
	}
}

func keyPress(name string) tea.KeyPressMsg {
	special := map[string]rune{
		"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab,
		"backspace": tea.KeyBackspace, "up": tea.KeyUp, "down": tea.KeyDown,
		"left": tea.KeyLeft, "right": tea.KeyRight, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown,
	}
	switch {
	case name == "space":
		return tea.KeyPressMsg{Code: ' ', Text: " "}
	case name == "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case special[name] != 0:
		return tea.KeyPressMsg{Code: special[name]}
	case strings.HasPrefix(name, "ctrl+"):
		return tea.KeyPressMsg{Code: []rune(name)[len("ctrl+")], Mod: tea.ModCtrl}
	default:
		return tea.KeyPressMsg{Code: []rune(name)[0], Text: name}
	}
}

var connected = LinkStateEvent{State: LinkConnected, DeviceID: "d1", PeerName: "ana", Peer: "new"}

// recorder is a screen that keeps the messages it gets.
type recorder struct{ got []tea.Msg }

func (r *recorder) init() tea.Cmd { return nil }

func (r *recorder) update(msg tea.Msg) (transition, tea.Cmd) {
	r.got = append(r.got, msg)
	return nil, nil
}

func (r *recorder) view(int, int) string { return "" }

func TestFirstScreen(t *testing.T) {
	for _, test := range []struct {
		name  string
		start Start
		want  screen
		calls []string
	}{
		{"menu", Start{}, &menuScreen{}, nil},
		{"host flag", Start{Host: true}, &waitingScreen{}, []string{"host"}},
		{"code flag", Start{Code: "0042"}, &codeScreen{}, []string{"join 0042"}},
		{
			"paths before the start",
			Start{Host: true, Files: []string{"a.txt"}, Folders: []string{"photos"}},
			&waitingScreen{},
			[]string{"addFile a.txt", "addFolder photos", "host"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			drive(t, test.start, nil, func(h *harness) {
				h.wantScreen(test.want)
				var calls []string
				if s := h.sessions.Last(); s != nil {
					calls = s.Calls()
				}
				if !slices.Equal(calls, test.calls) {
					t.Errorf("calls = %q, want %q", calls, test.calls)
				}
			})
		})
	}
}

func TestTransitions(t *testing.T) {
	drive(t, Start{}, nil, func(h *harness) {
		h.do(toSettings)
		h.wantScreen(&settingsScreen{})
		h.do(toMenu)
		h.wantScreen(&menuScreen{})
		h.do(toCode)
		h.wantScreen(&codeScreen{})
		h.do(startJoin("4821"))
		h.wantScreen(&codeScreen{})
		if c := h.app.screen.(*codeScreen); c.code != "4821" || !c.joining {
			t.Errorf("code entry = %+v, want it to join 4821", c)
		}
		h.emit(LinkStateEvent{State: LinkConnecting})
		h.wantScreen(&codeScreen{})
		h.emit(connected)
		h.wantScreen(&transferScreen{})
		h.do(quit)
		if h.quits != 1 {
			t.Errorf("tea.Quit was returned %d times, want once", h.quits)
		}
	})
}

func TestOldSessionIgnored(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		old := h.sessions.Last()
		h.do(toMenu)
		h.do(startHost)

		old.Emit(connected, SessionEndedEvent{Outcome: OutcomeNoCode})
		h.settle()
		// This batch was already on its way when the session was left.
		h.send(batchMsg{session: 1, events: events{connected}})

		h.wantScreen(&waitingScreen{})
		if h.app.session.connected {
			t.Error("an event of the old session changed the new one")
		}
		h.emit(connected)
		h.wantScreen(&transferScreen{})
	})
}

func TestEveryWayOutEndsOnce(t *testing.T) {
	ended := func(outcome string) func(*harness) {
		return func(h *harness) { h.emit(SessionEndedEvent{Outcome: outcome}) }
	}
	connect := func(h *harness) { h.emit(connected) }
	press := func(name string) func(*harness) {
		return func(h *harness) { h.press(name) }
	}
	for _, test := range []struct {
		name  string
		start Start
		steps []func(*harness)
		want  screen
	}{
		{"q on the transfer screen", Start{Host: true}, []func(*harness){connect, press("q")}, &menuScreen{}},
		{"esc while waiting", Start{Host: true}, []func(*harness){press("esc")}, &menuScreen{}},
		{"q while waiting", Start{Host: true}, []func(*harness){press("q")}, &menuScreen{}},
		{"esc while joining", Start{Code: "4821"}, []func(*harness){press("esc")}, &codeScreen{}},
		{"peer ended, then q", Start{Host: true}, []func(*harness){connect, ended(OutcomeEnded), press("q")}, &menuScreen{}},
		{"lost, then q", Start{Code: "4821"}, []func(*harness){connect, ended(OutcomeLost), press("q")}, &menuScreen{}},
		{"join failed", Start{Code: "4821"}, []func(*harness){ended(OutcomeJoinFailed)}, &codeScreen{}},
		{"no link", Start{Code: "4821"}, []func(*harness){ended(OutcomeUnreachable)}, &codeScreen{}},
		{"no code", Start{Host: true}, []func(*harness){ended(OutcomeNoCode)}, &menuScreen{}},
		{"unsupported", Start{Host: true}, []func(*harness){ended(OutcomeServerUnsupported)}, &waitingScreen{}},
		{"program ended", Start{Host: true}, nil, &waitingScreen{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			drive(t, test.start, nil, func(h *harness) {
				for _, step := range test.steps {
					step(h)
				}
				h.wantScreen(test.want)
				h.app.close()
				h.wantEnded(1)
			})
		})
	}
}

func TestSessionEnded(t *testing.T) {
	const link = "https://drop.lzart.com.br/downloads/"
	for _, test := range []struct {
		name      string
		guest     bool
		connected bool
		event     SessionEndedEvent
		want      screen
		reason    string
	}{
		{"ended", true, true, SessionEndedEvent{Outcome: OutcomeEnded}, &transferScreen{}, ""},
		{"lost", true, true, SessionEndedEvent{Outcome: OutcomeLost}, &transferScreen{}, ""},
		{
			"lost before any link", true, false,
			SessionEndedEvent{Outcome: OutcomeLost}, &menuScreen{},
			"O código deixou de valer antes de os dispositivos se conectarem. Peça um código novo.",
		},
		{"replaced with a link", false, true, SessionEndedEvent{Outcome: OutcomeReplaced}, &transferScreen{}, ""},
		{"replaced without a link", false, false, SessionEndedEvent{Outcome: OutcomeReplaced}, &menuScreen{}, "Outra cópia"},
		{"no code", false, false, SessionEndedEvent{Outcome: OutcomeNoCode}, &menuScreen{}, "Nenhum código"},
		{"no server", false, false, SessionEndedEvent{Outcome: OutcomeServerUnreachable}, &menuScreen{}, "servidor"},
		{"this device is older", true, false, SessionEndedEvent{Outcome: OutcomeUpdateNeeded, PeerVersion: 3}, &menuScreen{}, link},
		{"the peer is older", true, false, SessionEndedEvent{Outcome: OutcomeUpdateNeeded, PeerVersion: 1}, &menuScreen{}, text.UpdatePeer},
		{"no link", true, false, SessionEndedEvent{Outcome: OutcomeUnreachable}, &codeScreen{}, "conexão"},
		{
			"too many attempts", true, false,
			SessionEndedEvent{Outcome: OutcomeJoinFailed, Reason: "rateLimited", RetryAfter: 60},
			&codeScreen{}, "60 segundos",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			start := Start{Host: true}
			if test.guest {
				start = Start{Code: "4821"}
			}
			drive(t, start, nil, func(h *harness) {
				if test.connected {
					h.emit(connected)
				}
				h.emit(test.event)
				h.wantScreen(test.want)
				var reason string
				switch s := h.app.screen.(type) {
				case *menuScreen:
					reason = s.notice
				case *codeScreen:
					reason = s.reason
					if s.code != "4821" || s.joining {
						t.Errorf("code entry = %+v, want it to hold 4821", s)
					}
				}
				if !strings.Contains(reason, test.reason) {
					t.Errorf("reason = %q, want it to contain %q", reason, test.reason)
				}
				if h.quits != 0 {
					t.Error("the program ended")
				}
			})
		})
	}
}

func TestUnsupportedEndsProgram(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.emit(SessionEndedEvent{Outcome: OutcomeServerUnsupported})
		if h.quits != 1 || h.app.err == nil || !strings.Contains(h.app.err.Error(), "/downloads/") {
			t.Errorf("quits = %d, error = %v, want the download link", h.quits, h.app.err)
		}
	})
}

func TestCommandLinePaths(t *testing.T) {
	drive(t, Start{Code: "1111", Files: []string{"a.txt"}, Folders: []string{"photos"}}, nil, func(h *harness) {
		added := func() bool {
			calls := h.sessions.Last().Calls()
			return slices.Contains(calls, "addFile a.txt") && slices.Contains(calls, "addFolder photos")
		}
		h.emit(SessionEndedEvent{Outcome: OutcomeJoinFailed, Reason: "invalid"})
		h.do(toMenu)
		if m := h.app.screen.(*menuScreen); m.pending != 2 {
			t.Errorf("menu shows %d paths after a failed join, want 2", m.pending)
		}
		h.do(startJoin("2222"))
		if !added() {
			t.Error("the paths are not offered in the second session")
		}
		h.emit(connected)
		h.do(toMenu)
		if m := h.app.screen.(*menuScreen); m.pending != 0 {
			t.Errorf("menu shows %d paths after a connection, want none", m.pending)
		}
		h.do(startHost)
		if added() {
			t.Error("the paths are offered again after a session that connected")
		}
	})
}

func TestDonationBeforeMenu(t *testing.T) {
	due := func(d *Deps) {
		if err := d.Config.Update(func(c *config.Config) { c.CLI.VisitCount = 25 }); err != nil {
			t.Fatal(err)
		}
	}
	drive(t, Start{Host: true}, due, func(h *harness) {
		h.wantScreen(&waitingScreen{})
		h.emit(SessionEndedEvent{Outcome: OutcomeNoCode})
		h.wantScreen(&donationScreen{})
		if err := h.app.services.config.Update(func(c *config.Config) { c.CLI.CloseReminder() }); err != nil {
			t.Fatal(err)
		}
		h.do(toMenu)
		h.wantScreen(&menuScreen{})
		if m := h.app.screen.(*menuScreen); m.notice != text.SessionEnded(OutcomeNoCode) {
			t.Errorf("notice = %q, want the reason of the last session", m.notice)
		}
	})
}

func TestDownloadFolderNotUsable(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	drive(t, Start{Host: true, DownloadDir: file}, nil, func(h *harness) {
		h.wantScreen(&menuScreen{})
		if m := h.app.screen.(*menuScreen); !strings.Contains(m.notice, file) || strings.Contains(m.notice, "config:") {
			t.Errorf("notice = %q, want only the folder %s and the cause", m.notice, file)
		}
		if len(h.sessions.All) != 0 {
			t.Error("a session was started")
		}
	})
}

func TestNoDownloadFolder(t *testing.T) {
	t.Setenv("HOME", "")
	drive(t, Start{Host: true}, func(d *Deps) {
		d.Start.DownloadDir = ""
		d.Config = config.Open(config.Options{Dir: t.TempDir(), Getenv: func(string) string { return "" }})
	}, func(h *harness) {
		h.wantScreen(&menuScreen{})
		if m := h.app.screen.(*menuScreen); m.notice != text.ErrorLine(text.ErrNoDownloadDir) {
			t.Errorf("notice = %q, want that no folder was found", m.notice)
		}
	})
}

func TestUpdateNotice(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.emit(ServerEvent{Connected: true, ClientVersion: 0})
		if got := h.app.services.updateNotice; got != "" {
			t.Errorf("notice of an older server = %q", got)
		}
		h.emit(ServerEvent{Connected: true, ClientVersion: 1_000_000})
		if got := h.app.services.updateNotice; !strings.Contains(got, "/downloads/") {
			t.Errorf("notice = %q, want the download link", got)
		}
	})
}

func TestMessagesReachScreens(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		r := &recorder{}
		h.do(func(a *app) tea.Cmd { return a.show(r) })
		h.emit(CodeEvent{Code: "4821"})
		h.press("ctrl+c", "x") // The confirmation takes the keys.
		h.send(tea.PasteMsg{Content: "dropped"})
		h.press("esc")
		h.send(tea.PasteMsg{Content: "x"})
		h.send(tea.WindowSizeMsg{Width: 60, Height: 20})
		h.exec(h.app.services.copy("x", "ok", text.CopyCodeFailed))
		h.settle()
		h.copyErr = clipboard.ErrNoTool
		h.exec(h.app.services.copy("x", "ok", text.CopyCodeFailed))
		h.settle()
		h.copyErr = errors.New("boom\x1b[2J")
		h.exec(h.app.services.copy("x", "ok", text.CopyCodeFailed))
		h.settle()
		shown := h.app.services.shown
		want := []tea.Msg{
			tea.WindowSizeMsg{Width: 80, Height: 24},
			events{CodeEvent{Code: "4821"}},
			tea.PasteMsg{Content: "x"},
			tea.WindowSizeMsg{Width: 60, Height: 20},
			copiedMsg{screen: shown, status: "ok"},
			copiedMsg{screen: shown, status: text.NoClipboard, failed: true},
			copiedMsg{screen: shown, status: text.CopyCodeFailed("boom[2J"), failed: true},
		}
		if !reflect.DeepEqual(r.got, want) {
			t.Errorf("messages = %#v\nwant %#v", r.got, want)
		}
	})
}

// A slow clipboard tool ends after its screen was left: the next screen, of the
// same kind, must not take the result as its own.
func TestCopyResultOfEarlierScreen(t *testing.T) {
	slow := func(d *Deps) {
		d.Copy = func(context.Context, string) error {
			time.Sleep(time.Second)
			return nil
		}
	}
	drive(t, Start{Host: true}, slow, func(h *harness) {
		h.emit(CodeEvent{Code: "4821"})
		h.press("c", "esc")
		h.do(startHost)
		h.emit(CodeEvent{Code: "0937"})
		time.Sleep(2 * time.Second)
		h.settle()
		if strings.Contains(h.text(), text.CodeCopied) {
			t.Errorf("screen = %q, want no result of the earlier copy", h.text())
		}
		h.press("c")
		time.Sleep(2 * time.Second)
		h.settle()
		if !strings.Contains(h.text(), text.CodeCopied) {
			t.Errorf("screen = %q, want the result of its own copy", h.text())
		}
	})
}

// panickingEnd is a session whose End fails.
type panickingEnd struct{ *FakeSession }

func (panickingEnd) End(context.Context) { panic("end\x1b[2J failed") }

func TestBackgroundFailureEndsProgram(t *testing.T) {
	want := text.ErrInternal("end[2J failed")
	check := func(t *testing.T, h *harness) {
		t.Helper()
		if h.quits != 1 || h.app.err == nil || h.app.err.Error() != want {
			t.Errorf("quits = %d, error = %v, want one quit with %q", h.quits, h.app.err, want)
		}
	}
	t.Run("panic in End", func(t *testing.T) {
		drive(t, Start{Host: true}, func(d *Deps) {
			create := d.NewSession
			d.NewSession = func(dir string, emit func(Event)) Session {
				return panickingEnd{create(dir, emit).(*FakeSession)}
			}
		}, func(h *harness) {
			h.press("q")
			check(t, h)
		})
	})
	t.Run("event of a session that was left", func(t *testing.T) {
		drive(t, Start{Host: true}, nil, func(h *harness) {
			h.press("q")
			h.emit(FailureEvent{Detail: "end\x1b[2J failed"})
			check(t, h)
		})
	})
}

func TestViewAtEverySize(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.app.size = tea.WindowSizeMsg{}
		if v := h.app.View(); !v.AltScreen || v.Content != "" {
			t.Errorf("view before the size is known = %+v", v)
		}
		s := h.app.services
		for _, current := range []screen{
			newDonationScreen(s), newMenuScreen(s, 2, "aviso"), newCodeScreen(s, "4821", "motivo", false),
			newSettingsScreen(s), newWaitingScreen(s), h.app.session.transfer,
		} {
			h.do(func(a *app) tea.Cmd { return a.show(current) })
			for _, size := range []tea.WindowSizeMsg{{Width: 1, Height: 1}, {Width: 30, Height: 10}, {Width: 40, Height: 12}, {Width: 80, Height: 24}, {Width: 200, Height: 60}} {
				h.send(size)
				if !h.app.View().AltScreen {
					t.Errorf("%T at %v is not on the alternate screen", current, size)
				}
			}
		}
	})
}

func TestQueueMergesProgress(t *testing.T) {
	s := &session{number: 7, queue: NewQueue(), left: make(chan struct{})}
	s.queue.Push(CodeEvent{Code: "48\x1b21"})
	s.queue.Push(OfferReceivedEvent{ID: "1", Name: "a\x1b[2J\u202e.txt", Text: "\x1b"})
	for n := range int64(1000) {
		s.queue.Push(ProgressEvent{ID: "1", Bytes: n})
		s.queue.Push(ProgressEvent{ID: "1", Own: true, Bytes: n})
	}
	s.queue.Push(OfferRemovedEvent{ID: "1"})
	want := batchMsg{7, events{
		CodeEvent{Code: "4821"},
		OfferReceivedEvent{ID: "1", Name: "a[2J.txt", Text: "\x1b"},
		ProgressEvent{ID: "1", Bytes: 999},
		ProgressEvent{ID: "1", Own: true, Bytes: 999},
		OfferRemovedEvent{ID: "1"},
	}}
	if got := s.wait()(); !reflect.DeepEqual(got, want) {
		t.Errorf("batch = %+v\nwant %+v", got, want)
	}
	select {
	case <-s.queue.Ready():
		t.Error("the burst leads to a second message")
	default:
	}
	s.queue.Push(ProgressEvent{ID: "1", Bytes: 1000})
	if got := s.queue.Take(); len(got) != 1 {
		t.Errorf("after the batch the queue holds %v, want one event", got)
	}
}

func TestWrapKeys(t *testing.T) {
	got := ansi.Strip(wrapKeys("a um  b dois  c três", 12))
	if want := "a um  b dois\nc três"; got != want {
		t.Errorf("wrapKeys = %q, want %q", got, want)
	}
}

// Only the root ends the program or a session, and no screen prints.
func TestRootOwnsTheProgram(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if name == "app.go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, word := range []string{"tea.Quit", "tea.Print", "session.Host(", "session.Join(", "session.End(", "os.Stdout", "os.Stderr"} {
			if strings.Contains(string(source), word) {
				t.Errorf("%s uses %s", name, word)
			}
		}
	}
}

// startProgram runs the real program on pipes instead of a terminal. It returns
// a function that types into it and the channel with the result of Run.
func startProgram(ctx context.Context, deps Deps, output io.Writer) (typed *io.PipeWriter, result chan error) {
	input, typed := io.Pipe()
	deps.Input, deps.Output = input, output
	result = make(chan error, 1)
	go func() { result <- Run(ctx, deps) }()
	return typed, result
}

func waitResult(t *testing.T, result chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("the program did not end")
		return nil
	}
}

func TestRun(t *testing.T) {
	t.Run("ctrl+c in the menu", func(t *testing.T) {
		var output strings.Builder
		typed, result := startProgram(t.Context(), testDeps(t, Start{}, &FakeSessions{}), &output)
		if _, err := typed.Write([]byte{3}); err != nil {
			t.Fatal(err)
		}
		if err := waitResult(t, result); err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
		enter, leave := strings.Index(output.String(), ansi.SetModeAltScreenSaveCursor), strings.LastIndex(output.String(), ansi.ResetModeAltScreenSaveCursor)
		if enter < 0 || leave < enter {
			t.Errorf("the output does not enter and leave the alternate screen: %q", output.String())
		}
	})
	t.Run("ended from outside", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		sessions := &FakeSessions{}
		deps := testDeps(t, Start{Host: true}, sessions)
		started := make(chan struct{})
		deps.NewSession = func(dir string, emit func(Event)) Session {
			defer close(started)
			return sessions.New(dir, emit)
		}
		_, result := startProgram(ctx, deps, io.Discard)
		<-started
		cancel()
		if err := waitResult(t, result); err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
		if calls := sessions.Last().Calls(); !slices.Equal(calls, []string{"host", "end"}) {
			t.Errorf("calls = %q, want the session to end once", calls)
		}
	})
	t.Run("unsupported client", func(t *testing.T) {
		sessions := &FakeSessions{}
		deps := testDeps(t, Start{Host: true}, sessions)
		deps.NewSession = func(dir string, emit func(Event)) Session {
			emit(SessionEndedEvent{Outcome: OutcomeServerUnsupported})
			return sessions.New(dir, emit)
		}
		_, result := startProgram(t.Context(), deps, io.Discard)
		if err := waitResult(t, result); err == nil || !strings.Contains(err.Error(), "/downloads/") {
			t.Errorf("Run = %v, want the download link", err)
		}
	})
	for name, broken := range map[string]func(*FakeSession) Session{
		"engine failure": func(s *FakeSession) Session {
			go s.Emit(FailureEvent{Detail: "engine"})
			return s
		},
		"panic while the session ends": func(s *FakeSession) Session {
			s.Emit(SessionEndedEvent{Outcome: OutcomeNoCode})
			return panickingEnd{s}
		},
	} {
		t.Run(name, func(t *testing.T) {
			sessions := &FakeSessions{}
			deps := testDeps(t, Start{Host: true}, sessions)
			deps.NewSession = func(dir string, emit func(Event)) Session {
				return broken(sessions.New(dir, emit).(*FakeSession))
			}
			var output strings.Builder
			_, result := startProgram(t.Context(), deps, &output)
			if err := waitResult(t, result); err == nil || !strings.HasPrefix(err.Error(), text.ErrInternal("")) {
				t.Errorf("Run = %v, want an internal failure", err)
			}
			enter, leave := strings.Index(output.String(), ansi.SetModeAltScreenSaveCursor), strings.LastIndex(output.String(), ansi.ResetModeAltScreenSaveCursor)
			if enter < 0 || leave < enter {
				t.Errorf("the output does not enter and leave the alternate screen: %q", output.String())
			}
		})
	}
	t.Run("internal failure", func(t *testing.T) {
		deps := testDeps(t, Start{Host: true}, &FakeSessions{})
		deps.NewSession = func(string, func(Event)) Session { panic("test of an internal failure") }
		_, result := startProgram(t.Context(), deps, io.Discard)
		if err := waitResult(t, result); err == nil || !strings.HasPrefix(err.Error(), text.ErrInternal("")) {
			t.Errorf("Run = %v, want an internal failure", err)
		}
	})
}
