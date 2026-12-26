package desktop

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/text"
	"drop/internal/transfer"
)

// userApp is the app with its real window, as its user sees it. The program that
// opens folders and links is a stand-in.
type userApp struct {
	*wholeApp
	*windowPage
	opened func() []string // what the stand-in got last
}

// newUserApp returns an app that is not started. It has a signaling server of
// its own.
func newUserApp(t *testing.T) *userApp {
	t.Helper()
	signaling := &feedTest{T: t, feed: &feed{}}
	withSignaling(t)(signaling)
	wa := newWholeApp(t, signaling)
	wa.withWindow()
	// The stand-in is alone in the PATH of the app, and the browser is a script
	// that needs more.
	browser := wa.options.browsers()[0].Path
	script, err := os.ReadFile(browser)
	if err != nil {
		t.Fatal(err)
	}
	path := "#!/bin/sh\nPATH=/usr/bin:/bin\nexport PATH\n"
	if err := os.WriteFile(browser, []byte(path+string(script)), 0o700); err != nil {
		t.Fatal(err)
	}
	return &userApp{wholeApp: wa, opened: fakeXDGOpen(t, "")}
}

// Both parts of a userApp have the test.
func (ua *userApp) test() *testing.T { return ua.wholeApp.T }

func (ua *userApp) downloads() string { return filepath.Join(ua.home, "Downloads") }

// open waits for the window. A failed test then tells what it showed.
func (ua *userApp) open() {
	t := ua.test()
	t.Helper()
	ua.windowPage = ua.openedWindow()
	page := ua.windowPage
	page.until("document.documentElement?.dataset.drop === 'started'")
	// Both lists are in view, also when the browser was killed before it saved the
	// size of its window: without a display it then has 800 pixels.
	page.call("Emulation.setDeviceMetricsOverride", map[string]any{
		"width": 1024, "height": 768, "deviceScaleFactor": 1, "mobile": false,
	})
	page.until("innerWidth >= 900")
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("log of the app:\n%s", ua.log())
		}
	})
}

// firstStart starts the app for the first time and answers its questions.
func (ua *userApp) firstStart() {
	ua.test().Helper()
	ua.start()
	ua.open()
	ua.firstRun()
}

func (ua *userApp) firstRun() {
	ua.test().Helper()
	ua.tap(button("#setupSheet", text.SetupNext))
	ua.tap(button("#setupSheet", text.SetupStart))
	ua.until(`!document.querySelector("dialog[open]")`)
}

// close closes the window and waits for the end of the app.
func (ua *userApp) close() {
	ua.test().Helper()
	ua.closeWindow()
	ua.ends(0, "")
	ua.isFree()
	if left := ua.browserProcesses(); len(left) != 0 {
		ua.test().Errorf("processes are left: %q", left)
	}
}

// browserProcesses returns the arguments of the processes with the profile of
// the app.
func (ua *userApp) browserProcesses() (found []string) {
	ua.test().Helper()
	files, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		ua.test().Fatal(err)
	}
	for _, file := range files {
		// A process can end while the test looks.
		if line, _ := os.ReadFile(file); strings.Contains(string(line), filepath.Join(ua.options.DataDir, "browser")) {
			found = append(found, strings.ReplaceAll(string(line), "\x00", " "))
		}
	}
	return found
}

// The functions below return expressions for elements of the page.

func element(selector string) string { return fmt.Sprintf("document.querySelector(%q)", selector) }

// button is the button in scope with a label that the user reads.
func button(scope, label string) string {
	return fmt.Sprintf(`Array.from(document.querySelectorAll(%q)).find((each) =>
		each.checkVisibility({visibilityProperty: true}) && each.innerText.includes(%q))`, scope+" button", label)
}

// rowOf is the row of a file, a folder or a text in a list: own or received.
func rowOf(tray, name string) string {
	return fmt.Sprintf(`Array.from(document.querySelectorAll("[data-tray=%s] li")).find((row) =>
		row.querySelector("[data-part=name], [data-part=text]").textContent === %q)`, tray, name)
}

// action is a button of a row, by the name that it shows under the pointer.
func action(tray, name, label string) string {
	return fmt.Sprintf(`Array.from(%s?.querySelectorAll("button") ?? []).find((each) => each.title === %q)`, rowOf(tray, name), label)
}

// tap clicks an element with the mouse as soon as nothing covers it.
func (p *windowPage) tap(find string) {
	p.Helper()
	var place string
	p.see("something to click: "+find, func() bool {
		place, _ = p.eval(`((element) => {
			if (!element?.checkVisibility({visibilityProperty: true}) || element.disabled) return "";
			element.scrollIntoView({block: "nearest"});
			const {x, y, width, height} = element.getBoundingClientRect();
			const [left, top] = [x + width / 2, y + height / 2];
			return element.contains(document.elementFromPoint(left, top)) ? left + " " + top : "";
		})(` + find + `)`).(string)
		return place != ""
	})
	left, top, _ := strings.Cut(place, " ")
	x, errX := strconv.ParseFloat(left, 64)
	y, errY := strconv.ParseFloat(top, 64)
	if errX != nil || errY != nil {
		p.Fatalf("place = %q", place)
	}
	for _, kind := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
		params := map[string]any{"type": kind, "x": x, "y": y}
		if kind != "mouseMoved" {
			params["button"], params["clickCount"] = "left", 1
		}
		p.call("Input.dispatchMouseEvent", params)
	}
}

// see is eventually, and tells what the page shows when it does not happen.
func (p *windowPage) see(what string, isIt func() bool) {
	p.Helper()
	happened := false
	defer func() {
		if !happened {
			p.Logf("the page shows:\n%v", p.eval("document.body.innerText"))
		}
	}()
	eventually(p.T, what, isIt)
	happened = true
}

// press types on the keyboard.
func (p *windowPage) press(keys string) {
	p.Helper()
	for _, key := range keys {
		p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "key": string(key), "text": string(key)})
		p.call("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": string(key)})
	}
}

// reads waits until an element shows a text.
func (p *windowPage) reads(find, want string) {
	p.Helper()
	p.see(fmt.Sprintf("%s reads %q", find, want), func() bool {
		return p.eval(fmt.Sprintf(`Boolean(((element) =>
			element?.checkVisibility({visibilityProperty: true}) && element.innerText.includes(%q))(%s))`, want, find)) == true
	})
}

func (p *windowPage) readsSent(name string, state transfer.State) {
	p.Helper()
	p.reads(rowOf("own", name), text.SentState(string(state)))
}

func (p *windowPage) readsReceived(name string, state transfer.State) {
	p.Helper()
	p.reads(rowOf("received", name), text.DownloadState(string(state)))
}

// menu opens a sheet from the menu.
func (p *windowPage) menu(label string) {
	p.Helper()
	p.tap(element("header > [popovertarget=appMenu]"))
	p.tap(button("#appMenu", label))
}

func (p *windowPage) closeSheet() {
	p.Helper()
	p.tap(element("dialog[open] [aria-label=" + text.Close + "]"))
	p.until(`!document.querySelector("dialog[open]")`)
}

// drop drops files and folders of the disk onto the window.
func (p *windowPage) drop(paths ...string) {
	p.Helper()
	for _, kind := range []string{"dragEnter", "dragOver", "drop"} {
		p.call("Input.dispatchDragEvent", map[string]any{"type": kind, "x": 100, "y": 200, "data": map[string]any{
			"items": []any{}, "files": paths, "dragOperationsMask": 1,
		}})
	}
}

// listed is a row as the user sees it, without its numbers.
type listed struct {
	Name, Status, Word string
	Actions            []string
}

// lists returns the rows of both lists.
func (p *windowPage) lists() (lists map[string][]listed) {
	p.Helper()
	result, _ := p.eval(`JSON.stringify(Object.fromEntries(["own", "received"].map((tray) => [tray,
		Array.from(document.querySelectorAll("[data-tray=" + tray + "] li"), (row) => ({
			Name: row.querySelector("[data-part=name], [data-part=text]").textContent,
			Status: row.dataset.status ?? "",
			Word: row.querySelector("[data-part=word]").textContent,
			Actions: Array.from(row.querySelectorAll("[data-part=actions] button"), ({title}) => title),
		}))])))`).(string)
	if err := json.Unmarshal([]byte(result), &lists); err != nil {
		p.Fatal(err)
	}
	return lists
}

// share returns how much of a file its bar shows, from 0 to 1.
func (p *windowPage) share(tray, name string) float64 {
	p.Helper()
	value, _ := p.eval(fmt.Sprintf(`(%s)?.querySelector("progress:not([hidden])")?.value ?? -1`, rowOf(tray, name))).(float64)
	return value
}

// readsTotals compares the statistics on the page and in the configuration.
func (ua *userApp) readsTotals(want config.TransferStats) {
	t := ua.test()
	t.Helper()
	files := func(n int64) string {
		if n == 0 {
			return text.StatsFiles()[0].Text
		}
		return text.Files(n)
	}
	ua.menu(text.MenuStats)
	ua.reads(element("#sentFiles"), files(want.UploadFiles))
	ua.reads(element("#sentSize"), text.Size(want.UploadBytes))
	ua.reads(element("#receivedFiles"), files(want.DownloadFiles))
	ua.reads(element("#receivedSize"), text.Size(want.DownloadBytes))
	ua.closeSheet()
	eventually(t, fmt.Sprintf("the stored totals are %+v", want), func() bool { return ua.stored().TransferStats == want })
}

// hosts creates a code on the page and lets the other device join with it.
func (ua *userApp) hosts(other *otherDevice) {
	ua.test().Helper()
	ua.tap(button("#home", text.MenuHost))
	ua.see("a code", func() bool {
		return len(ua.code()) == 4
	})
	other.join(ua.code())
	ua.readsLinked(other)
}

func (ua *userApp) code() string {
	code, _ := ua.eval(`document.querySelector("#waiting [data-part=code]")?.textContent ?? ""`).(string)
	return code
}

// joins types the code of the other device into the page.
func (ua *userApp) joins(other *otherDevice) {
	ua.test().Helper()
	code := other.host()
	ua.tap(element("#code"))
	ua.press(code)
	ua.readsLinked(other)
}

// readsLinked waits until both sides know each other.
func (ua *userApp) readsLinked(other *otherDevice) {
	t := ua.test()
	t.Helper()
	ua.reads(element("#strip [data-part=linkState]"), text.LinkState(rtc.LinkConnected))
	ua.reads(element("#peer"), otherName)
	computer, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	if name := other.untilLinked().PeerName; name != computer {
		t.Errorf("the other device is connected to %q, want %q", name, computer)
	}
}

// wantOpened checks what the program of the system got.
func (ua *userApp) wantOpened(target string) {
	t := ua.test()
	t.Helper()
	eventually(t, "xdg-open "+target, func() bool { return slices.Equal(ua.opened(), []string{target}) })
}

// loadAgain reloads the page while a transfer runs: the browser asks, and the user
// goes on.
func (p *windowPage) loadAgain() {
	p.Helper()
	p.call("Page.enable", nil)
	p.eval(`globalThis.isOld = true; setTimeout(() => location.reload()); 0`)
	p.see("the browser asks before it leaves the page", func() bool {
		return p.call("Page.handleJavaScriptDialog", map[string]any{"accept": true}) != nil
	})
	p.call("Page.disable", nil)
	p.until("!globalThis.isOld && document.documentElement?.dataset.drop === 'started'")
}

// keptBytes returns how many bytes of an unfinished file are recorded.
func (ua *userApp) keptBytes(name string) int64 {
	t := ua.test()
	t.Helper()
	records, err := filepath.Glob(filepath.Join(ua.downloads(), ".drop-partial", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range records {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var record struct {
			Name  string `json:"name"`
			Bytes int64  `json:"bytes"`
		}
		if err := json.Unmarshal(data, &record); err != nil {
			t.Fatal(err)
		}
		if record.Name == name {
			info, err := os.Stat(path[:len(path)-len(".json")] + ".data")
			if err != nil || info.Size() < record.Bytes {
				t.Fatalf("%d bytes of %s are recorded, and its file has %v, %v", record.Bytes, name, info, err)
			}
			return record.Bytes
		}
	}
	t.Fatalf("nothing is recorded for %s: %q", name, records)
	return 0
}
