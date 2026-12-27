package enginetest

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/serviceworker"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// saved is a download as the browser itself shows it.
type saved struct {
	Name string
	// State is "completed", "canceled", "failed" or "inProgress".
	State string
	id    string
}

// downloader is a browser whose downloads a test watches.
type downloader interface {
	open(t *testing.T, url string) downloadTab
	// list returns the downloads in the order of their start.
	list(t *testing.T) []saved
	// cancel is the user who cancels the download.
	cancel(t *testing.T, name string)
	stopWorkers(t *testing.T)
	// endInstallation waits until the browser gives up the worker that is being
	// installed, or does it in its place.
	endInstallation(t *testing.T, tab downloadTab)
	folder() string
	pid(t *testing.T) int
}

type downloadTab interface {
	// eval evaluates an expression without a gesture of the user, and returns the
	// value as JSON.
	eval(t *testing.T, expression string) string
	reload(t *testing.T)
	close(t *testing.T)
	// crash ends the process of the page, which gets no event.
	crash(t *testing.T)
}

// inBrowsers runs a test in Chrome, and in the Firefox of $DROP_FIREFOX.
func inBrowsers(t *testing.T, test func(t *testing.T, d downloader)) {
	t.Run("chrome", func(t *testing.T) { test(t, startChromeDownloads(t)) })
	t.Run("firefox", func(t *testing.T) { test(t, startFirefoxDownloads(t)) })
}

// installs says whether a new worker is being installed.
func installs(t *testing.T, tab downloadTab) bool {
	t.Helper()
	return tab.eval(t, `navigator.serviceWorker.getRegistration("/").then(({installing}) => installing !== null)`) == "true"
}

func waitUntil(t *testing.T, what string, limit time.Duration, condition func() bool) time.Duration {
	t.Helper()
	start := time.Now()
	for !condition() {
		if time.Since(start) > limit {
			t.Fatalf("waited %v for %s", limit, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return time.Since(start)
}

// onDisk returns the files of the download folder with their sizes.
func onDisk(t *testing.T, d downloader) map[string]int64 {
	t.Helper()
	entries, err := os.ReadDir(d.folder())
	if err != nil {
		t.Fatal(err)
	}
	sizes := map[string]int64{}
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil { // it may be gone by now
			sizes[entry.Name()] = info.Size()
		}
	}
	return sizes
}

// chromeDownloads keeps the names of the files, unlike Browser.Download.
type chromeDownloads struct {
	browser *Browser
	profile *Profile
	mu      sync.Mutex
	all     []*saved
	// allowed is a part of the problems that the test itself causes.
	allowed string
}

func startChromeDownloads(t *testing.T) *chromeDownloads {
	t.Helper()
	profile := NewProfile(t)
	c := &chromeDownloads{profile: profile, browser: profile.Start(t)}
	t.Cleanup(func() {
		for _, problem := range c.browser.Problems() {
			if c.allowed != "" && strings.Contains(problem, c.allowed) {
				continue
			}
			// Canceled downloads are what these tests are about, and the list of
			// downloads has no icons here.
			if !strings.HasPrefix(problem, "download canceled: ") && !strings.HasPrefix(problem, "request failed: chrome://fileicon/") {
				t.Error(problem)
			}
		}
	})
	err := chromedp.ListenBrowser(c.browser.ctx, func(ev any) {
		c.mu.Lock()
		defer c.mu.Unlock()
		switch ev := ev.(type) {
		case *browser.EventDownloadWillBegin:
			c.all = append(c.all, &saved{Name: ev.SuggestedFilename, State: "inProgress", id: ev.GUID})
		case *browser.EventDownloadProgress:
			for _, d := range c.all {
				if d.id == ev.GUID {
					d.State = string(ev.State)
				}
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	if _, err := chromedp.CallBrowser(c.browser.ctx, browser.SetDownloadBehavior, browser.SetDownloadBehaviorParams{
		Behavior:      browser.SetDownloadBehaviorBehaviorAllow,
		DownloadPath:  profile.Downloads,
		EventsEnabled: &enabled,
	}); err != nil {
		t.Fatal(err)
	}
	return c
}

type chromeTab struct{ *Page }

func (c *chromeDownloads) open(t *testing.T, url string) downloadTab {
	t.Helper()
	p := c.browser.Open(t, "about:blank")
	// DevTools keeps a worker alive that it is attached to.
	flat := true
	if _, err := chromedp.Call(p.ctx, target.SetAutoAttach, target.SetAutoAttachParams{Flatten: &flat}); err != nil {
		t.Fatal(err)
	}
	p.do(t, "open "+url, chromedp.Navigate(url))
	return chromeTab{p}
}

func (c *chromeDownloads) list(*testing.T) []saved {
	c.mu.Lock()
	defer c.mu.Unlock()
	var all []saved
	for _, d := range c.all {
		all = append(all, *d)
	}
	return all
}

func (c *chromeDownloads) cancel(t *testing.T, name string) {
	t.Helper()
	for _, d := range c.list(t) {
		if d.Name != name {
			continue
		}
		if _, err := chromedp.CallBrowser(c.browser.ctx, browser.CancelDownload, browser.CancelDownloadParams{GUID: d.id}); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("no download %q", name)
}

func (c *chromeDownloads) stopWorkers(t *testing.T) {
	t.Helper()
	ctx, cancel := chromedp.NewContext(c.browser.ctx)
	defer cancel()
	if err := chromedp.Do(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Call(ctx, serviceworker.Enable, cdp.Empty{}); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Call(ctx, serviceworker.StopAllWorkers, cdp.Empty{}); err != nil {
		t.Fatal(err)
	}
}

// endInstallation stops the new worker: Chrome itself does it only after five
// minutes.
func (c *chromeDownloads) endInstallation(t *testing.T, tab downloadTab) {
	t.Helper()
	ctx, cancel := chromedp.NewContext(c.browser.ctx)
	defer cancel()
	if err := chromedp.Do(ctx); err != nil {
		t.Fatal(err)
	}
	installing := make(chan string, 100)
	err := chromedp.Listen(ctx, func(ev any) {
		if ev, ok := ev.(*serviceworker.EventWorkerVersionUpdated); ok {
			for _, version := range ev.Versions {
				if version.Status == serviceworker.VersionStatusInstalling {
					installing <- version.VersionID
				}
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Call(ctx, serviceworker.Enable, cdp.Empty{}); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-installing:
		if _, err := chromedp.Call(ctx, serviceworker.StopWorker, serviceworker.StopWorkerParams{VersionID: id}); err != nil {
			t.Fatal(err)
		}
	case <-time.After(defaultTimeout):
		t.Fatal("no worker is being installed")
	}
	waitUntil(t, "the end of the installation", defaultTimeout, func() bool { return !installs(t, tab) })
}

// pressPause pauses the newest download in the list of the browser, or lets it go
// on.
func (c *chromeDownloads) pressPause(t *testing.T, list downloadTab, want string) {
	t.Helper()
	const button = `(() => {
	const within = (root) => [...root.querySelectorAll("*")].flatMap((element) => (
		[element, ...(element.shadowRoot ? within(element.shadowRoot) : [])]
	));
	return within(document).find(({id}) => id === "pauseOrResume" || id === "pause-or-resume");
})()`
	waitUntil(t, "the button "+want, defaultTimeout, func() bool {
		return list.eval(t, button+"?.textContent.trim()") == `"`+want+`"`
	})
	list.eval(t, button+".click()")
}

func (c *chromeDownloads) folder() string     { return c.profile.Downloads }
func (c *chromeDownloads) pid(*testing.T) int { return c.browser.PID() }

func (p chromeTab) eval(t *testing.T, expression string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(p.ctx, p.Timeout)
	defer cancel()
	value, err := chromedp.Run(ctx, chromedp.Evaluate[string](
		"Promise.resolve("+expression+").then((value) => JSON.stringify(value) ?? 'null')", chromedp.EvalAwaitPromise))
	if err != nil {
		t.Fatalf("evaluate %s: %v", expression, err)
	}
	return value
}

// reloadPastWorker loads the page again as a reload with Shift does.
func (p chromeTab) reloadPastWorker(t *testing.T) {
	t.Helper()
	ignore := true
	if _, err := chromedp.Call(p.ctx, page.Reload, page.ReloadParams{IgnoreCache: &ignore}); err != nil {
		t.Fatal(err)
	}
}

func (p chromeTab) reload(t *testing.T) { t.Helper(); p.Reload(t) }
func (p chromeTab) close(*testing.T)    { p.Close() }

func (p chromeTab) crash(t *testing.T) {
	t.Helper()
	// Nothing is left that could answer the command.
	ctx, cancel := context.WithTimeout(p.ctx, time.Second)
	defer cancel()
	if _, err := chromedp.Call(ctx, page.Crash, cdp.Empty{}); err == nil {
		t.Fatal("the page did not crash")
	}
}

// firefoxDownloads reads the list of downloads that Firefox shows its user.
type firefoxDownloads struct{ *Firefox }

func startFirefoxDownloads(t *testing.T, prefs ...string) *firefoxDownloads {
	t.Helper()
	binary := os.Getenv("DROP_FIREFOX")
	if binary == "" {
		t.Skip("set DROP_FIREFOX to a Firefox binary to run it there")
	}
	return &firefoxDownloads{StartFirefox(t, binary, prefs...)}
}

type firefoxTab struct {
	browser *firefoxDownloads
	handle  string
}

// must runs one command. A failed download can have shown a dialog, which the
// first command after it closes and reports.
func (f *firefoxDownloads) must(t *testing.T, name string, params any) []byte {
	t.Helper()
	result, err := f.call(name, params, f.Timeout)
	if err != nil && strings.Contains(err.Error(), "unexpected alert open") {
		t.Errorf("Firefox showed a dialog: %v", err)
		result, err = f.call(name, params, f.Timeout)
	}
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return result
}

func (f *firefoxDownloads) open(t *testing.T, url string) downloadTab {
	t.Helper()
	var made struct {
		Handle string `json:"handle"`
	}
	if err := json.Unmarshal(f.must(t, "WebDriver:NewWindow", map[string]any{"type": "tab", "focus": true}), &made); err != nil {
		t.Fatal(err)
	}
	tab := &firefoxTab{f, made.Handle}
	tab.focus(t)
	f.Open(t, url)
	return tab
}

func (p *firefoxTab) focus(t *testing.T) {
	t.Helper()
	p.browser.must(t, "WebDriver:SwitchToWindow", map[string]any{"handle": p.handle, "focus": false})
}

func (p *firefoxTab) eval(t *testing.T, expression string) string {
	t.Helper()
	p.focus(t)
	return EvalFirefox[string](t, p.browser.Firefox, "Promise.resolve("+expression+").then((value) => JSON.stringify(value) ?? 'null')")
}

// reloadPastWorker loads the page again as a reload with Shift does. The frames of
// the page go past the worker from then on.
func (p *firefoxTab) reloadPastWorker(t *testing.T) {
	t.Helper()
	p.focus(t)
	p.browser.must(t, "WebDriver:Refresh", struct{}{})
}

// reload is that of the button: the one of Marionette goes past the worker.
func (p *firefoxTab) reload(t *testing.T) {
	t.Helper()
	p.eval(t, "globalThis.isOld = true")
	var none any
	p.browser.system(t, &none, `Services.wm.getMostRecentWindow("navigator:browser").BrowserCommands.reload(); return null;`)
	waitUntil(t, "the reload", defaultTimeout, func() bool {
		var loaded bool
		// An error means that the document is being replaced.
		err := p.browser.Try(`globalThis.isOld !== true && document.readyState === "complete"`, &loaded)
		return err == nil && loaded
	})
}

func (p *firefoxTab) close(t *testing.T) {
	t.Helper()
	p.focus(t)
	var left []string
	if err := json.Unmarshal(p.browser.must(t, "WebDriver:CloseWindow", struct{}{}), &left); err != nil {
		t.Fatal(err)
	}
	p.browser.must(t, "WebDriver:SwitchToWindow", map[string]any{"handle": left[0], "focus": false})
}

func (p *firefoxTab) crash(t *testing.T) {
	t.Helper()
	p.focus(t)
	var pid int
	p.browser.system(t, &pid, `const {selectedBrowser} = Services.wm.getMostRecentWindow("navigator:browser").gBrowser;
return selectedBrowser.browsingContext.currentWindowGlobal.osPid;`)
	if _, ours := memoryBelow(p.browser.pid(t))[pid]; !ours {
		t.Fatalf("%d is no process of this browser", pid)
	}
	// Kill by the process found, so that the file also builds for Windows.
	process, err := os.FindProcess(pid)
	if err == nil {
		err = process.Kill()
	}
	if err != nil {
		t.Fatal(err)
	}
}

// system runs the body of an async function with the rights of the browser and
// decodes what it returns.
func (f *firefoxDownloads) system(t *testing.T, into any, body string, args ...any) {
	t.Helper()
	f.must(t, "Marionette:SetContext", map[string]string{"value": "chrome"})
	defer f.must(t, "Marionette:SetContext", map[string]string{"value": "content"})
	script := `const done = arguments[arguments.length - 1];
const args = arguments;
(async () => {` + body + `})().then((value) => done({value: JSON.stringify(value) ?? "null"}), (error) => done({error: String(error)}));`
	var answer struct {
		Value struct{ Value, Error string } `json:"value"`
	}
	params := map[string]any{"script": script, "args": append([]any{}, args...)}
	if err := json.Unmarshal(f.must(t, "WebDriver:ExecuteAsyncScript", params), &answer, json.MatchCaseInsensitiveNames(true)); err != nil {
		t.Fatal(err)
	}
	if answer.Value.Error != "" {
		t.Fatalf("run a script of the browser: %s", answer.Value.Error)
	}
	if err := json.Unmarshal([]byte(answer.Value.Value), into); err != nil {
		t.Fatalf("%s: %v", answer.Value.Value, err)
	}
}

const firefoxList = `const {Downloads} = ChromeUtils.importESModule("resource://gre/modules/Downloads.sys.mjs");
const all = await (await Downloads.getList(Downloads.ALL)).getAll();
`

func (f *firefoxDownloads) list(t *testing.T) []saved {
	t.Helper()
	var all []saved
	f.system(t, &all, firefoxList+`const stateOf = (download) => {
	if (download.succeeded) return "completed";
	if (download.canceled) return "canceled";
	return download.error ? "failed" : "inProgress";
};
return all.map((download) => ({Name: download.target.path, State: stateOf(download)}));`)
	for i := range all {
		all[i].Name = path.Base(all[i].Name)
	}
	return all
}

func (f *firefoxDownloads) cancel(t *testing.T, name string) {
	t.Helper()
	var canceled bool
	f.system(t, &canceled, firefoxList+`const download = all.find(({target}) => target.path.endsWith("/" + args[0]));
await download.cancel();
return download.canceled;`, name)
	if !canceled {
		t.Fatalf("%q is not canceled", name)
	}
}

func (f *firefoxDownloads) stopWorkers(t *testing.T) {
	t.Helper()
	var stopped int
	f.system(t, &stopped, `const manager = Cc["@mozilla.org/serviceworkers/manager;1"].getService(Ci.nsIServiceWorkerManager);
const all = manager.getAllRegistrations();
let stopped = 0;
for (let i = 0; i < all.length; i++) {
	const {activeWorker} = all.queryElementAt(i, Ci.nsIServiceWorkerRegistrationInfo);
	if (!activeWorker) continue;
	await activeWorker.terminateWorker();
	stopped++;
}
return stopped;`)
	if stopped == 0 {
		t.Fatal("no worker runs")
	}
}

func (f *firefoxDownloads) endInstallation(t *testing.T, tab downloadTab) {
	t.Helper()
	t.Logf("Firefox gave up the installation after %v", waitUntil(t, "the end of the installation", 90*time.Second, func() bool { return !installs(t, tab) }))
}

func (f *firefoxDownloads) folder() string { return f.Downloads }

func (f *firefoxDownloads) pid(t *testing.T) int {
	t.Helper()
	var pid int
	f.system(t, &pid, `return Services.appinfo.processID;`)
	return pid
}

// memoryBelow returns the proportional memory in bytes of each process that
// descends from root.
func memoryBelow(root int) map[int]int64 {
	parents := map[int]int{}
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, stat := range stats {
		raw, err := os.ReadFile(stat)
		if err != nil {
			continue // it has ended
		}
		// The name of the program, in parentheses, can hold spaces.
		text := string(raw)
		var pid, parent int
		var state string
		fmt.Sscan(text, &pid)
		fmt.Sscan(text[strings.LastIndex(text, ")")+1:], &state, &parent)
		parents[pid] = parent
	}
	sizes := map[int]int64{}
	for pid := range parents {
		up := parents[pid]
		for up != root && up > 1 {
			up = parents[up]
		}
		if up != root {
			continue
		}
		rollup, err := os.ReadFile(fmt.Sprintf("/proc/%d/smaps_rollup", pid))
		if err != nil {
			continue
		}
		for line := range strings.Lines(string(rollup)) {
			var kib int64
			if n, _ := fmt.Sscanf(line, "Pss: %d kB", &kib); n == 1 {
				sizes[pid] = kib << 10
			}
		}
	}
	return sizes
}
