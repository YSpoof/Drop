package window

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// probeLimit is the longest time from the start of a browser to its first
	// answer.
	probeLimit = 10 * time.Second
	// minVersion is the oldest version that can show the page.
	minVersion = 119
	// closeLimit is the time that a browser gets to end by itself.
	closeLimit = 2 * time.Second
	// killLimit is the longest wait for the end of a killed browser.
	killLimit = 2 * time.Second

	// firstPage is the page that the window opens with. The real address goes
	// over the pipe, because every user of the computer can read arguments.
	firstPage       = "data:text/html,Drop"
	profileArgument = "--user-data-dir="
	// profileDirectory is the profile that a browser uses in its user data
	// directory.
	profileDirectory = "Default"
)

// ErrNoBrowser means that no installed browser is usable. Its text also names
// the reason for each one that was tried.
var ErrNoBrowser = errors.New("no usable browser")

var (
	errExited   = errors.New("the browser exited before it answered")
	errNoAnswer = errors.New("the browser did not answer in time")
)

// Options says how a browser is started.
type Options struct {
	// DataDir is the data directory of Drop. The profiles are below it. The
	// caller must hold the lock of this directory, because a browser that still
	// uses the profile is ended.
	DataDir string
	// Args are arguments beyond those that every start has. Tests use them.
	Args []string
	// Log gets a line for each browser that is not usable, and for what happens
	// to the window. It never gets the cookie.
	Log *slog.Logger

	// URL is the address of the page. Only documents of its origin are loaded.
	URL string
	// Cookie is set for the host of URL before each load that Drop starts.
	Cookie Cookie
	// Report gets each event of the window, one at a time and in order. It must
	// return soon and must not call the window.
	Report func(Event)
	// Now is the clock that counts the crashes of the page. Nil means time.Now.
	Now func() time.Time

	// cookieLimit is the time for one try to set the cookie. 0 means callLimit.
	cookieLimit time.Duration
}

// Cookie is the cookie that gives the page access to the local server.
type Cookie struct{ Name, Value string }

// running is a browser that was started and answers on its pipe, with its
// window. The channels tell what the events of the browser said; they never make
// the goroutine that reads the pipe wait.
type running struct {
	browser Browser
	profile string
	pipe    *pipe
	process *process
	log     *slog.Logger

	origin  string // the only origin that documents may come from
	target  string // the page in the window
	session string // the DevTools session of that page

	cookieLimit time.Duration
	status      atomic.Int64 // of the last response for the page, 0 while there is none

	detached chan struct{} // closed when the window is gone
	crashed  chan struct{} // the page crashed
	strayed  chan struct{} // the window shows a page of another origin
}

// startFirst starts the first usable one of the browsers. A browser that is not
// usable is ended before the next one is tried. A window that the user closed
// says nothing about the browser, so no other one is tried after that.
func startFirst(ctx context.Context, browsers []Browser, options Options) (*running, error) {
	refused := []error{ErrNoBrowser}
	for _, browser := range browsers {
		r, err := start(ctx, browser, options)
		if err == nil {
			return r, nil
		}
		if errors.Is(err, ErrClosed) {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		options.Log.Warn("browser is not usable", "path", browser.Path, "error", err)
		refused = append(refused, fmt.Errorf("%s: %w", browser.Path, err))
	}
	return nil, errors.Join(refused...)
}

// start starts one browser, checks that it is usable and takes over its window.
// When that fails, start ends the browser. It fails with ErrClosed when the user
// closed the window meanwhile. The context limits only the start.
func start(ctx context.Context, browser Browser, options Options) (*running, error) {
	r, err := launch(ctx, browser, options)
	if err != nil {
		return nil, err
	}
	if err := r.attach(ctx); err != nil {
		if r.windowClosed(ctx) {
			err = ErrClosed
		}
		r.kill()
		return nil, err
	}
	return r, nil
}

// launch starts one browser and checks that it answers and is new enough. When
// it is not, launch ends it and fails.
func launch(ctx context.Context, browser Browser, options Options) (*running, error) {
	profile, err := makeProfile(options.DataDir, browser.Kind)
	if err != nil {
		return nil, err
	}
	process, from, to, err := startProcess(browser.Path, profile, append(arguments(profile), options.Args...))
	if err != nil {
		return nil, err
	}
	r := newRunning(newPipe(from, to), process, options)
	r.browser, r.profile = browser, profile
	if err := r.probe(ctx); err != nil {
		r.kill()
		return nil, err
	}
	return r, nil
}

func newRunning(pipe *pipe, process *process, options Options) *running {
	return &running{
		pipe:        pipe,
		process:     process,
		log:         options.Log,
		origin:      originOf(options.URL),
		cookieLimit: cmp.Or(options.cookieLimit, callLimit),
		detached:    make(chan struct{}),
		crashed:     make(chan struct{}, 1),
		strayed:     make(chan struct{}, 1),
	}
}

// makeProfile creates the profile directory of a browser, readable by its owner
// only, and returns its absolute path.
func makeProfile(dataDir string, kind Kind) (string, error) {
	profile, err := filepath.Abs(filepath.Join(dataDir, "browser", string(kind)))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return "", err
	}
	return profile, os.Chmod(profile, 0o700)
}

// arguments returns the arguments of a browser. They hold nothing secret.
func arguments(profile string) []string {
	args := []string{
		"--app=" + firstPage,
		profileArgument + profile,
		"--remote-debugging-pipe",
		"--no-first-run",
		"--no-default-browser-check",
		"--hide-crash-restore-bubble",
	}
	if runtime.GOOS == "linux" {
		args = append(args, "--class=br.com.lzart.drop")
	}
	// The size would override the one that the browser saved in its settings.
	if _, err := os.Stat(filepath.Join(profile, profileDirectory, "Preferences")); errors.Is(err, os.ErrNotExist) {
		args = append(args, "--window-size=1024,768")
	}
	return args
}

// Identifier returns the name that a browser of this kind itself gives the window
// of Drop, for the StartupWMClass of the entry in the applications menu. Chrome,
// Chromium and Edge build it as <constant>-<host>_<path>-<profile directory>
// from the first address of the window, which stays after a navigation, and
// write "_" for the characters of host and path that a file name cannot have.
// Up to Chromium 159 it is the app id on Wayland; from 160 on --class takes its
// place, and the entry is then found by its file name.
func Identifier(kind Kind) string {
	constant := "chrome"
	if kind == Edge {
		constant = "msedge"
	}
	// A data address has no host, and its path is all after the scheme. Of the
	// characters of this one only "/" is replaced.
	_, path, _ := strings.Cut(firstPage, ":")
	return constant + "-_" + strings.ReplaceAll(path, "/", "_") + "-" + profileDirectory
}

// probe checks that the browser answers on its pipe and is new enough. It fails
// at once when the browser exits.
func (r *running) probe(ctx context.Context) error {
	ctx, cancel := context.WithTimeoutCause(ctx, probeLimit, errNoAnswer)
	defer cancel()
	ctx, exited := context.WithCancelCause(ctx)
	defer exited(nil)
	go func() {
		select {
		case <-r.process.exited:
			exited(errExited)
		case <-ctx.Done():
		}
	}()
	var version struct {
		Product string `json:"product"` // such as "Chrome/159.0.8154.112"
	}
	if err := r.pipe.call(ctx, "", "Browser.getVersion", nil, &version); err != nil {
		return err
	}
	_, number, _ := strings.Cut(version.Product, "/")
	number, _, _ = strings.Cut(number, ".")
	major, err := strconv.Atoi(number)
	if err != nil {
		return fmt.Errorf("unknown version %q", version.Product)
	}
	if major < minVersion {
		return fmt.Errorf("version %d is older than %d", major, minVersion)
	}
	r.log.Info("browser", "path", r.browser.Path, "version", version.Product)
	return nil
}

// close asks the browser to end, which lets it save its profile, and kills what
// is left after closeLimit or at the end of the context. It returns after
// closeLimit and killLimit at the latest.
func (r *running) close(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, closeLimit)
	defer cancel()
	_ = r.pipe.call(ctx, "", "Browser.close", nil, nil) // the end counts, not the answer
	select {
	case <-r.process.exited:
	case <-ctx.Done():
	}
	r.kill()
}

// kill ends the browser and everything it started without asking. It returns
// after killLimit at the latest.
func (r *running) kill() {
	r.process.kill()
	select {
	case <-r.process.exited:
	case <-time.After(killLimit):
	}
	r.pipe.close()
}
