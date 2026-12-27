package enginetest

import (
	"bufio"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"drop/internal/web"
)

const mib = 1 << 20

func TestDownloadUnits(t *testing.T) {
	Unit(t, "download_test.js", "downloadWorker_test.js")
}

// downloadSite is an origin with the service worker of the web app.
type downloadSite struct {
	*Server
	// version is a part of the worker, so another one is a deployment.
	version atomic.Int64
	// passable says that requests for a download may go past the worker.
	passable atomic.Bool
}

func newDownloadSite(t *testing.T) *downloadSite {
	t.Helper()
	s := &downloadSite{Server: NewServer(t)}
	script := func(name, body string) {
		s.Handle(name, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Service-Worker-Allowed", "/")
			version := s.version.Load()
			fmt.Fprintf(w, "%s\n// version %d\n", strings.ReplaceAll(body, "testBuild", fmt.Sprint("test", version)), version)
		}))
	}
	worker, err := os.ReadFile(filepath.Join(moduleRoot(t), "internal/web/worker/serviceWorker.js"))
	if err != nil {
		t.Fatal(err)
	}
	script("/worker/serviceWorker.js", string(worker))
	script("/worker/serviceWorkerBuild.js", `export const version = "testBuild", buildFiles = [], publicFiles = [];`)
	app := web.Headers(web.Config{}, web.New(web.Config{}))
	s.Handle("/__download__/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.passable.Load() {
			t.Errorf("the server was asked for %s", r.URL.Path)
		}
		app.ServeHTTP(w, r)
	}))
	return s
}

func (s *downloadSite) load(t *testing.T, d downloader) downloadTab {
	t.Helper()
	return s.loadAt(t, d, "")
}

// loadAt loads the page with a query, "?memory" for the way without a worker.
func (s *downloadSite) loadAt(t *testing.T, d downloader, query string) downloadTab {
	t.Helper()
	tab := d.open(t, s.URL+AssetPath+"test/download.html"+query)
	waitUntil(t, "the service worker", defaultTimeout, func() bool { return tab.eval(t, "globalThis.ready") == "true" })
	return tab
}

// file is the argument of sendFile in testdata/downloadPage.js.
type file struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Bytes *int64 `json:"bytes,omitempty"`
	Hold  bool   `json:"hold"`
	Every int    `json:"every"`
	Stall int    `json:"stall"`
}

func send(t *testing.T, tab downloadTab, f file) {
	t.Helper()
	options, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	tab.eval(t, "void sendFile("+string(options)+")")
}

// sinkEnd returns how the file ended for the page, "null" before its end.
func sinkEnd(t *testing.T, tab downloadTab, id string) string {
	t.Helper()
	return strings.Trim(tab.eval(t, fmt.Sprintf("ends[%q] ?? null", id)), `"`)
}

func waitForSink(t *testing.T, tab downloadTab, id, want string, limit time.Duration) time.Duration {
	t.Helper()
	took := waitUntil(t, "the end of "+id+" in the page", limit, func() bool { return sinkEnd(t, tab, id) != "null" })
	if got := sinkEnd(t, tab, id); got != want {
		t.Errorf("%s: the page got the end %q, want %q", id, got, want)
	}
	return took
}

func checkMode(t *testing.T, tab downloadTab, want string) {
	t.Helper()
	if mode := strings.Trim(tab.eval(t, "modeOf()"), `"`); mode != want {
		t.Errorf("the mode is %s, want %s", mode, want)
	}
}

func stateOf(t *testing.T, d downloader, name string) string {
	t.Helper()
	for _, download := range d.list(t) {
		if download.Name == name {
			return download.State
		}
	}
	return ""
}

func waitForState(t *testing.T, d downloader, name, want string, limit time.Duration) time.Duration {
	t.Helper()
	took := waitUntil(t, "the end of "+name+" in the browser", limit, func() bool {
		state := stateOf(t, d, name)
		return state != "" && state != "inProgress"
	})
	if got := stateOf(t, d, name); got != want {
		t.Errorf("%s is %s in the browser, want %s", name, got, want)
	}
	return took
}

// checkContent compares a saved file with what the page sent: words that count
// up from 0.
func checkContent(t *testing.T, d downloader, name string, size int64) {
	t.Helper()
	f, err := os.Open(filepath.Join(d.folder(), name))
	if err != nil {
		t.Error(err)
		return
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, mib)
	var word [4]byte
	for at := int64(0); ; at += 4 {
		if _, err := io.ReadFull(reader, word[:]); errors.Is(err, io.EOF) {
			if at != size {
				t.Errorf("%s has %d bytes, want %d", name, at, size)
			}
			return
		} else if err != nil {
			t.Errorf("%s at %d: %v", name, at, err)
			return
		}
		if got := binary.LittleEndian.Uint32(word[:]); int64(got) != at/4 {
			t.Errorf("%s holds the word %d at %d", name, got, at)
			return
		}
	}
}

// checkNothingWhole fails when a download that did not finish left something that
// looks like the finished file.
func checkNothingWhole(t *testing.T, d downloader, name string) {
	t.Helper()
	// Firefox puts letters of its own before the extension of a part.
	stem := strings.TrimSuffix(name, path.Ext(name))
	left := onDisk(t, d)
	maps.DeleteFunc(left, func(file string, _ int64) bool { return !strings.HasPrefix(file, stem) })
	t.Logf("%s left %v", name, left)
	if _, isFirefox := d.(*firefoxDownloads); !isFirefox {
		if len(left) > 0 {
			t.Errorf("Chrome left %v", left)
		}
		return
	}
	// Firefox reserves the name with an empty file, and keeps the data beside it.
	for file, size := range left {
		if size > 0 && !strings.HasSuffix(file, ".part") {
			t.Errorf("Firefox left %s with %d bytes", file, size)
		}
	}
}

func TestDownloadArrives(t *testing.T) {
	inBrowsers(t, func(t *testing.T, d downloader) {
		tab := newDownloadSite(t).load(t, d)
		for name, want := range map[string]string{
			"plain.bin":                        "plain.bin",
			`Relatório "final" ção 🎉 it's.bin`: "Relatório _final_ ção 🎉 it's.bin",
		} {
			send(t, tab, file{ID: name, Name: name, Size: 5*mib + 4})
			waitForSink(t, tab, name, "done", defaultTimeout)
			waitForState(t, d, want, "completed", defaultTimeout)
			checkContent(t, d, want, 5*mib+4)
		}

		// The browser has read these before it has made a download of them.
		for i := range 10 {
			name := fmt.Sprintf("small%d.txt", i)
			send(t, tab, file{ID: name, Name: name, Size: 8})
			waitForSink(t, tab, name, "done", defaultTimeout)
			waitForState(t, d, name, "completed", 5*time.Second)
			checkContent(t, d, name, 8)
		}

		send(t, tab, file{ID: "empty", Name: "empty.txt"})
		waitForSink(t, tab, "empty", "done", defaultTimeout)
		waitForState(t, d, "empty.txt", "completed", defaultTimeout)
		checkContent(t, d, "empty.txt", 0)

		pair := []string{"first.bin", "second.bin"}
		for _, name := range pair {
			send(t, tab, file{ID: name, Name: name, Size: 6 * mib, Every: 50})
		}
		waitUntil(t, "two downloads at the same time", defaultTimeout, func() bool {
			return stateOf(t, d, pair[0]) == "inProgress" && stateOf(t, d, pair[1]) == "inProgress"
		})
		for _, name := range pair {
			waitForSink(t, tab, name, "done", defaultTimeout)
			waitForState(t, d, name, "completed", defaultTimeout)
			checkContent(t, d, name, 6*mib)
		}
		checkMode(t, tab, "stream")
	})
}

// Chrome takes ten clicks on <a download> within a second and drops the others
// without a word, so files from memory come one at a time. It does not count the
// frames of the streams, which all open at once.
func TestManyDownloadsAtOnce(t *testing.T) {
	inBrowsers(t, func(t *testing.T, d downloader) {
		for mode, query := range map[string]string{"memory": "?memory", "stream": ""} {
			t.Run(mode, func(t *testing.T) {
				tab := newDownloadSite(t).loadAt(t, d, query)
				var names []string
				for i := range 13 {
					name := fmt.Sprintf("%s%d.bin", mode, i)
					names = append(names, name)
					send(t, tab, file{ID: name, Name: name, Size: 1 << 10, Hold: true})
				}
				waitUntil(t, "the content of all files", defaultTimeout, func() bool {
					return tab.eval(t, "Object.keys(sent).length") == fmt.Sprint(len(names))
				})
				checkMode(t, tab, mode)
				tab.eval(t, "void Object.keys(sent).forEach((id) => endFile(id))")
				for _, name := range names {
					waitForSink(t, tab, name, "done", defaultTimeout)
				}
				time.Sleep(2 * time.Second) // a late one would still count
				arrived := 0
				for _, name := range names {
					if stateOf(t, d, name) == "completed" {
						arrived++
						checkContent(t, d, name, 1<<10)
					}
				}
				if arrived != len(names) {
					t.Errorf("%d of %d files arrived: %v", arrived, len(names), d.list(t))
				}
			})
		}
	})
}

// The browsers take each of these for a finished file when the stream is only
// closed, or when nobody ends it.
func TestDownloadThatFails(t *testing.T) {
	inBrowsers(t, func(t *testing.T, d downloader) {
		site := newDownloadSite(t)
		tab := site.load(t, d)
		_, isFirefox := d.(*firefoxDownloads)
		failed := "canceled"
		if isFirefox {
			failed = "failed"
		}
		moving := func(name string) file { return file{ID: name, Name: name, Size: 64 * mib, Every: 50} }
		underway := func(t *testing.T, name string) {
			t.Helper()
			waitUntil(t, "some of "+name, defaultTimeout, func() bool {
				return stateOf(t, d, name) == "inProgress" && tab.eval(t, fmt.Sprintf("sent[%q] >= %d", name, 2*mib)) == "true"
			})
		}

		t.Run("end before the size", func(t *testing.T) {
			short := int64(3 * mib)
			send(t, tab, file{ID: "short", Name: "short.bin", Size: 4 * mib, Bytes: &short, Every: 50})
			waitForSink(t, tab, "short", "size", defaultTimeout)
			waitForState(t, d, "short.bin", failed, defaultTimeout)
			checkNothingWhole(t, d, "short.bin")
		})
		t.Run("more than the size", func(t *testing.T) {
			long := int64(5 * mib)
			send(t, tab, file{ID: "long", Name: "long.bin", Size: 4 * mib, Bytes: &long, Every: 50})
			waitForSink(t, tab, "long", "size", defaultTimeout)
			waitForState(t, d, "long.bin", failed, defaultTimeout)
			checkNothingWhole(t, d, "long.bin")
		})
		t.Run("abort", func(t *testing.T) {
			send(t, tab, moving("aborted.bin"))
			underway(t, "aborted.bin")
			tab.eval(t, `abortFile("aborted.bin")`)
			waitForSink(t, tab, "aborted.bin", "aborted", 2*time.Second)
			waitForState(t, d, "aborted.bin", failed, 2*time.Second)
			checkNothingWhole(t, d, "aborted.bin")
		})
		t.Run("canceled by the user", func(t *testing.T) {
			send(t, tab, moving("canceled.bin"))
			underway(t, "canceled.bin")
			d.cancel(t, "canceled.bin")
			waitForSink(t, tab, "canceled.bin", "canceled", 5*time.Second)
			waitForState(t, d, "canceled.bin", "canceled", 2*time.Second)
			checkNothingWhole(t, d, "canceled.bin")
		})
		// Nothing is written, so only the promise closed can tell the page.
		t.Run("canceled while nothing comes", func(t *testing.T) {
			some := int64(2 * mib)
			send(t, tab, file{ID: "idle.bin", Name: "idle.bin", Size: 64 * mib, Bytes: &some, Hold: true})
			underway(t, "idle.bin")
			time.Sleep(300 * time.Millisecond) // the browser reads it
			d.cancel(t, "idle.bin")
			start := time.Now()
			closed := func() bool { return tab.eval(t, `closedAs["idle.bin"]`) == `"canceled"` }
			if isFirefox {
				// It tells the worker only with the next part of the file.
				time.Sleep(time.Second)
				t.Logf("closed after 1 s without a part: %t", closed())
				tab.eval(t, `void sendMore("idle.bin").catch(() => {})`)
			}
			waitUntil(t, "the promise closed", 5*time.Second, closed)
			t.Logf("closed %v after the cancel", time.Since(start))
			checkNothingWhole(t, d, "idle.bin")
		})
		// Firefox tells the worker of it only with the next part of the file.
		t.Run("canceled before the end", func(t *testing.T) {
			for i := range 5 {
				name := fmt.Sprintf("late%d.bin", i)
				const size = 2 * mib
				send(t, tab, file{ID: name, Name: name, Size: size, Hold: true})
				waitUntil(t, "all of "+name, defaultTimeout, func() bool {
					return stateOf(t, d, name) == "inProgress" && tab.eval(t, fmt.Sprintf("sent[%q] === %d", name, size)) == "true"
				})
				time.Sleep(300 * time.Millisecond) // the browser reads it
				d.cancel(t, name)
				time.Sleep(300 * time.Millisecond)
				tab.eval(t, fmt.Sprintf("void endFile(%q)", name))
				waitForSink(t, tab, name, "canceled", 5*time.Second)
				waitForState(t, d, name, "canceled", 2*time.Second)
				checkNothingWhole(t, d, name)
			}
		})
		// Firefox can show a dialog for a stream that fails before its first byte, and a
		// dialog fails the test.
		t.Run("small file aborted before the end", func(t *testing.T) {
			send(t, tab, file{ID: "tiny.bin", Name: "tiny.bin", Size: 8, Hold: true})
			time.Sleep(time.Second)
			tab.eval(t, `abortFile("tiny.bin")`)
			time.Sleep(time.Second)
			if state := stateOf(t, d, "tiny.bin"); state != "" {
				t.Errorf("tiny.bin is %s in the browser", state)
			}
			checkNothingWhole(t, d, "tiny.bin")
		})
		checkMode(t, tab, "stream") // no end was taken for an answer of the server
		t.Run("page closed", func(t *testing.T) {
			tab = site.load(t, d)
			send(t, tab, moving("closed.bin"))
			underway(t, "closed.bin")
			tab.close(t)
			t.Logf("ended %v after the page", waitForState(t, d, "closed.bin", failed, 2*time.Second))
			checkNothingWhole(t, d, "closed.bin")
		})
	})
}

// Firefox shows the cut file as finished, so the word of the page is all there is.
func TestDownloadWhoseWorkerDies(t *testing.T) {
	inBrowsers(t, func(t *testing.T, d downloader) {
		tab := newDownloadSite(t).load(t, d)
		send(t, tab, file{ID: "cut", Name: "cut.bin", Size: 64 * mib, Every: 200})
		waitUntil(t, "some of the file", defaultTimeout, func() bool {
			return stateOf(t, d, "cut.bin") == "inProgress" && tab.eval(t, fmt.Sprintf("sent.cut > %d", 2*mib)) == "true"
		})
		d.stopWorkers(t)
		t.Logf("the page knew %v after the end of the worker", waitForSink(t, tab, "cut", "worker", 31*time.Second))
		t.Logf("the browser shows %s, on disk %v", stateOf(t, d, "cut.bin"), onDisk(t, d))
		if _, isFirefox := d.(*firefoxDownloads); isFirefox {
			waitForState(t, d, "cut.bin", "completed", 5*time.Second)
			return
		}
		waitForState(t, d, "cut.bin", "canceled", 5*time.Second)
		checkNothingWhole(t, d, "cut.bin")
	})
}

// The browser starts the worker again for the request of the frame, and the new one
// answers 404, because it knows of no announcement. The page must not take that for
// an answer of the server, which would end the streams of this page.
func TestDownloadWhoseWorkerRestarts(t *testing.T) {
	inBrowsers(t, func(t *testing.T, d downloader) {
		tab := newDownloadSite(t).load(t, d)
		firefox, isFirefox := d.(*firefoxDownloads)
		if isFirefox {
			// Marionette turns it on. Users have it off: then Firefox shows a page of its
			// own for an error without content, which the page cannot read.
			var isOn bool
			firefox.system(t, &isOn, `const name = "browser.http.blank_page_with_error_response.enabled";
Services.prefs.setBoolPref(name, false);
return Services.prefs.getBoolPref(name);`)
			if isOn {
				t.Fatal("Firefox does not show its error page")
			}
		} else {
			d.(*chromeDownloads).allowed = "/__download__/"
		}
		tab.eval(t, fmt.Sprintf(`sendFile({id: "lost", name: "lost.bin", size: %d, bytes: 0, hold: true})`, 64*mib))
		d.stopWorkers(t)
		tab.eval(t, `void sendMore("lost").catch(() => {})`)
		if isFirefox {
			waitUntil(t, "the error page", defaultTimeout, func() bool {
				return tab.eval(t, `document.querySelector("iframe")?.contentDocument === null`) == "true"
			})
		}
		end := func() string { return tab.eval(t, "closedAs.lost ?? null") }
		took := waitUntil(t, "the end of the download", 31*time.Second, func() bool { return end() != "null" })
		if got := end(); got != `"worker"` {
			t.Errorf("the page got the end %s, want worker", got)
		}
		t.Logf("the page knew %v after the end of the worker", took)
		checkMode(t, tab, "stream")
		checkNothingWhole(t, d, "lost.bin")

		send(t, tab, file{ID: "next", Name: "next.bin", Size: 2 * mib})
		waitForSink(t, tab, "next", "done", defaultTimeout)
		waitForState(t, d, "next.bin", "completed", defaultTimeout)
		checkContent(t, d, "next.bin", 2*mib)
		checkMode(t, tab, "stream")
	})
}

// Only the lock can tell the worker that the page is gone. Without it Firefox shows
// the cut file as finished. In Chrome the worker shares the process of the page.
func TestDownloadOfATabThatCrashes(t *testing.T) {
	inBrowsers(t, func(t *testing.T, d downloader) {
		tab := newDownloadSite(t).load(t, d)
		send(t, tab, file{ID: "cut", Name: "cut.bin", Size: 64 * mib, Every: 50})
		waitUntil(t, "some of the file", defaultTimeout, func() bool {
			return stateOf(t, d, "cut.bin") == "inProgress" && tab.eval(t, fmt.Sprintf("sent.cut > %d", 2*mib)) == "true"
		})
		tab.crash(t)
		want := "canceled"
		c, isChrome := d.(*chromeDownloads)
		if !isChrome {
			want = "failed"
		}
		t.Logf("ended %v after the crash", waitForState(t, d, "cut.bin", want, 5*time.Second))
		checkNothingWhole(t, d, "cut.bin")
		if isChrome {
			if problems := c.browser.Problems(); !slices.Contains(problems, "page crashed") {
				t.Errorf("no crash: %q", problems)
			}
		}
	})
}

// Firefox stops a worker without messages after 30 seconds.
func TestDownloadThatStalls(t *testing.T) {
	inBrowsers(t, func(t *testing.T, d downloader) {
		tab := newDownloadSite(t).load(t, d)
		send(t, tab, file{ID: "stalled", Name: "stalled.bin", Size: 4 * mib, Stall: 40_000})
		waitForSink(t, tab, "stalled", "done", 60*time.Second)
		waitForState(t, d, "stalled.bin", "completed", 5*time.Second)
		checkContent(t, d, "stalled.bin", 4*mib)
	})
}

// The file would show in the memory of a process if anything held it whole.
func TestLargeDownload(t *testing.T) {
	inBrowsers(t, func(t *testing.T, d downloader) {
		const size = 300 * mib
		tab := newDownloadSite(t).load(t, d)
		root := d.pid(t)
		before := memoryBelow(root)
		if len(before) == 0 {
			t.Fatal("no process below the browser")
		}
		most := map[int]int64{}
		stop := make(chan struct{})
		var sampling sync.WaitGroup
		sampling.Go(func() {
			for {
				for pid, used := range memoryBelow(root) {
					most[pid] = max(most[pid], used)
				}
				select {
				case <-stop:
					return
				case <-time.After(200 * time.Millisecond):
				}
			}
		})
		send(t, tab, file{ID: "large", Name: "large.bin", Size: size})
		took := waitForSink(t, tab, "large", "done", 3*time.Minute)
		close(stop)
		sampling.Wait()
		waitForState(t, d, "large.bin", "completed", 30*time.Second)
		checkContent(t, d, "large.bin", size)
		var growth []int64
		for pid, used := range most {
			growth = append(growth, (used-before[pid])/mib)
		}
		slices.Sort(growth)
		t.Logf("%v, growth of the processes in MiB: %v", took, growth)
		if grown := growth[len(growth)-1]; grown > size/mib*3/4 {
			t.Errorf("a process grew by %d MiB for a file of %d MiB", grown, size/mib)
		}
	})
}

// A deployment while a file downloads. A second page can still open a download,
// although the new worker waits for the end of all of them.
func TestWorkerUpdateWaitsForDownloads(t *testing.T) {
	inBrowsers(t, func(t *testing.T, d downloader) {
		site := newDownloadSite(t)
		tab := site.load(t, d)
		send(t, tab, file{ID: "long", Name: "long.bin", Size: 16 * mib, Every: 150})
		waitUntil(t, "the download", defaultTimeout, func() bool { return stateOf(t, d, "long.bin") == "inProgress" })
		site.version.Add(1)
		// Firefox fulfills update only after the installation.
		tab.eval(t, `void navigator.serviceWorker.getRegistration("/").then((registration) => registration.update())`)
		waitUntil(t, "the new worker", defaultTimeout, func() bool {
			return tab.eval(t, `navigator.serviceWorker.getRegistration("/").then(({installing, waiting}) => (installing ?? waiting) !== null)`) == "true"
		})

		other := site.load(t, d)
		send(t, other, file{ID: "short", Name: "short.bin", Size: mib})
		waitForSink(t, other, "short", "done", 5*time.Second)
		if got := sinkEnd(t, tab, "long"); got != "null" {
			t.Fatalf("the long download had already ended: %s", got)
		}
		if got := tab.eval(t, "takeovers"); got != "0" {
			t.Errorf("%s takeovers during the download", got)
		}

		waitForSink(t, tab, "long", "done", defaultTimeout)
		waitForState(t, d, "long.bin", "completed", 5*time.Second)
		checkContent(t, d, "long.bin", 16*mib)
		t.Logf("the new worker took over after %v", waitUntil(t, "the new worker", 15*time.Second, func() bool {
			return tab.eval(t, "takeovers") == "1"
		}))
		send(t, tab, file{ID: "next", Name: "next.bin", Size: mib})
		waitForSink(t, tab, "next", "done", defaultTimeout)
		// The browser finishes the file a moment after the page: wait, or its end cancels it.
		waitForState(t, d, "next.bin", "completed", defaultTimeout)
		checkContent(t, d, "next.bin", mib)
	})
}

// A download that lasts longer than a browser lets an installation wait.
func TestWorkerUpdateAfterALongDownload(t *testing.T) {
	test := func(t *testing.T, d downloader) {
		site := newDownloadSite(t)
		tab := site.load(t, d)
		send(t, tab, file{ID: "long", Name: "long.bin", Size: 2 * mib, Hold: true})
		waitUntil(t, "the download", defaultTimeout, func() bool { return stateOf(t, d, "long.bin") == "inProgress" })
		site.version.Add(1)
		tab.eval(t, `void navigator.serviceWorker.getRegistration("/").then((registration) => registration.update()).catch(() => {})`)
		waitUntil(t, "the new worker", defaultTimeout, func() bool { return installs(t, tab) })
		d.endInstallation(t, tab)

		tab.eval(t, `void endFile("long")`)
		waitForSink(t, tab, "long", "done", defaultTimeout)
		waitForState(t, d, "long.bin", "completed", 5*time.Second)
		checkContent(t, d, "long.bin", 2*mib)
		// Firefox tries again by itself after some requests, Chrome does not.
		t.Logf("%s takeovers before the page was loaded again", tab.eval(t, "takeovers"))

		tab.reload(t)
		// Only a worker that takes over deletes the files of the one before.
		t.Logf("the new worker took over %v after the reload", waitUntil(t, "the new worker", 15*time.Second, func() bool {
			return tab.eval(t, "caches.keys()") == `["dropWeb-test1"]`
		}))
		waitUntil(t, "the page", defaultTimeout, func() bool { return tab.eval(t, "globalThis.ready") == "true" })
		send(t, tab, file{ID: "next", Name: "next.bin", Size: mib})
		waitForSink(t, tab, "next", "done", defaultTimeout)
		// The browser finishes the file a moment after the page: wait, or its end cancels it.
		waitForState(t, d, "next.bin", "completed", defaultTimeout)
		checkContent(t, d, "next.bin", mib)
	}
	t.Run("chrome", func(t *testing.T) { test(t, startChromeDownloads(t)) })
	t.Run("firefox", func(t *testing.T) {
		// The minute that Firefox gives an installation is the sum of these two.
		test(t, startFirefoxDownloads(t, `user_pref("dom.serviceWorkers.idle_timeout", 20000);`,
			`user_pref("dom.serviceWorkers.idle_extended_timeout", 1000);`))
	})
}

// A reload with Shift gives the page no worker, although one runs.
func TestDownloadOfAPageLoadedPastTheWorker(t *testing.T) {
	d := startChromeDownloads(t)
	tab := newDownloadSite(t).load(t, d)
	tab.(chromeTab).reloadPastWorker(t)
	waitUntil(t, "the page", defaultTimeout, func() bool { return tab.eval(t, "globalThis.ready") == "true" })
	if tab.eval(t, "controlledAtStart") != "false" {
		t.Fatal("the page has a worker")
	}
	send(t, tab, file{ID: "a", Name: "a.bin", Size: mib})
	waitForSink(t, tab, "a", "done", defaultTimeout)
	// The browser finishes the file a moment after the page: wait, or its end cancels it.
	waitForState(t, d, "a.bin", "completed", defaultTimeout)
	checkContent(t, d, "a.bin", mib)
	checkMode(t, tab, "stream")
}

// In Firefox the page is claimed too, but the server gets the requests of its
// frames. The page sees that and goes on without the worker.
func TestDownloadThatPassesTheWorker(t *testing.T) {
	d := startFirefoxDownloads(t)
	site := newDownloadSite(t)
	tab := site.load(t, d)
	site.passable.Store(true)
	tab.(*firefoxTab).reloadPastWorker(t)
	waitUntil(t, "the page", defaultTimeout, func() bool { return tab.eval(t, "globalThis.ready") == "true" })
	if tab.eval(t, "controlledAtStart") != "false" {
		t.Fatal("the page has a worker")
	}
	send(t, tab, file{ID: "passed", Name: "passed.bin", Size: 5 * mib})
	t.Logf("refused after %v", waitForSink(t, tab, "passed", "refused", 2*time.Second))
	checkNothingWhole(t, d, "passed.bin")
	checkMode(t, tab, "memory")

	send(t, tab, file{ID: "small", Name: "small.bin", Size: 5 * mib})
	waitForSink(t, tab, "small", "done", defaultTimeout)
	waitForState(t, d, "small.bin", "completed", defaultTimeout)
	checkContent(t, d, "small.bin", 5*mib)
	send(t, tab, file{ID: "large", Name: "large.bin", Size: 512*mib + 4})
	waitForSink(t, tab, "large", "memory", 2*time.Second)

	site.passable.Store(false)
	tab.reload(t)
	waitUntil(t, "the page", defaultTimeout, func() bool { return tab.eval(t, "globalThis.ready") == "true" })
	send(t, tab, file{ID: "next", Name: "next.bin", Size: mib})
	waitForSink(t, tab, "next", "done", defaultTimeout)
	// The browser finishes the file a moment after the page: wait, or its end cancels it.
	waitForState(t, d, "next.bin", "completed", defaultTimeout)
	checkContent(t, d, "next.bin", mib)
	checkMode(t, tab, "stream")
}

// The dialog of Firefox for a new type of file. A known limit: the browser reads
// ahead, so a small file is done for the page before the user has answered.
func TestDownloadBehindADialog(t *testing.T) {
	d := startFirefoxDownloads(t, `user_pref("browser.download.always_ask_before_handling_new_types", true);`)
	tab := newDownloadSite(t).load(t, d)
	dialogs := func(answer string) (count int) {
		d.system(t, &count, `let count = 0;
for (const {location, document} of Services.wm.getEnumerator(null)) {
	if (!location.href.endsWith("/unknownContentType.xhtml")) continue;
	count++;
	if (args[0] === "") continue;
	document.getElementById("save").click();
	const button = document.getElementById("unknownContentType").getButton(args[0]);
	button.disabled = false;
	button.click();
}
return count;`, answer)
		return count
	}
	const size = 10 << 10
	send(t, tab, file{ID: "small", Name: "small.other", Size: size})
	waitForSink(t, tab, "small", "done", defaultTimeout)
	waitUntil(t, "the dialog", defaultTimeout, func() bool { return dialogs("") == 1 })
	t.Logf("done for the page behind the dialog, downloads %v, on disk %v", d.list(t), onDisk(t, d))
	// The page sends no keepalive any more, so Firefox stops the worker by itself.
	d.stopWorkers(t)
	dialogs("accept")
	waitForState(t, d, "small.other", "completed", defaultTimeout)
	checkContent(t, d, "small.other", size)
}

// The same in Chrome, which has read a paused download further than it has written.
func TestDownloadPausedAtItsEnd(t *testing.T) {
	d := startChromeDownloads(t)
	tab := newDownloadSite(t).load(t, d)
	const last = 32 << 10
	const size = mib + last
	send(t, tab, file{ID: "held", Name: "held.bin", Size: size, Hold: true})
	// The worker holds the last part back.
	waitUntil(t, "the first part on the disk", defaultTimeout, func() bool { return onDisk(t, d)["held.bin.crdownload"] == size-last })
	list := d.open(t, "chrome://downloads/")
	d.pressPause(t, list, "Pause")
	tab.eval(t, `void endFile("held")`)
	waitForSink(t, tab, "held", "done", defaultTimeout)
	d.stopWorkers(t)
	time.Sleep(time.Second)
	t.Logf("done for the page, %s in the browser, on disk %v", stateOf(t, d, "held.bin"), onDisk(t, d))
	if stateOf(t, d, "held.bin") != "inProgress" {
		t.Error("the download was not paused")
	}
	d.pressPause(t, list, "Resume")
	waitForState(t, d, "held.bin", "completed", defaultTimeout)
	checkContent(t, d, "held.bin", size)
}
