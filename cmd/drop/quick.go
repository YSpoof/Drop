package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"drop/internal/clipboard"
	"drop/internal/text"
	"drop/internal/tui"
)

// quickEndLimit is how long the end of a session waits to tell the peer.
const quickEndLimit = 2 * time.Second

// quickDeps is what quick mode takes from this computer and from the rest of
// the program.
type quickDeps struct {
	newSession tui.NewSession
	// copy puts text on the clipboard.
	copy func(ctx context.Context, text string) error
	// rawMode puts the terminal of stdin into raw mode and returns what puts it
	// back. It is nil when stdin is not a terminal, which is then not read.
	rawMode func() (restore func(), err error)
	// isTerminal reports whether a standard stream is a terminal.
	isTerminal func(stream any) bool
	// signals delivers the signals that end the session.
	signals <-chan os.Signal
}

// quickMode is quick mode on this computer.
func quickMode(ctx context.Context, l launch, newSession tui.NewSession) error {
	// A closed standard output must fail the write instead of ending the
	// process with the terminal raw. Ignored, not delivered: a clipboard
	// tool that closes its pipe must not end the session.
	signal.Ignore(syscall.SIGPIPE)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	d := quickDeps{newSession: newSession, copy: clipboard.Copy, signals: signals, isTerminal: isTerminal}
	if isTerminal(l.stdin) {
		d.rawMode = rawMode(int(l.stdin.(*os.File).Fd()))
	}
	return runQuick(ctx, l, d)
}

func rawMode(fd int) func() (func(), error) {
	return func() (func(), error) {
		state, err := term.MakeRaw(fd)
		if err != nil {
			return nil, err
		}
		return func() { _ = term.Restore(fd, state) }, nil
	}
}

// engineFailure is the detail of a tui.FailureEvent, the cause with which it
// cancels the run.
type engineFailure string

func (f engineFailure) Error() string { return string(f) }

// quick is the state of one run of quick mode.
type quick struct {
	launch       launch
	deps         quickDeps
	downloadLink string
	session      tui.Session
	// outEnd and errEnd end the lines of stdout and stderr.
	outEnd, errEnd string
	// broken is why stdout can no longer be written.
	broken error
	// copies delivers what is left to do after a copy.
	copies chan func()

	code     string
	peer     string
	device   string // the identifier of the last peer
	notified bool   // the update notice was printed
	// connected is set once a link to a peer was open.
	connected bool
	// offering is set while a link is open whose peer has not told all that it
	// had to offer when the link opened.
	offering   bool
	lost       bool // the link is being re-established
	serverLost bool
	// askedToLeave is set after a first Ctrl+C.
	askedToLeave bool

	// files are the AddedIDs of the files from the command line, and folders
	// its added folders by AddedID.
	files   map[string]bool
	folders map[string]folder
	// uploads are the own files, by the AddedID of a file from the command line,
	// and by AddedID and name for a file of a folder. A file that changed comes
	// back as a new item and takes its place again.
	uploads map[string]*upload
	items   map[string]*upload // the same uploads, by item ID

	downloads map[string]*download // by item ID
	order     []string             // the IDs of downloads, as they were offered
	// failed has the names whose last download failed. A file that arrives under
	// a name repairs an earlier failure.
	failed map[string]bool
	// refused has every file that failed. The engine does not download such a
	// content again by itself.
	refused map[file]bool
}

func newQuick(l launch, d quickDeps) *quick {
	return &quick{
		launch:       l,
		deps:         d,
		downloadLink: l.server.DownloadLink(runtime.GOOS),
		outEnd:       "\n",
		errEnd:       "\n",
		copies:       make(chan func()),
		files:        map[string]bool{},
		folders:      map[string]folder{},
		uploads:      map[string]*upload{},
		items:        map[string]*upload{},
		downloads:    map[string]*download{},
		failed:       map[string]bool{},
		refused:      map[file]bool{},
	}
}

// runQuick runs one session and prints what happens in it. It returns when the
// program is to end, with the session ended and the terminal restored, also
// after a panic or a failure of the engine. See mode for the error.
func runQuick(ctx context.Context, l launch, d quickDeps) (err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// Deferred before the rest, so it runs when the session has ended and the
	// terminal is restored.
	defer func() {
		var detail, report string
		if panicked := recover(); panicked != nil {
			detail = fmt.Sprint(panicked)
			report = fmt.Sprintf("panic: %s\n\n%s", detail, debug.Stack())
		} else if failure, ok := errors.AsType[engineFailure](context.Cause(ctx)); ok {
			detail = string(failure)
			report = text.CleanBlock(detail)
		} else {
			return
		}
		fmt.Fprintln(l.stderr, report)
		err = errors.New(text.ErrInternal(detail))
	}()
	q := newQuick(l, d)
	var keys <-chan string
	if d.rawMode != nil {
		restore, err := d.rawMode()
		if err != nil {
			return errors.New(text.ErrInternal(err.Error()))
		}
		defer restore()
		// A raw terminal does not return to the left margin by itself. A file
		// or a pipe gets plain line breaks.
		if d.isTerminal(l.stdout) {
			q.outEnd = "\r\n"
		}
		if d.isTerminal(l.stderr) {
			q.errEnd = "\r\n"
		}
		keys = readKeys(ctx, l.stdin)
	}
	queue := tui.NewQueue()
	q.session = d.newSession(l.downloadDir, func(e tui.Event) {
		// A failure is not queued: it can come from any goroutine, also while
		// the session ends, when nothing reads the queue.
		if failure, ok := e.(tui.FailureEvent); ok {
			cancel(engineFailure(failure.Detail))
			return
		}
		queue.Push(e)
	})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), quickEndLimit)
		defer cancel()
		q.session.End(ctx)
	}()
	q.session.SetAutoDownload(true)
	// Before the link opens, so the files are among the offers that the peer
	// gets first: an interrupted download of one of them then continues.
	q.addPaths()
	if l.options.host {
		q.session.Host()
	} else {
		q.session.Join(l.options.code)
	}

	for q.broken == nil {
		select {
		case <-queue.Ready():
			if done, err := q.handle(queue.Take()); done {
				return err
			}
		case read := <-keys:
			if q.typed(ctx, read) {
				return nil
			}
		case finish := <-q.copies:
			finish()
		case <-d.signals:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
	return errors.New(text.ErrInternal(q.broken.Error()))
}

// handle applies one batch of events. It reports whether the program is to end,
// and then with which error.
func (q *quick) handle(events []tui.Event) (done bool, err error) {
	for _, e := range events {
		if ended, ok := e.(tui.SessionEndedEvent); ok {
			return true, q.sessionEnded(ended)
		}
		q.apply(e)
	}
	if q.complete() {
		return true, q.result()
	}
	return false, nil
}

// out prints a result line to stdout. The run ends when that fails.
func (q *quick) out(line string) {
	if err := printLine(q.launch.stdout, line, q.outEnd); err != nil {
		q.broken = err
	}
}

// warn prints a failure, a copy result or a notice to stderr. A failed write
// has nowhere to be reported.
func (q *quick) warn(line string) { _ = printLine(q.launch.stderr, line, q.errEnd) }

// printLine is the only way quick mode writes a line.
func printLine(w io.Writer, line, end string) error {
	_, err := io.WriteString(w, strings.ReplaceAll(line, "\n", end)+end)
	return err
}
