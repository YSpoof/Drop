package pagetest

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"drop/internal/text"
	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

// livePage is the page of the web app with its real entry and engine, in a
// window of one size. It is used only through what a user does and sees.
type livePage struct {
	*feedPage
	browser *enginetest.Browser
	folder  string // of the downloads
	site    *liveSite
	wide    bool

	inMemory bool     // the page has no service worker for its downloads
	taken    []string // the finished downloads that the test looked at
	allowed  string   // part of the messages in the console that the test expects

	mu    sync.Mutex
	asked int // how often the browser asked before the page was closed
	begun []begunDownload
}

// atBothSizes runs a scenario for a visitor who was never here, in windows of
// both sizes, each with a server and a browser of its own.
func atBothSizes(t *testing.T, scenario func(p *livePage)) {
	for _, width := range widths {
		t.Run(strconv.FormatInt(width, 10), func(t *testing.T) { onSite(t, newLiveSite(t), width, scenario) })
	}
}

// onSite is atBothSizes with one size and the given server.
func onSite(t *testing.T, site *liveSite, width int64, scenario func(p *livePage)) {
	t.Helper()
	profile := enginetest.NewProfile(t)
	p := (&livePage{feedPage: &feedPage{t: t}, browser: profile.Start(t), folder: profile.Downloads, site: site, wide: width >= 900}).tab(width)
	p.watchDownloads()
	defer func() { // Before the cleanups end the session.
		if t.Failed() {
			p.shoot()
		}
	}()
	scenario(p)
	p.wantOnlySaved()
}

// tab opens another tab in the browser of p.
func (p *livePage) tab(width int64) *livePage {
	p.t.Helper()
	next := &livePage{
		feedPage: &feedPage{p.browser.Open(p.t, "about:blank"), p.t},
		browser:  p.browser, folder: p.folder, site: p.site, wide: p.wide,
	}
	next.Timeout = liveTimeout
	next.resize(width)
	next.watch()
	stubAddressService(next.t, next.Page)
	// The helpers of feedPage wait for the frames after each step.
	next.onEachLoad(`globalThis.feed = {
		async drawn() {
			for (let frame = 0; frame < 4; frame++) {
				const {promise, resolve} = Promise.withResolvers();
				requestAnimationFrame(resolve);
				await promise;
			}
		},
	}`)
	return next
}

// onEachLoad runs a script in each document of the tab before those of the page.
func (p *livePage) onEachLoad(script string) {
	p.t.Helper()
	params := page.AddScriptToEvaluateOnNewDocumentParams{Source: script}
	if _, err := chromedp.Call(p.Context(), page.AddScriptToEvaluateOnNewDocument, params); err != nil {
		p.t.Fatal(err)
	}
}

// watch fails the test for each message in the console, such as a violation of the
// policy, and accepts the question of the browser before the page is closed.
func (p *livePage) watch() {
	p.t.Helper()
	var messages []string
	report := func(message string) {
		// Chrome says so because the page keeps the offer to install for its menu.
		if strings.HasPrefix(message, "info: Banner not shown: beforeinstallpromptevent") {
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		messages = append(messages, message)
	}
	err := chromedp.Listen(p.Context(), func(ev any) {
		switch ev := ev.(type) {
		case *runtime.EventConsoleAPICalled:
			for _, arg := range ev.Args {
				report(fmt.Sprintf("%s: %s%s", ev.Type, arg.Value, arg.Description))
			}
		case *log.EventEntryAdded:
			report(fmt.Sprintf("%s: %s %s", ev.Entry.Level, ev.Entry.Text, ev.Entry.URL))
		case *page.EventJavascriptDialogOpening:
			p.mu.Lock()
			p.asked++
			p.mu.Unlock()
			go func() {
				_, _ = chromedp.Call(p.Context(), page.HandleJavaScriptDialog, page.HandleJavaScriptDialogParams{Accept: true})
			}()
		}
	})
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() {
		p.mu.Lock()
		for _, message := range messages {
			if p.allowed == "" || !strings.Contains(message, p.allowed) {
				p.t.Errorf("console: %s", message)
			}
		}
		p.mu.Unlock()
	})
}

// shoot writes a picture of the page for the report of a failure.
func (p *livePage) shoot() {
	dir := filepath.Join(pictures, "e2e")
	image, err := chromedp.Run(p.Context(), chromedp.CaptureScreenshot())
	if err == nil {
		err = os.MkdirAll(dir, 0o755)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, strings.ReplaceAll(p.t.Name(), "/", "-")+".png"), image, 0o644)
	}
	if err != nil {
		p.t.Logf("no picture: %v", err)
	}
}

func (p *livePage) questions() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.asked
}

// open loads an address of the site.
func (p *livePage) open(address string) {
	p.t.Helper()
	run(p.t, p.Page, chromedp.Navigate(p.site.url+address))
	p.Wait(p.t, started)
}

// firstVisit opens the home screen and goes through the steps of the first run.
func (p *livePage) firstVisit() {
	p.t.Helper()
	p.open("/")
	p.tap(setupNext)
	p.waitText(setupNext, text.SetupStart)
	p.tap(setupNext)
	p.waitVisible(setupSheet, false)
}

// tap clicks an element as soon as it can be clicked.
func (p *livePage) tap(selector string) {
	p.t.Helper()
	p.Wait(p.t, fmt.Sprintf(`(() => {
		const element = document.querySelector(%q);
		if (!element?.checkVisibility({visibilityProperty: true}) || element.disabled) return false;
		element.scrollIntoView({block: "nearest"});
		const {x, y, width, height} = element.getBoundingClientRect();
		return element.contains(document.elementFromPoint(x + width / 2, y + height / 2));
	})()`, selector))
	p.click(selector)
}

// waitUntil repeats a look at the page until it is as wanted.
func (p *livePage) waitUntil(look func() (got string, ok bool), what string) {
	p.t.Helper()
	for limit := time.Now().Add(liveTimeout); ; time.Sleep(50 * time.Millisecond) {
		got, ok := look()
		if ok {
			return
		}
		if time.Now().After(limit) {
			p.t.Fatalf("%s: the page shows %q", what, got)
		}
	}
}

// waitText waits until an element is visible and its text holds want.
func (p *livePage) waitText(selector, want string) {
	p.t.Helper()
	p.waitUntil(func() (string, bool) {
		got := p.text(selector)
		return got, strings.Contains(got, want)
	}, fmt.Sprintf("%s with %q", selector, want))
}

func (p *livePage) waitVisible(selector string, want bool) {
	p.t.Helper()
	p.Wait(p.t, fmt.Sprintf(`Boolean(document.querySelector(%q)?.checkVisibility({visibilityProperty: true})) === %t`, selector, want))
}

// waitToast waits for a short message.
func (p *livePage) waitToast(want string) {
	p.t.Helper()
	p.waitText("#toasts", want)
}

// waitConnected waits until both sides say that they are connected.
func (p *livePage) waitConnected(other *goPeer, from int) {
	p.t.Helper()
	p.waitText(link, text.LinkState("connected"))
	p.waitText(peer, livePeerName)
	other.waitLink(from)
}

// enterCode types a code: with the number pad on a phone, and with the keyboard
// on a computer.
func (p *livePage) enterCode(code string) {
	p.t.Helper()
	if p.wide {
		p.tap(codeField + ":enabled")
		p.press(code)
		return
	}
	for _, digit := range code {
		place := int(digit - '0')
		if place == 0 {
			place = 10
		}
		p.tap(fmt.Sprintf("#home [role=group] [data-key]:nth-of-type(%d)", place))
	}
}

// host lets the page create a code, and returns it.
func (p *livePage) host() (code string) {
	p.t.Helper()
	p.tap(hostButton)
	p.waitVisible("[data-part=code]", true)
	code = p.text("[data-part=code]")
	if !regexp.MustCompile(`^\d{4}$`).MatchString(code) {
		p.t.Fatalf("the page shows the code %q", code)
	}
	return code
}

// connect visits the page for the first time and joins a new Go peer.
func (p *livePage) connect() *goPeer {
	p.t.Helper()
	p.firstVisit()
	return p.join()
}

// join joins a new Go peer from the home screen.
func (p *livePage) join() *goPeer {
	p.t.Helper()
	other := newGoPeer(p.t, p.site)
	p.enterCode(other.host())
	p.waitConnected(other, 0)
	return other
}

// look opens a tray, which on a wide window is always open.
func (p *livePage) look(tray string) {
	p.t.Helper()
	if !p.wide && !p.is(fmt.Sprintf(`document.getElementById("%sTray").hasAttribute("data-open")`, tray)) {
		p.tap("#" + tray + "Tab")
	}
}

// rowOf waits for the row of a file, a folder or a text, and returns its selector.
func (p *livePage) rowOf(tray, name string) string {
	p.t.Helper()
	place := fmt.Sprintf(`Array.from(document.querySelectorAll("[data-tray=%s] li")).findIndex((row) =>
		row.querySelector("[data-part=name], [data-part=text]").textContent === %s)`, tray, jsonOf(p.t, name))
	p.Wait(p.t, place+" >= 0")
	return row(tray, enginetest.Eval[int](p.t, p.Page, place)+1)
}

// waitRow waits until a row says want, such as its state.
func (p *livePage) waitRow(tray, name, want string) {
	p.t.Helper()
	p.rowOf(tray, name)
	p.look(tray)
	p.waitUntil(func() (string, bool) {
		got := p.text(p.rowOf(tray, name))
		return got, strings.Contains(got, want)
	}, fmt.Sprintf("%s in %s with %q", name, tray, want))
}

func (p *livePage) waitSent(name string, state transfer.State) {
	p.t.Helper()
	p.waitRow("own", name, text.SentState(string(state)))
}

func (p *livePage) waitDownload(name string, state transfer.State) {
	p.t.Helper()
	p.waitRow("received", name, text.DownloadState(string(state)))
}

// wantDownloadAgain wants a finished row, without a note of an interruption.
func (p *livePage) wantDownloadAgain(name string) {
	p.t.Helper()
	p.waitDownload(name, transfer.StateDone)
	at := p.rowOf("received", name)
	p.wantActions(at, text.ActionDownloadAgain+": "+name, text.ActionRemove+": "+name)
	p.wantVisible(at+" [data-part=note]", false)
}

// wantReceivedFiles reads the statistics.
func (p *livePage) wantReceivedFiles(want string) {
	p.t.Helper()
	p.openMenu(statsSheet)
	p.wantText("#receivedFiles", want)
	p.press("\x1b")
	p.waitVisible(statsSheet, false)
}

// waitNames waits until a tray has exactly these rows, in any order.
func (p *livePage) waitNames(tray string, want ...string) {
	p.t.Helper()
	want = slices.Sorted(slices.Values(want))
	p.waitUntil(func() (string, bool) {
		got := p.names(tray)
		slices.Sort(got)
		return strings.Join(got, ", "), slices.Equal(got, want)
	}, fmt.Sprintf("the rows of %s as %q", tray, want))
}

// waitIdle waits until the browser would not ask before it closes the page.
func (p *livePage) waitIdle() {
	p.t.Helper()
	p.Wait(p.t, `dispatchEvent(new Event("beforeunload", {cancelable: true}))`)
}

// act presses a button of a row.
func (p *livePage) act(tray, name, action string) {
	p.t.Helper()
	p.rowOf(tray, name)
	p.look(tray)
	p.tap(p.rowOf(tray, name) + " [data-action=" + action + "]")
}

// addFiles chooses files in the dialog of the browser.
func (p *livePage) addFiles(paths ...string) {
	p.t.Helper()
	p.look("own")
	p.choose(paths, addEntry("files", p.wide)...)
}

func (p *livePage) wantClipboard(want string) {
	p.t.Helper()
	p.permit("clipboard-read", browser.PermissionSettingGranted)
	if got := enginetest.Eval[string](p.t, p.Page, "navigator.clipboard.readText()"); got != want {
		p.t.Errorf("the clipboard holds %q, want %q", got, want)
	}
}

func (p *livePage) wantAddress(want string) {
	p.t.Helper()
	if got := p.address(); got != want {
		p.t.Errorf("the address is %q, want %q", got, want)
	}
}
