package enginetest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/chromedp"
)

const (
	defaultTimeout = 60 * time.Second
	closeTimeout   = 20 * time.Second
)

// Profile is a Chrome profile with its download folder. It outlives the
// browsers that use it, so a second Start finds the storage of the first.
type Profile struct {
	// Downloads is the folder that receives the downloads.
	Downloads string
	dir       string
}

// NewProfile makes an empty profile below $GOTMPDIR, removed at the end of the
// test.
func NewProfile(t testing.TB) *Profile {
	t.Helper()
	skipWithoutWeb(t)
	// The system's /tmp is in memory and has a small quota.
	base := os.Getenv("GOTMPDIR")
	if base == "" {
		t.Fatal("GOTMPDIR is not set: run the tests with make test-web")
	}
	dir, err := os.MkdirTemp(base, "web-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	p := &Profile{Downloads: filepath.Join(dir, "downloads"), dir: dir}
	for _, sub := range []string{p.Downloads, filepath.Join(dir, "tmp")} {
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// Download is a finished download.
type Download struct {
	// Name is the file name that the page suggested.
	Name string
	// Path is where the file lies.
	Path string
}

// Browser is a running headless Chrome.
type Browser struct {
	ctx       context.Context
	close     func()
	downloads chan Download

	mu       sync.Mutex
	problems []string
}

// Start starts Chrome with the profile. At the end of the test the browser is
// closed, and each problem that Problems did not take fails the test. A profile
// takes one running browser at a time.
func (p *Profile) Start(t testing.TB) *Browser {
	t.Helper()
	chrome, err := findChrome()
	if err != nil {
		t.Fatal(err)
	}
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]),
		chromedp.ExecPath(chrome),
		chromedp.UserDataDir(filepath.Join(p.dir, "profile")),
		// With a session bus Chrome moves itself into a systemd scope of its
		// own, outside the limits of run.sh.
		chromedp.Env("DBUS_SESSION_BUS_ADDRESS=disabled:", "TMPDIR="+filepath.Join(p.dir, "tmp")),
		// The last part lets two peers connect without multicast.
		chromedp.Flag("disable-features", "Translate,BlinkGenPropertyTrees,WebRtcHideLocalIpsWithMdns"),
	)
	// Not t.Context, which ends before the cleanups: Chrome has to shut down
	// cleanly to keep the profile.
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	ctx, cancel := chromedp.NewContext(allocCtx)
	b := &Browser{ctx: ctx, downloads: make(chan Download, 1024)}
	b.close = sync.OnceFunc(func() {
		timed, stop := context.WithTimeout(ctx, closeTimeout)
		defer stop()
		if err := chromedp.Cancel(timed); err != nil {
			b.report("close chrome: %v", err)
		}
		cancel()
		cancelAlloc()
	})
	t.Cleanup(func() {
		b.Close()
		for _, problem := range b.Problems() {
			t.Error(problem)
		}
	})
	if err := b.start(p.Downloads); err != nil {
		t.Fatalf("start chrome: %v", err)
	}
	return b
}

func (b *Browser) start(downloads string) error {
	// The first Run starts the process, and its context must not time out.
	if err := chromedp.Do(b.ctx); err != nil {
		return err
	}
	names := map[string]string{}
	err := chromedp.ListenBrowser(b.ctx, func(ev any) {
		switch ev := ev.(type) {
		case *browser.EventDownloadWillBegin:
			names[ev.GUID] = ev.SuggestedFilename
		case *browser.EventDownloadProgress:
			switch ev.State {
			case browser.DownloadProgressStateCompleted:
				b.downloads <- Download{Name: names[ev.GUID], Path: filepath.Join(downloads, ev.GUID)}
			case browser.DownloadProgressStateCanceled:
				b.report("download canceled: %s", names[ev.GUID])
			}
		}
	})
	if err != nil {
		return err
	}
	enabled := true
	_, err = chromedp.CallBrowser(b.ctx, browser.SetDownloadBehavior, browser.SetDownloadBehaviorParams{
		Behavior:      browser.SetDownloadBehaviorBehaviorAllowAndName,
		DownloadPath:  downloads,
		EventsEnabled: &enabled,
	})
	return err
}

// Close shuts Chrome down and waits until its process has ended.
func (b *Browser) Close() { b.close() }

// PID returns the process ID of Chrome.
func (b *Browser) PID() int {
	return chromedp.FromContext(b.ctx).Browser.Process().Pid
}

// Download waits for the next finished download of any page.
func (b *Browser) Download(t testing.TB) Download {
	t.Helper()
	select {
	case d := <-b.downloads:
		return d
	case <-time.After(defaultTimeout):
		t.Fatalf("no download finished within %v", defaultTimeout)
		return Download{}
	}
}

// Problems returns and forgets what went wrong in the browser so far: uncaught
// errors, failed requests, canceled downloads and crashed pages. A test that
// expects one takes it here.
func (b *Browser) Problems() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	problems := b.problems
	b.problems = nil
	return problems
}

func (b *Browser) report(format string, args ...any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.problems = append(b.problems, fmt.Sprintf(format, args...))
}

// findChrome returns the browser of $DROP_CHROME, or the first installed one.
func findChrome() (string, error) {
	names := []string{"google-chrome-stable", "google-chrome", "chromium", "chromium-browser"}
	if chosen := os.Getenv("DROP_CHROME"); chosen != "" {
		names = []string{chosen}
	}
	var errs error
	for _, name := range names {
		found, err := exec.LookPath(name)
		if err == nil {
			return found, nil
		}
		errs = cmp.Or(errs, err)
	}
	return "", errors.Join(errors.New("no browser found: install Chrome or set DROP_CHROME to its executable"), errs)
}
