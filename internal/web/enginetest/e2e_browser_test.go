package enginetest_test

import (
	"encoding/json/v2"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

// engineTab is a tab with the page of enginePage.js, in Chrome or in Firefox.
type engineTab interface {
	// run runs statements, which can use await.
	run(statements string)
	// want compares the value of an expression, as JSON.
	want(expression, want string)
	// json returns the value of an expression as JSON.
	json(expression string) string
	// Wait waits until a condition is truthy.
	Wait(t testing.TB, condition string)
	// limit changes how long each of these may take.
	limit(time.Duration)
}

// value returns the value of an expression in the tab.
func value[T any](t *testing.T, tab engineTab, expression string) T {
	t.Helper()
	var got T
	raw := tab.json(expression)
	if err := json.Unmarshal([]byte(raw), &got, json.MatchCaseInsensitiveNames(true)); err != nil {
		t.Fatalf("%s is %s: %v", expression, raw, err)
	}
	return got
}

func (p feedTab) json(expression string) string {
	p.t.Helper()
	return enginetest.Eval[string](p.t, p.Page, `Promise.resolve(`+expression+`).then((value) => JSON.stringify(value) ?? "null")`)
}

func (p feedTab) limit(timeout time.Duration) { p.Timeout = timeout }

// The states of a download in the list of its browser.
const (
	savedWhole = "completed"
	// savedCut is one that the browser shows as canceled or, in Firefox, failed.
	savedCut     = "cut"
	savedRunning = "inProgress"
)

// savedFileState is a download as the browser itself shows it.
type savedFileState struct {
	// Name is the one that the page asked for.
	Name, State string
	// Path is where the file lies when it is whole.
	Path string
}

func (s savedFileState) String() string { return s.Name + " " + s.State }

// testBrowser is the browser of an enginePair.
type testBrowser interface {
	// open opens a page of testdata that runs a feed.
	open(t *testing.T, server *enginetest.Server, page string) engineTab
	// saved returns the downloads in the order of their start.
	saved(t *testing.T) []savedFileState
	// stopWorkers ends the service workers, as a browser does that needs memory.
	stopWorkers(t *testing.T)
}

// inEachBrowser runs a test in Chrome, and in the Firefox of $DROP_FIREFOX.
func inEachBrowser(t *testing.T, test func(t *testing.T, b testBrowser)) {
	t.Run("chrome", func(t *testing.T) { test(t, startChrome(t)) })
	t.Run("firefox", func(t *testing.T) { test(t, startFirefox(t)) })
}

type chromeBrowser struct {
	*enginetest.Browser
	folder string // of the downloads
	mu     sync.Mutex
	all    []savedFileState
}

// startChrome starts Chrome with a new profile. A canceled download is no problem
// by itself: wantSaved compares them all.
func startChrome(t *testing.T) *chromeBrowser {
	t.Helper()
	profile := enginetest.NewProfile(t)
	b := &chromeBrowser{Browser: profile.Start(t), folder: profile.Downloads}
	t.Cleanup(func() {
		for _, problem := range b.Problems() {
			if !strings.HasPrefix(problem, "download canceled: ") {
				t.Error(problem)
			}
		}
	})
	err := chromedp.ListenBrowser(enginetest.ContextOf(b.Browser), func(ev any) {
		b.mu.Lock()
		defer b.mu.Unlock()
		switch ev := ev.(type) {
		case *browser.EventDownloadWillBegin:
			// The harness lets Chrome name the files by these identifiers.
			path := filepath.Join(profile.Downloads, ev.GUID)
			b.all = append(b.all, savedFileState{Name: ev.SuggestedFilename, State: savedRunning, Path: path})
		case *browser.EventDownloadProgress:
			for i := range b.all {
				if filepath.Base(b.all[i].Path) != ev.GUID {
					continue
				}
				switch ev.State {
				case browser.DownloadProgressStateCompleted:
					b.all[i].State = savedWhole
				case browser.DownloadProgressStateCanceled:
					b.all[i].State = savedCut
				}
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *chromeBrowser) open(t *testing.T, server *enginetest.Server, page string) engineTab {
	t.Helper()
	tab := feedTab{b.Open(t, server.URL+enginetest.AssetPath+"test/"+page), t}
	t.Cleanup(tab.Close)
	tab.Timeout = endToEndTimeout
	tab.Wait(t, `globalThis.tab?.last("resetEnd")`)
	return tab
}

func (b *chromeBrowser) saved(*testing.T) []savedFileState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]savedFileState(nil), b.all...)
}

func (b *chromeBrowser) stopWorkers(t *testing.T) {
	t.Helper()
	enginetest.StopWorkers(t, b.Browser)
}

// cancel is the user who cancels the running download with this name.
func (b *chromeBrowser) cancel(t *testing.T, name string) {
	t.Helper()
	for _, file := range b.saved(t) {
		if file.Name != name || file.State != savedRunning {
			continue
		}
		_, err := chromedp.CallBrowser(enginetest.ContextOf(b.Browser), browser.CancelDownload,
			browser.CancelDownloadParams{GUID: filepath.Base(file.Path)})
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("no running download %q in %v", name, b.saved(t))
}
