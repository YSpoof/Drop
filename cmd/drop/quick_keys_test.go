package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"drop/internal/clipboard"
	"drop/internal/text"
	"drop/internal/tui"
)

// running is a run of quick mode that goes on while the test acts.
type running struct {
	*rig
	session *tui.FakeSession
	signals chan os.Signal
	result  chan error
}

// start runs quick mode in the background.
func (r *rig) start(t *testing.T) *running {
	t.Helper()
	run := &running{rig: r, signals: make(chan os.Signal), result: make(chan error, 1)}
	r.deps.signals = run.signals
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { run.result <- runQuick(ctx, r.launch, r.deps) }()
	select {
	case run.session = <-r.created:
	case <-time.After(5 * time.Second):
		t.Fatal("no session")
	}
	return run
}

// checkRunning fails when quick mode has ended.
func (r *running) checkRunning(t *testing.T) {
	t.Helper()
	select {
	case err := <-r.result:
		t.Fatalf("ended with %v; stdout %q, stderr %q", err, r.stdout, r.stderr)
	default:
	}
}

// wait returns the result of the run, which has to end.
func (r *running) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.result:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("still running; stdout %q, stderr %q", r.stdout, r.stderr)
		return nil
	}
}

// keyboard is the terminal of a rig: what is written to it is read by quick
// mode.
type keyboard struct {
	*io.PipeWriter
	restored bool
}

// terminal makes stdin of the rig a terminal.
func (r *rig) terminal(t *testing.T) *keyboard {
	t.Helper()
	reader, writer := io.Pipe()
	t.Cleanup(func() { writer.Close() })
	k := &keyboard{PipeWriter: writer}
	r.launch.stdin = reader
	r.deps.isTerminal = func(any) bool { return true }
	r.deps.rawMode = func() (func(), error) { return func() { k.restored = true }, nil }
	return k
}

// press delivers each key as one read. It returns when the last one was read.
func (k *keyboard) press(t *testing.T, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if _, err := k.Write([]byte(key)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestQuickCopyKeys(t *testing.T) {
	r := newRig(t, options{quick: true, host: true})
	k := r.terminal(t)
	var copied []string
	failures := []error{nil, nil, clipboard.ErrNoTool, errors.New("boom\x1b")}
	r.deps.copy = func(_ context.Context, content string) error {
		copied = append(copied, content)
		err := failures[0]
		failures = failures[1:]
		return err
	}
	run := r.start(t)
	// No code yet. The second key is read once the first one was handled.
	k.press(t, "c", "x")
	run.session.Emit(tui.CodeEvent{Code: "4821"})
	r.stdout.waitFor(t, text.PressCopy)
	// Copies run beside the loop, so each result is awaited.
	for _, step := range []struct{ key, result string }{
		{"c", "Código copiado"}, {"C", "Link copiado"}, {"c", text.NoClipboard}, {"C", "Falha ao copiar o link: boom"},
	} {
		k.press(t, step.key)
		r.stderr.waitFor(t, step.result+"\r\n")
	}
	run.checkRunning(t)
	k.press(t, "\x03", "\x03")
	if err := run.wait(t); err != nil {
		t.Errorf("error = %v", err)
	}

	link := "https://drop.lzart.com.br/?c=4821"
	if want := []string{"4821", link, "4821", link}; !slices.Equal(copied, want) {
		t.Errorf("copied %q, want %q", copied, want)
	}
	wantStdout := "Código: 4821\r\nLink: " + link + "\r\n" + text.PressCopy + "\r\n" + text.PressQuit + "\r\n"
	if got := r.stdout.String(); got != wantStdout {
		t.Errorf("stdout = %q, want %q", got, wantStdout)
	}
	wantStderr := "Código copiado\r\nLink copiado\r\n" + text.NoClipboard + "\r\nFalha ao copiar o link: boom\r\n"
	if got := r.stderr.String(); got != wantStderr {
		t.Errorf("stderr = %q, want %q", got, wantStderr)
	}
	if !k.restored {
		t.Error("terminal not restored")
	}
	r.checkCalls(t, "autoDownload true", "host", "end")
}

func TestQuickCtrlC(t *testing.T) {
	r := newRig(t, options{quick: true, code: "4821"})
	k := r.terminal(t)
	run := r.start(t)

	// Scenario "Ctrl+C once": another key cancels the request.
	k.press(t, "\x03", "\x1b", "\x03")
	r.stdout.waitFor(t, text.PressQuit+"\r\n"+text.PressQuit+"\r\n")
	// Also a key without a code, and keys that are read with a Ctrl+C.
	k.press(t, "c", "x\x03y")
	r.stdout.waitFor(t, strings.Repeat(text.PressQuit+"\r\n", 3))
	run.checkRunning(t)

	k.press(t, "\x03", "\x03")
	if err := run.wait(t); err != nil {
		t.Errorf("error = %v", err)
	}
	if got := r.stderr.String(); got != "" {
		t.Errorf("stderr = %q", got)
	}
	if !k.restored {
		t.Error("terminal not restored")
	}
	r.checkCalls(t, "autoDownload true", "join 4821", "end")
}

func TestQuickDoubleInterruptInOneRead(t *testing.T) {
	r := newRig(t, options{quick: true, code: "4821"})
	k := r.terminal(t)
	run := r.start(t)
	k.press(t, "\x03\x03")
	if err := run.wait(t); err != nil {
		t.Errorf("error = %v", err)
	}
}

func TestQuickHangingCopy(t *testing.T) {
	r := newRig(t, options{quick: true, host: true})
	k := r.terminal(t)
	r.deps.copy = func(ctx context.Context, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}
	run := r.start(t)
	run.session.Emit(tui.CodeEvent{Code: "4821"})
	r.stdout.waitFor(t, text.PressCopy)
	k.press(t, "c")
	// Events and Ctrl+C are still handled.
	run.session.Emit(connected("Celular", "new"))
	r.stdout.waitFor(t, "Conectado a Celular")
	k.press(t, "\x03", "\x03")
	if err := run.wait(t); err != nil {
		t.Errorf("error = %v", err)
	}
	if !k.restored {
		t.Error("terminal not restored")
	}
}

// Redirected output gets no carriage returns, although stdin is raw.
func TestQuickLineEnds(t *testing.T) {
	for _, tt := range []struct {
		name                 string
		outIsTTY             bool
		stdoutEnd, stderrEnd string
	}{
		{"both streams are the terminal", true, "\r\n", "\r\n"},
		{"stdout is redirected", false, "\n", "\r\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t, options{quick: true, code: "4821"})
			r.terminal(t)
			r.deps.isTerminal = func(stream any) bool { return tt.outIsTTY || stream != r.launch.stdout }
			r.run(t,
				connected("Celular", "new"),
				tui.OfferReceivedEvent{ID: "1", Kind: tui.KindText, Text: "a\nb"},
				tui.AddedProblemEvent{Path: "x", Reason: "watch"},
				ended(tui.OutcomeEnded),
			)
			want := strings.Join([]string{"Conectado a Celular", "Texto de Celular:", "a", "b", endedLine, ""}, tt.stdoutEnd)
			if got := r.stdout.String(); got != want {
				t.Errorf("stdout = %q, want %q", got, want)
			}
			if got, want := r.stderr.String(), text.AddedProblem("watch", "x")+tt.stderrEnd; got != want {
				t.Errorf("stderr = %q, want %q", got, want)
			}
		})
	}
}

// closedWriter is a standard output whose reader is gone.
type closedWriter struct{}

func (closedWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestQuickClosedOutput(t *testing.T) {
	r := newRig(t, options{quick: true, host: true})
	k := r.terminal(t)
	r.launch.stdout = closedWriter{}
	err := r.run(t, tui.CodeEvent{Code: "4821"})
	if want := text.ErrInternal(io.ErrClosedPipe.Error()); err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
	if !k.restored {
		t.Error("terminal not restored")
	}
	r.checkCalls(t, "autoDownload true", "host", "end")
}

// TestQuickBrokenPipe runs quick mode in a process of its own, with a standard
// output that nobody reads: without the handling of SIGPIPE it is killed.
func TestQuickBrokenPipe(t *testing.T) {
	const child = "DROP_TEST_BROKEN_PIPE"
	if os.Getenv(child) != "" {
		r := newRig(t, options{quick: true, host: true})
		r.launch.stdout = os.Stdout
		r.script = []tui.Event{tui.CodeEvent{Code: "4821"}}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := quickMode(ctx, r.launch, r.deps.newSession)
		fmt.Fprintf(os.Stderr, "ended: %v", err)
		return
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	reader.Close()
	defer writer.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestQuickBrokenPipe$")
	cmd.Env = append(os.Environ(), child+"=1")
	var stderr strings.Builder
	cmd.Stdout, cmd.Stderr = writer, &stderr
	err = cmd.Run()
	if !strings.Contains(stderr.String(), "ended: "+text.ErrInternal("")) {
		t.Errorf("the run did not end in order: %v, stderr %q", err, stderr.String())
	}
}

// TestQuickSignalRegistration sends signals to this process, which they end
// unless quick mode registered them.
func TestQuickSignalRegistration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot send itself an interrupt")
	}
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	for _, sent := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sent.String(), func(t *testing.T) {
			r := newRig(t, options{quick: true, host: true})
			result := make(chan error, 1)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() { result <- quickMode(ctx, r.launch, r.deps.newSession) }()
			<-r.created // the signals are registered before the session exists
			if err := self.Signal(sent); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-result:
				if err != nil {
					t.Errorf("error = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("still running")
			}
		})
	}
}

func TestQuickSignals(t *testing.T) {
	for _, sent := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sent.String(), func(t *testing.T) {
			r := newRig(t, options{quick: true, host: true})
			// Not a terminal: stdin is not read.
			stdin := strings.NewReader("\x03\x03")
			r.launch.stdin = stdin
			run := r.start(t)
			run.session.Emit(tui.CodeEvent{Code: "4821"})
			r.stdout.waitFor(t, "Link: ")
			run.signals <- sent
			if err := run.wait(t); err != nil {
				t.Errorf("error = %v", err)
			}
			r.checkOutput(t, []string{"Código: 4821", "Link: https://drop.lzart.com.br/?c=4821"}, nil)
			r.checkCalls(t, "autoDownload true", "host", "end")
			if stdin.Len() != 2 {
				t.Errorf("stdin was read")
			}
		})
	}
	t.Run("terminal", func(t *testing.T) {
		r := newRig(t, options{quick: true, host: true})
		k := r.terminal(t)
		run := r.start(t)
		run.signals <- syscall.SIGTERM
		if err := run.wait(t); err != nil {
			t.Errorf("error = %v", err)
		}
		if !k.restored {
			t.Error("terminal not restored")
		}
	})
}

// failingWriter stands for any failure inside quick mode.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { panic("boom") }

func TestQuickPanic(t *testing.T) {
	for _, tt := range []struct {
		name string
		fail func(*rig)
	}{
		{"in the loop", func(r *rig) { r.launch.stdout = failingWriter{} }},
		{"in a copy", func(r *rig) {
			r.deps.copy = func(context.Context, string) error { panic("boom") }
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t, options{quick: true, host: true})
			k := r.terminal(t)
			tt.fail(r)
			run := r.start(t)
			run.session.Emit(tui.CodeEvent{Code: "4821"})
			if tt.name == "in a copy" {
				r.stdout.waitFor(t, text.PressCopy)
				k.press(t, "c")
			}
			err := run.wait(t)
			if want := text.ErrInternal("boom"); err == nil || err.Error() != want {
				t.Errorf("error = %v, want %q", err, want)
			}
			if !strings.HasPrefix(r.stderr.String(), "panic: boom\n\ngoroutine ") {
				t.Errorf("stderr = %q", r.stderr)
			}
			if !k.restored {
				t.Error("terminal not restored")
			}
			r.checkCalls(t, "autoDownload true", "host", "end")
		})
	}
}

// failingEnd is a session whose engine fails while it ends.
type failingEnd struct{ *tui.FakeSession }

func (f failingEnd) End(ctx context.Context) {
	f.FakeSession.End(ctx)
	f.Emit(tui.FailureEvent{Detail: "boom"})
}

func TestQuickEngineFailure(t *testing.T) {
	check := func(t *testing.T, r *rig, k *keyboard, err error, detail string) {
		t.Helper()
		if err == nil || text.Clean(err.Error()) != text.ErrInternal(detail) {
			t.Errorf("error = %v", err)
		}
		if got := r.stderr.String(); got != detail+"\n" {
			t.Errorf("stderr = %q", got)
		}
		if !k.restored {
			t.Error("terminal not restored")
		}
		r.checkCalls(t, "autoDownload true", "host", "end")
	}
	t.Run("while running", func(t *testing.T) {
		r := newRig(t, options{quick: true, host: true})
		k := r.terminal(t)
		run := r.start(t)
		run.session.Emit(tui.FailureEvent{Detail: "bo\x1bom"})
		check(t, r, k, run.wait(t), "boom")
	})
	t.Run("while the session ends", func(t *testing.T) {
		r := newRig(t, options{quick: true, host: true})
		k := r.terminal(t)
		newSession := r.deps.newSession
		r.deps.newSession = func(dir string, emit func(tui.Event)) tui.Session {
			return failingEnd{newSession(dir, emit).(*tui.FakeSession)}
		}
		// The end by the peer alone would be exit code 0.
		check(t, r, k, r.run(t, ended(tui.OutcomeEnded)), "boom")
	})
}

func TestQuickRawModeFails(t *testing.T) {
	r := newRig(t, options{quick: true, host: true})
	r.deps.rawMode = func() (func(), error) { return nil, errors.New("boom") }
	err := runQuick(context.Background(), r.launch, r.deps)
	if err == nil || err.Error() != text.ErrInternal("boom") {
		t.Errorf("error = %v", err)
	}
	if len(r.fakes.All) != 0 {
		t.Error("a session was created")
	}
}
