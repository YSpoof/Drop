// Package desktop is the desktop app of Drop.
package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"drop/internal/build"
	"drop/internal/config"
	"drop/internal/desktop/instance"
	"drop/internal/desktop/window"
	"drop/internal/publicip"
	"drop/internal/text"
)

const (
	versionFlag = "--version"
	// endLimit is how long the end of the app may take, counted from its cause.
	// It is shorter than the time that a second start waits.
	endLimit = 8 * time.Second
	// urgentWait bounds each of the four things done after the end limit.
	urgentWait = 200 * time.Millisecond
)

// Options are what Run takes from outside. The zero value of each field except
// Args stands for what the computer provides.
type Options struct {
	// Args are the arguments without the program name.
	Args []string
	// Stdout and Stderr default to the standard streams of the process.
	Stdout, Stderr io.Writer
	// Getenv reads the environment. It defaults to os.Getenv.
	Getenv func(string) string
	// DataDir replaces the data directory of the user.
	DataDir string
	// EndLimit replaces the 8 seconds that the end of the app may take.
	EndLimit time.Duration

	// Tests of this package replace the fields below.

	config         config.Options
	addressService string // see feedConfig
	browsers       func() []window.Browser
	// dialogs and openPage are those of the system when they are nil. openPage
	// opens an address in the default browser.
	dialogs  *dialogs
	openPage func(ctx context.Context, address string) error
	// after calls a function on a goroutine of its own after some time. It is the
	// clock of the fallback.
	after func(time.Duration, func())
}

func (o Options) withDefaults() Options {
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.EndLimit == 0 {
		o.EndLimit = endLimit
	}
	if o.config.Getenv == nil {
		o.config.Getenv = o.Getenv
	}
	if o.addressService == "" {
		o.addressService = publicip.Service
	}
	if o.browsers == nil {
		o.browsers = window.Find
	}
	if o.after == nil {
		o.after = func(d time.Duration, f func()) { time.AfterFunc(d, f) }
	}
	return o
}

// app is one run of the app: what its steps share.
type app struct {
	options Options
	// dataDir exists and only its owner can use it.
	dataDir string
	// paths are the files and folders of the arguments, absolute. They may not
	// exist.
	paths []string
	// log writes to desktop.log; logFile says what it must never hold.
	log    *slog.Logger
	cancel context.CancelCauseFunc
	// limit ends when the end of the app has taken too long.
	limit context.Context

	// What the steps have set, in their order. Nothing reads a field before its
	// step is done.

	server   config.Server
	store    *config.Store
	mux      *http.ServeMux // of the local server
	local    *Server
	window   *window.Window // nil when the page is in the default browser
	fallback *fallback      // nil with a window

	// mu guards the fields below: a step that is left behind may still set an
	// end, and second starts are served beside the steps.
	mu    sync.Mutex
	ends  ends
	early []string      // the paths of second starts until files is set
	files *desktopFiles // set by the engine step
	shown bool          // a second start has to show the page again
}

// atEnd lets a step set the ends of its parts.
func (a *app) atEnd(set func(*ends)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	set(&a.ends)
}

// startedEnds returns the ends of the parts that run. One that is set later is
// not called: the process ends.
func (a *app) startedEnds() ends {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ends
}

// quit ends the app normally. It does nothing when the app is ending already.
func (a *app) quit() { a.cancel(nil) }

// fail ends the app because of an error. message is a sentence of internal/text
// for the user, err is for the log. It does nothing when the app is ending
// already.
func (a *app) fail(message string, err error) { a.cancel(&fatalError{message, err}) }

// fatalError is an error that ends the app. A step returns one to choose the
// sentence that the user reads; any other error of a step gets
// text.ErrDesktopStart.
type fatalError struct {
	message string
	err     error
}

func (e *fatalError) Error() string { return fmt.Sprintf("%s (%v)", e.message, e.err) }

func (e *fatalError) Unwrap() error { return e.err }

func asFatal(err error) *fatalError {
	if failure, ok := errors.AsType[*fatalError](err); ok {
		return failure
	}
	return &fatalError{text.ErrDesktopStart(text.ErrorDetail(err)), err}
}

// step starts one part of the app. It returns soon after ctx ends, else it is
// left behind when the end limit passes. It sets the ends of a part with a.atEnd
// as soon as that part runs, also when it fails afterwards. A step that returns
// instance.ErrHandedOver ends the app normally.
type step func(ctx context.Context, a *app) error

// steps is the start of the app in the order of design D2, and the two things
// around it that tests replace.
type steps struct {
	// configure checks the server address.
	configure step
	// lock takes the lock of the data directory, or hands the paths to the
	// running app. It then serves second starts and opens the configuration.
	lock step
	// listen starts the local server and draws the secret.
	listen step
	// browse finds and starts a browser, or uses the fallback.
	browse step
	// engine creates the engine and adds the paths of the arguments.
	engine step
	// show sets the cookie, loads the page and counts the start.
	show step
	// fatal shows the sentence of an error that ends the app, until ctx ends.
	fatal func(ctx context.Context, message string)
	// terminal reports whether the records of the log belong on stream too.
	terminal func(stream io.Writer) bool
}

func defaultSteps(o Options) steps {
	return steps{
		configure: configure,
		lock:      lock,
		listen:    listen,
		browse:    browse,
		engine:    startEngine,
		show:      show,
		fatal:     fatalMessage(o.Stderr),
		terminal:  isTerminal,
	}
}

// ends holds what ends the parts that have started, in the order of design D2.
// A nil function belongs to a part that does not run.
type ends struct {
	closeSocket  func() // of the single instance, so that a new start waits
	closePage    func() // cancels an open dialog and sends quitting
	endSession   func() // bye, leave, unhost, at most 2 seconds
	closeEngine  func() // also waits for engines that are still closing
	saveTotals   func() // may run while closeEngine runs
	closeBrowser func() // ends its processes after 2 seconds
	closeServer  func()
	releaseLock  func() // may run while any other function runs
	// killBrowser ends the processes of the browser at once. It is called only
	// when the limit passed, also while or after closeBrowser ran.
	killBrowser func()
}

// run calls the functions in order. When limit ends first, it leaves the running
// one behind, saves the totals, ends the browser by force, releases the lock,
// closes the server and reports false.
func (e ends) run(limit context.Context) bool {
	var mu sync.Mutex // guards the functions of e, which are called once
	done := make(chan struct{})
	go func() {
		for _, end := range []*func(){
			&e.closeSocket, &e.closePage, &e.endSession, &e.closeEngine,
			&e.saveTotals, &e.closeBrowser, &e.closeServer, &e.releaseLock,
		} {
			mu.Lock()
			if limit.Err() != nil {
				mu.Unlock()
				return
			}
			next := *end
			*end = nil
			mu.Unlock()
			if next != nil {
				next()
			}
		}
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-limit.Done():
	}
	mu.Lock()
	urgent := []func(){e.saveTotals, e.killBrowser, e.releaseLock, e.closeServer}
	mu.Unlock()
	for _, end := range urgent {
		if end != nil {
			within(urgentWait, end)
		}
	}
	return false
}

// within calls f and waits for it for at most d.
func within(d time.Duration, f func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(d):
	}
}

// Run is the desktop app. It runs until a part of it or ctx ends it, and returns
// the exit code: 1 after an error that it showed to the user, else 0. When a
// part does not start or end in time, Run leaves its goroutines behind, so the
// process has to end after Run returns.
func Run(ctx context.Context, o Options) int {
	o = o.withDefaults()
	return run(ctx, o, defaultSteps(o))
}

func run(ctx context.Context, o Options, s steps) int {
	if slices.Contains(o.Args, versionFlag) {
		printLine(o.Stdout, text.Version(build.Version)+" "+text.ClientRelease(build.ClientVersion))
		return 0
	}

	dir, err := prepareDataDir(o)
	if err != nil {
		s.fatal(ctx, asFatal(err).message)
		return 1
	}
	file := newLogFile(dir)
	var records io.Writer = file
	if s.terminal(o.Stderr) {
		records = io.MultiWriter(file, o.Stderr)
	}
	outer := ctx
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// The limit of the end counts from its cause.
	limit, expire := context.WithCancel(context.Background())
	defer expire()
	context.AfterFunc(ctx, func() { time.AfterFunc(o.EndLimit, expire) })

	a := &app{options: o, dataDir: dir, log: slog.New(slog.NewTextHandler(records, nil)), cancel: cancel, limit: limit}
	a.paths = absolutePaths(o.Args, a.log)
	a.log.Info("start", "version", build.Version, "client", build.ClientVersion,
		"system", runtime.GOOS, "paths", len(a.paths))

	// The log of the run before is moved away only by the app that holds the
	// lock: a second start must leave the log of the running app in place.
	keepLog := func(context.Context, *app) error {
		if err := file.open(true); err != nil {
			a.log.Warn("log file", "err", err)
		}
		return nil
	}
	// The steps run beside this goroutine, so that one that blocks, as on a
	// network drive that is gone, cannot keep the app from ending.
	started := make(chan struct{})
	go func() {
		defer close(started)
		for _, start := range []step{s.configure, s.lock, keepLog, s.listen, s.browse, s.engine, s.show} {
			if ctx.Err() != nil {
				break
			}
			switch err := start(ctx, a); {
			case errors.Is(err, instance.ErrHandedOver):
				a.log.Info("paths handed to the running app")
				a.quit()
			case err != nil:
				cancel(asFatal(err))
			}
		}
	}()
	<-ctx.Done()
	select {
	case <-started:
	case <-limit.Done():
	}

	cause := context.Cause(ctx)
	a.log.Info("end", "cause", text.ErrorDetail(cause))
	if !a.startedEnds().run(limit) {
		a.log.Warn("the end took too long", "limit", o.EndLimit)
	}
	failure, failed := errors.AsType[*fatalError](cause)
	if failed {
		a.log.Error("fatal", "message", failure.message, "err", text.ErrorDetail(failure))
	}
	if err := file.close(); err != nil {
		a.log.Warn("log file", "err", err)
	}
	if !failed {
		return 0
	}
	// The message comes last: it waits for the user, and the lock is free. A
	// signal closes it.
	s.fatal(outer, failure.message)
	return 1
}

// prepareDataDir creates the data directory, for its owner only.
func prepareDataDir(o Options) (string, error) {
	dir := o.DataDir
	if dir == "" {
		var err error
		if dir, err = dataDir(o.Getenv); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, os.Chmod(dir, 0o700)
}

// absolutePaths returns the paths that args name. Every argument is a path; an
// empty one names nothing and is left out, because it would stand for the
// working directory.
func absolutePaths(args []string, log *slog.Logger) []string {
	var paths []string
	for _, arg := range args {
		if arg == "" {
			continue
		}
		path, err := filepath.Abs(arg)
		if err != nil {
			// Only a relative path without a working directory gets here.
			log.Warn("argument left out", "err", err)
			continue
		}
		paths = append(paths, path)
	}
	return paths
}
