package desktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"drop/internal/build"
	"drop/internal/desktop/instance"
	"drop/internal/text"
)

// testApp runs the app with fake steps that record what is called.
type testApp struct {
	options        Options
	steps          steps
	stdout, stderr bytes.Buffer
	// calls are the started parts and the called ends, in order.
	calls []string
}

var stepNames = []string{"configure", "lock", "listen", "browse", "engine", "show"}

// endOrder is the order of design D2.
var endOrder = []string{
	"closeSocket", "closePage", "endSession", "closeEngine",
	"saveTotals", "closeBrowser", "closeServer", "releaseLock",
}

func newTestApp(t *testing.T, args ...string) *testApp {
	t.Helper()
	ta := &testApp{}
	ta.options = Options{Args: args, Stdout: &ta.stdout, Stderr: &ta.stderr, DataDir: t.TempDir()}.withDefaults()
	ta.steps = defaultSteps(ta.options)
	for _, name := range stepNames {
		ta.replace(name, ta.start(name))
	}
	// The last step ends the app, as closing the window does.
	ta.steps.show = then(ta.steps.show, func(_ context.Context, a *app) error { a.quit(); return nil })
	return ta
}

func then(first, second step) step {
	return func(ctx context.Context, a *app) error {
		if err := first(ctx, a); err != nil {
			return err
		}
		return second(ctx, a)
	}
}

func (ta *testApp) replace(name string, s step) {
	*map[string]*step{
		"configure": &ta.steps.configure, "lock": &ta.steps.lock, "listen": &ta.steps.listen,
		"browse": &ta.steps.browse, "engine": &ta.steps.engine, "show": &ta.steps.show,
	}[name] = s
}

// start is a step that records itself and sets the ends of its part.
func (ta *testApp) start(name string) step {
	return func(_ context.Context, a *app) error {
		ta.calls = append(ta.calls, name)
		end := func(name string) func() {
			return func() { ta.calls = append(ta.calls, name) }
		}
		a.atEnd(func(e *ends) {
			switch name {
			case "configure":
				e.saveTotals = end("saveTotals")
			case "lock":
				e.closeSocket, e.releaseLock = end("closeSocket"), end("releaseLock")
			case "listen":
				e.closeServer = end("closeServer")
			case "browse":
				e.closeBrowser, e.killBrowser = end("closeBrowser"), end("killBrowser")
			case "engine":
				e.endSession, e.closeEngine = end("endSession"), end("closeEngine")
			case "show":
				e.closePage = end("closePage")
			}
		})
		return nil
	}
}

func (ta *testApp) run(ctx context.Context) int { return run(ctx, ta.options, ta.steps) }

// ended are the ends that belong to the started parts, in the order of D2.
func ended(started []string) []string {
	ta := &testApp{}
	a := &app{}
	for _, name := range started {
		_ = ta.start(name)(context.Background(), a)
	}
	ta.calls = nil
	a.ends.run(context.Background())
	return ta.calls
}

func (ta *testApp) log(t *testing.T, name string) string {
	t.Helper()
	records, err := os.ReadFile(filepath.Join(ta.options.DataDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(records)
}

func TestStartAndEndOrder(t *testing.T) {
	ta := newTestApp(t)
	if code := ta.run(t.Context()); code != 0 {
		t.Fatalf("code = %d", code)
	}
	if want := slices.Concat(stepNames, endOrder); !slices.Equal(ta.calls, want) {
		t.Errorf("calls = %v, want %v", ta.calls, want)
	}
	if ta.stdout.Len() != 0 || ta.stderr.Len() != 0 {
		t.Errorf("output = %q, %q", ta.stdout.String(), ta.stderr.String())
	}
}

func TestEndByContext(t *testing.T) {
	ta := newTestApp(t)
	ctx, cancel := context.WithCancel(t.Context())
	ta.replace("browse", then(ta.start("browse"), func(context.Context, *app) error {
		cancel() // as a signal during the start does
		return ctx.Err()
	}))
	if code := ta.run(ctx); code != 0 {
		t.Fatalf("code = %d", code)
	}
	started := stepNames[:4]
	if want := slices.Concat(started, ended(started)); !slices.Equal(ta.calls, want) {
		t.Errorf("calls = %v, want %v", ta.calls, want)
	}
	if ta.stderr.Len() != 0 {
		t.Errorf("stderr = %q", ta.stderr.String())
	}
}

func TestVersion(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"a.txt", "--version"}} {
		ta := newTestApp(t, args...)
		ta.options.DataDir = filepath.Join(ta.options.DataDir, "Drop")
		if code := ta.run(t.Context()); code != 0 {
			t.Fatalf("code = %d", code)
		}
		want := text.Version(build.Version) + " " + text.ClientRelease(build.ClientVersion) + "\n"
		if got := ta.stdout.String(); got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
		// Nothing starts, so a running app is not reached and no file is written.
		if len(ta.calls) != 0 || ta.stderr.Len() != 0 {
			t.Errorf("calls = %v, stderr = %q", ta.calls, ta.stderr.String())
		}
		if _, err := os.Stat(ta.options.DataDir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("data directory: %v", err)
		}
	}
}

func TestFatalErrorOfEachStep(t *testing.T) {
	sentences := map[string]string{
		"configure": text.ErrServerURL("ftp://x"),
		"lock":      text.ErrAlreadyRunning,
		"browse":    text.ErrNoBrowser,
		"show":      text.ErrPageNotOpened,
		"listen":    "",
		"engine":    "",
	}
	for i, name := range stepNames {
		t.Run(name, func(t *testing.T) {
			ta := newTestApp(t)
			sentence := sentences[name]
			var failure error = &fatalError{sentence, errors.New("cause")}
			if sentence == "" {
				sentence = text.ErrDesktopStart(text.DetailPermission)
				failure = fmt.Errorf("start: %w", fs.ErrPermission)
			}
			ta.replace(name, then(ta.start(name), func(context.Context, *app) error { return failure }))
			var shown []string
			ta.steps.fatal = func(_ context.Context, message string) {
				shown = append(shown, message)
				ta.calls = append(ta.calls, "fatal")
			}
			if code := ta.run(t.Context()); code != 1 {
				t.Fatalf("code = %d", code)
			}
			started := stepNames[:i+1]
			if want := slices.Concat(started, ended(started), []string{"fatal"}); !slices.Equal(ta.calls, want) {
				t.Errorf("calls = %v, want %v", ta.calls, want)
			}
			if !slices.Equal(shown, []string{sentence}) {
				t.Errorf("shown = %q, want %q", shown, sentence)
			}
			if records := ta.log(t, logName); !strings.Contains(records, "level=ERROR msg=fatal") {
				t.Errorf("log = %q", records)
			}
		})
	}
}

func TestFatalErrorGoesToStderr(t *testing.T) {
	ta := newTestApp(t)
	ta.replace("browse", func(context.Context, *app) error {
		return &fatalError{text.ErrNoBrowser, errors.New("none found")}
	})
	if code := ta.run(t.Context()); code != 1 {
		t.Fatalf("code = %d", code)
	}
	if got := ta.stderr.String(); got != text.ErrNoBrowser+"\n" {
		t.Errorf("stderr = %q", got)
	}
}

func TestFailureWhileRunning(t *testing.T) {
	ta := newTestApp(t)
	ta.replace("show", then(ta.start("show"), func(_ context.Context, a *app) error {
		go func() {
			a.fail(text.ErrWindowLost, errors.New("second crash"))
			a.quit() // the first cause counts
		}()
		return nil
	}))
	if code := ta.run(t.Context()); code != 1 {
		t.Fatalf("code = %d", code)
	}
	if got := ta.stderr.String(); got != text.ErrWindowLost+"\n" {
		t.Errorf("stderr = %q", got)
	}
	if want := slices.Concat(stepNames, endOrder); !slices.Equal(ta.calls, want) {
		t.Errorf("calls = %v", ta.calls)
	}
}

func TestDataDirectoryThatCannotBeUsed(t *testing.T) {
	ta := newTestApp(t)
	file := filepath.Join(ta.options.DataDir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ta.options.DataDir = filepath.Join(file, "Drop")
	ta.steps = defaultSteps(ta.options)
	if code := ta.run(t.Context()); code != 1 {
		t.Fatalf("code = %d", code)
	}
	if want, got := text.ErrDesktopStart(""), ta.stderr.String(); !strings.HasPrefix(got, want) {
		t.Errorf("stderr = %q", got)
	}
}

func TestEndLimit(t *testing.T) {
	ta := newTestApp(t)
	ta.options.EndLimit = 500 * time.Millisecond
	hang, hung := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(hang) })
	ta.replace("engine", then(ta.start("engine"), func(_ context.Context, a *app) error {
		a.atEnd(func(e *ends) { e.closeEngine = func() { close(hung); <-hang } })
		return nil
	}))
	began := time.Now()
	if code := ta.run(t.Context()); code != 0 {
		t.Fatalf("code = %d", code)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("took %v", took)
	}
	<-hung
	want := slices.Concat(stepNames, []string{
		"closeSocket", "closePage", "endSession", "saveTotals", "killBrowser", "releaseLock", "closeServer",
	})
	if !slices.Equal(ta.calls, want) {
		t.Errorf("calls = %v, want %v", ta.calls, want)
	}
	if records := ta.log(t, logName); !strings.Contains(records, "the end took too long") {
		t.Errorf("log = %q", records)
	}
}

// Whatever hangs, the app ends and what cannot wait is done.
func TestEndLimitWithEachPartThatHangs(t *testing.T) {
	for i, name := range endOrder {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex // the left behind function runs beside the others
			var calls []string
			hang := make(chan struct{})
			t.Cleanup(func() { close(hang) })
			end := func(of string) func() {
				return func() {
					mu.Lock()
					calls = append(calls, of)
					mu.Unlock()
					if of == name {
						<-hang
					}
				}
			}
			e := ends{
				end("closeSocket"), end("closePage"), end("endSession"), end("closeEngine"),
				end("saveTotals"), end("closeBrowser"), end("closeServer"), end("releaseLock"), end("killBrowser"),
			}
			limit, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			began := time.Now()
			if e.run(limit) {
				t.Error("the end reports success")
			}
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("took %v", took)
			}
			want := slices.Clone(endOrder[:i+1])
			for _, urgent := range []string{"saveTotals", "killBrowser", "releaseLock", "closeServer"} {
				if !slices.Contains(want, urgent) {
					want = append(want, urgent)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(calls, want) {
				t.Errorf("calls = %v, want %v", calls, want)
			}
		})
	}
}

// The limit counts from the cause, also while a start step blocks.
func TestEndLimitCountsFromTheCause(t *testing.T) {
	ta := newTestApp(t)
	ta.options.EndLimit = 100 * time.Millisecond
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	ta.replace("engine", then(ta.start("engine"), func(_ context.Context, a *app) error {
		a.quit()
		for { // as on a network drive that is gone
			select {
			case <-hang:
				return nil
			case <-time.After(time.Millisecond):
				a.atEnd(func(e *ends) { e.closePage = func() {} }) // a late end
			}
		}
	}))
	code := make(chan int, 1)
	go func() { code <- ta.run(t.Context()) }()
	select {
	case got := <-code:
		if got != 0 {
			t.Fatalf("code = %d", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the end waits for the blocked step")
	}
	// The show step never ran; of the others, what cannot wait is ended.
	want := slices.Concat(stepNames[:5], []string{"saveTotals", "killBrowser", "releaseLock", "closeServer"})
	if !slices.Equal(ta.calls, want) {
		t.Errorf("calls = %v, want %v", ta.calls, want)
	}
}

func TestLogHoldsNoPathOfAFailedStep(t *testing.T) {
	const path = "/home/ana/segredo.txt"
	for name, failure := range map[string]error{
		"path error": fmt.Errorf("add %s: %w", path, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}),
		"link error": &fatalError{text.ErrNoBrowser, &os.LinkError{Op: "rename", Old: path, New: path, Err: fs.ErrExist}},
	} {
		t.Run(name, func(t *testing.T) {
			ta := newTestApp(t)
			ta.replace("engine", func(context.Context, *app) error { return failure })
			if code := ta.run(t.Context()); code != 1 {
				t.Fatalf("code = %d", code)
			}
			records := ta.log(t, logName)
			if !strings.Contains(records, "msg=fatal") || strings.Contains(records, "segredo") ||
				strings.Contains(ta.stderr.String(), "segredo") {
				t.Errorf("log = %q, stderr = %q", records, ta.stderr.String())
			}
		})
	}
}

func TestLogCreatedAndRunBeforeKept(t *testing.T) {
	ta := newTestApp(t)
	for _, version := range []string{"first", "second", "third"} {
		ta.replace("show", func(_ context.Context, a *app) error {
			a.log.Info(version)
			a.quit()
			return nil
		})
		if code := ta.run(t.Context()); code != 0 {
			t.Fatalf("code = %d", code)
		}
	}
	current, before := ta.log(t, logName), ta.log(t, logName+oldLogSuffix)
	for _, want := range []string{"msg=start", "version=" + build.Version, "msg=third", "msg=end"} {
		if !strings.Contains(current, want) {
			t.Errorf("log lacks %q: %q", want, current)
		}
	}
	if strings.Contains(current, "msg=second") || !strings.Contains(before, "msg=second") ||
		strings.Contains(before, "msg=first") {
		t.Errorf("log = %q, before = %q", current, before)
	}
	for _, name := range []string{logName, logName + oldLogSuffix} {
		info, err := os.Stat(filepath.Join(ta.options.DataDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if runtimeHasModes && info.Mode().Perm() != 0o600 {
			t.Errorf("mode of %s = %v", name, info.Mode())
		}
	}
}

func TestSecondStartAppendsToTheLog(t *testing.T) {
	ta := newTestApp(t)
	if code := ta.run(t.Context()); code != 0 {
		t.Fatalf("code = %d", code)
	}
	first := ta.log(t, logName)
	ta.calls = nil
	ta.replace("lock", func(context.Context, *app) error {
		return fmt.Errorf("start: %w", instance.ErrHandedOver)
	})
	if code := ta.run(t.Context()); code != 0 {
		t.Fatalf("code = %d", code)
	}
	if want := []string{"configure", "saveTotals"}; !slices.Equal(ta.calls, want) {
		t.Errorf("calls = %v, want %v", ta.calls, want)
	}
	records := ta.log(t, logName)
	if !strings.HasPrefix(records, first) || !strings.Contains(records, "paths handed to the running app") {
		t.Errorf("log = %q", records)
	}
	if _, err := os.Stat(filepath.Join(ta.options.DataDir, logName+oldLogSuffix)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("log of the run before: %v", err)
	}
	if ta.stderr.Len() != 0 {
		t.Errorf("stderr = %q", ta.stderr.String())
	}
}

func TestLogOnATerminal(t *testing.T) {
	ta := newTestApp(t)
	ta.steps.terminal = func(io.Writer) bool { return true }
	if code := ta.run(t.Context()); code != 0 {
		t.Fatalf("code = %d", code)
	}
	if got, want := ta.stderr.String(), ta.log(t, logName); got != want {
		t.Errorf("stderr = %q, log = %q", got, want)
	}
}

func TestLogThatCannotBeOpened(t *testing.T) {
	ta := newTestApp(t)
	if err := os.Mkdir(filepath.Join(ta.options.DataDir, logName), 0o700); err != nil {
		t.Fatal(err)
	}
	// A second start appends to the log. Here it cannot, and ends all the same.
	ta.replace("lock", func(context.Context, *app) error { return instance.ErrHandedOver })
	if code := ta.run(t.Context()); code != 0 {
		t.Fatalf("code = %d", code)
	}
}

func TestPathArguments(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	absolute := filepath.Join(work, "elsewhere", "b.txt")
	ta := newTestApp(t, "a.txt", "", "Meus programas/relatório ção.txt", absolute, "--help", "missing/")
	var paths []string
	ta.replace("engine", func(_ context.Context, a *app) error {
		paths = a.paths
		return nil
	})
	if code := ta.run(t.Context()); code != 0 {
		t.Fatalf("code = %d", code)
	}
	want := []string{
		filepath.Join(work, "a.txt"),
		filepath.Join(work, "Meus programas", "relatório ção.txt"),
		absolute,
		filepath.Join(work, "--help"),
		filepath.Join(work, "missing"),
	}
	if !slices.Equal(paths, want) {
		t.Errorf("paths = %q, want %q", paths, want)
	}
	// The log never names a file.
	if records := ta.log(t, logName); strings.Contains(records, "a.txt") || !strings.Contains(records, "paths=5") {
		t.Errorf("log = %q", records)
	}
}

// The real steps run in the tests of start_test.go.
func TestRunThatASignalEndsBeforeItsSteps(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	dir := filepath.Join(t.TempDir(), "Drop")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := Run(ctx, Options{DataDir: dir, Stderr: &stderr}); code != 0 {
		t.Fatalf("code = %d, stderr = %q", code, stderr.String())
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if runtimeHasModes && info.Mode().Perm() != 0o700 {
		t.Errorf("mode = %v", info.Mode())
	}
}
