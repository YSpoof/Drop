package pagetest

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"drop/internal/rtc"
	"drop/internal/text"
	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

// Firefox prints what a page writes with console methods, and the name of the
// address service leads nowhere: after a reload the page asks for its address
// before stubAddress can answer, and the test needs no internet.
var firefoxPrefs = []string{
	`user_pref("devtools.console.stdout.content", true);`,
	`user_pref("network.dns.localDomains", "api.ipify.org");`,
}

// foxPage is livePage in Firefox.
type foxPage struct {
	*enginetest.Firefox
	t    *testing.T
	site *liveSite
	wide bool
	// told are the lines of the console that the test has seen.
	told map[string]bool
	// allowed is a part of the messages that the test expects.
	allowed string
	// saved are the names in the download folder that the test has looked at.
	saved []string
}

// openFirefox starts Firefox for a visit of the site in a window of this width.
func openFirefox(t *testing.T, binary string, site *liveSite, width int, prefs ...string) *foxPage {
	t.Helper()
	f := enginetest.StartFirefox(t, binary, slices.Concat(firefoxPrefs, prefs)...)
	f.Timeout = liveTimeout
	p := &foxPage{Firefox: f, t: t, site: site, told: map[string]bool{}}
	// The first page of Firefox is one of its own, which takes no scripts.
	p.Open(t, "about:blank")
	p.resize(width)
	return p
}

// firstVisit is livePage.firstVisit.
func (p *foxPage) firstVisit() {
	p.t.Helper()
	p.open("/")
	p.tap(setupNext)
	p.waitText(setupNext, text.SetupStart)
	p.tap(setupNext)
	p.waitVisible(setupSheet, false)
}

// join lets the page host, and a new Go peer join it.
func (p *foxPage) join() *goPeer {
	p.t.Helper()
	p.stubAddress()
	p.tap(hostButton)
	p.waitVisible("[data-part=code]", true)
	other := newGoPeer(p.t, p.site)
	other.join(p.text("[data-part=code]"))
	p.waitConnected(other, 0)
	return other
}

// TestEndToEndInFirefox is a visit of the real page with the Firefox of
// $DROP_FIREFOX, with a Go engine as the other device. Each step needs the ones
// before it only as far as the session goes.
func TestEndToEndInFirefox(t *testing.T) {
	binary := os.Getenv("DROP_FIREFOX")
	if binary == "" {
		t.Skip("set DROP_FIREFOX to a Firefox binary to use the page with it")
	}
	for _, width := range widths {
		t.Run(strconv.FormatInt(width, 10), func(t *testing.T) { visitInFirefox(t, binary, int(width)) })
	}
}

func visitInFirefox(t *testing.T, binary string, width int) {
	const (
		received = "Áudio da reunião.m4a"
		sent     = "Relatório final.pdf"
		words    = "Rua das Palmeiras, 120\nO interfone está quebrado 🎉"
		size     = 3*mib + 7
	)
	inFolder := []string{"Fotos da Viagem/capa.jpg", "Fotos da Viagem/Praia/ação 1.jpg"}
	dir := writeLive(t, map[string]int64{received: size, sent: size, inFolder[0]: 300_000, inFolder[1]: mib + 3})
	site := newLiveSite(t)
	other := newGoPeer(t, site)
	p := openFirefox(t, binary, site, width)

	// step runs one step of the visit, which reports its own failures.
	step := func(name string, run func()) bool {
		return t.Run(name, func(st *testing.T) {
			p.t, other.t = st, st
			defer func() {
				p.report()
				p.t, other.t = t, t
			}()
			run()
		})
	}

	if !step("start", func() {
		p.checkCollector()
		p.open("/")
		p.waitVisible(setupSheet, true)
		p.wantHolds(setupSheet, text.SetupTitle, text.SetupStep1, text.SetupNext)
		p.tap(setupNext)
		p.waitText(setupNext, text.SetupStart)
		p.tap(setupNext)
		p.waitVisible(setupSheet, false)
		p.wantScreen("home")
		p.wantHolds("#home", text.HomeShow, text.HomeShowHint, text.MenuHost, text.MenuJoin)
	}) {
		return
	}

	if !step("host", func() {
		p.stubAddress()
		p.tap(hostButton)
		p.waitVisible("[data-part=code]", true)
		code := p.text("[data-part=code]")
		if !regexp.MustCompile(`^\d{4}$`).MatchString(code) {
			p.t.Fatalf("the page shows the code %q", code)
		}
		p.wantScreen("waiting")
		other.join(code)
		p.waitConnected(other, 0)
		p.wantScreen("transfer")
		p.wantText("[data-part=lan]", text.LabelLAN)
		got := other.waitLink(0)
		p.t.Logf("the Go peer is connected to %q, lan %t", got.PeerName, got.LAN)
		if got.PeerName != text.NewShellTexts().Devices["linux"] || !got.LAN {
			p.t.Errorf("the Go peer is connected to %+v", got)
		}
	}) {
		return
	}

	step("receive a file", func() {
		path := filepath.Join(dir, received)
		own := other.add(path)
		p.waitRow("received", received, text.Size(size))
		p.waitRow("received", received, text.DownloadState(string(transfer.StateAvailable)))
		p.act("received", received, "download")
		wantSame(p.t, p.waitSaved(received, size), path)
		p.waitRow("received", received, text.DownloadState(string(transfer.StateDone)))
		other.waitOwn(0, own.ID, transfer.StateDelivered)
		p.wantStreamed(1)
	})

	step("download it again", func() {
		p.act("received", received, "downloadAgain")
		wantSame(p.t, p.waitSaved("Áudio da reunião(1).m4a", size), filepath.Join(dir, received))
		p.waitRow("received", received, text.DownloadState(string(transfer.StateDone)))
		p.waitVisible(p.rowOf("received", received)+" [data-action=downloadAgain]", true)
		p.wantStreamed(2)
	})

	step("receive a folder", func() {
		const folder = "Fotos da Viagem"
		other.addFolder(filepath.Join(dir, folder), inFolder...)
		p.waitRow("received", folder, "2 arquivos")
		p.act("received", folder, "download")
		p.waitRow("received", folder, text.DownloadState(string(transfer.StateDone)))
		wantZip(p.t, p.waitSaved(folder+".zip", 300_000+mib+3), dir, inFolder...)
		p.wantStreamed(3)
	})

	step("send a text", func() {
		p.look("own")
		for _, selector := range addEntry("text", p.wide) {
			p.tap(selector)
		}
		p.waitVisible(textSheet, true)
		p.waitFor("the focus on the text field", `document.activeElement?.id === "draft"`)
		p.SendKeys(p.t, "#draft", words)
		p.frames()
		if got := enginetest.EvalFirefox[string](p.t, p.Firefox, `document.getElementById("draft").value`); got != words {
			p.t.Errorf("the field holds %q, want %q", got, words)
		}
		p.tap(sendButton)
		p.waitVisible(textSheet, false)
		waitEvent(other, 0, "the text", func(e transfer.OfferReceived) bool {
			return e.Kind == transfer.KindText && e.Text == words
		})
		p.waitRow("own", words, text.SentState(string(transfer.StateDelivered)))
	})

	// Files that are dragged from outside the window are left out: Marionette
	// cannot drag them.
	step("send a file", func() {
		const input = "#addTools [data-pick=files]"
		// Marionette cannot answer the dialog of the browser. So the dialog is
		// refused, and the path goes to the input that would have opened it.
		enginetest.EvalFirefox[any](p.t, p.Firefox, `document.querySelector("`+input+`").addEventListener("click", (event) => {
			event.preventDefault();
			event.target.dataset.asked = String(navigator.userActivation.isActive);
		}, {once: true})`)
		p.look("own")
		for _, selector := range addEntry("files", p.wide) {
			p.tap(selector)
		}
		asked := fmt.Sprintf(`document.querySelector(%q).dataset.asked`, input)
		p.waitFor("a dialog for files", asked)
		if got := enginetest.EvalFirefox[string](p.t, p.Firefox, asked); got != "true" {
			p.t.Error("the dialog for files opens without the click of the user")
		}
		path := filepath.Join(dir, sent)
		p.SendKeys(p.t, input, path)
		p.waitText("#toasts", "1 arquivo adicionado")
		p.waitRow("own", sent, text.SentState(string(transfer.StateOffered)))
		offered := other.waitOffer(sent)
		other.engine.Pull(offered.ID)
		wantSame(p.t, other.received(offered.ID), path)
		p.waitRow("own", sent, text.SentState(string(transfer.StateDelivered)))
	})

	step("service worker", func() {
		p.waitFor("an active service worker",
			`navigator.serviceWorker.getRegistration("/").then((found) => found?.active?.state === "activated")`)
		p.t.Logf("before the reload: %s", p.workerAndStores())
		from := other.mark()
		p.open("/")
		p.t.Logf("after the reload: %s", p.workerAndStores())
		if !p.is(`navigator.serviceWorker.controller !== null`) {
			p.t.Error("no service worker controls the page after the reload")
		}
		if !p.is(`caches.keys().then((names) => names.some((name) => name.startsWith("dropWeb-")))`) {
			p.t.Error("the worker stored no files of its build")
		}
		p.waitConnected(other, from)
		p.wantScreen("transfer")
		p.wantVisible(setupSheet, false)
	})

	step("leave", func() {
		p.tap(leaveButton)
		p.waitVisible(hostButton+":enabled", true)
		p.wantScreen("home")
		p.wantVisible(leaveSheet, false)
		other.waitEnded(rtc.OutcomeEnded)
	})
}

// resize makes the page as wide and as high as the windows of the tests with
// Chrome, as far as Firefox allows.
func (p *foxPage) resize(width int) {
	p.t.Helper()
	const height = 800
	const measure = `[innerWidth, innerHeight, outerWidth, outerHeight]`
	p.SetWindowSize(p.t, width, height)
	got := enginetest.EvalFirefox[[]int](p.t, p.Firefox, measure)
	// The bars of the browser take their part of the window.
	p.SetWindowSize(p.t, width+got[2]-got[0], height+got[3]-got[1])
	got = enginetest.EvalFirefox[[]int](p.t, p.Firefox, measure)
	p.t.Logf("the page is %dx%d in a window of %dx%d", got[0], got[1], got[2], got[3])
	p.wide = got[0] >= 900
}

// checkCollector makes sure that a page with problems would be noticed: by the
// console of the browser, and by what Firefox prints.
func (p *foxPage) checkCollector() {
	p.t.Helper()
	const script = `<script>console.error("written");Promise.reject(new Error("refused"));throw new Error("thrown")</script>`
	p.Open(p.t, "data:text/html,"+url.PathEscape(script))
	for limit := time.Now().Add(liveTimeout); ; time.Sleep(50 * time.Millisecond) {
		got := strings.Join(append(p.Problems(p.t, "data:"), p.printed()...), "\n")
		// The words alone are in the address of the page, which each message names.
		if strings.Contains(got, `console.error: "written"`) && strings.Contains(got, "Error: refused") &&
			strings.Contains(got, "Error: thrown") {
			break
		}
		if time.Now().After(limit) {
			p.t.Fatalf("the problems of a page are not noticed: %q", got)
		}
	}
	for _, line := range p.printed() {
		p.told[line] = true
	}
}

// printed returns the lines that pages wrote with console methods.
func (p *foxPage) printed() (lines []string) {
	p.t.Helper()
	log, err := os.ReadFile(p.Log)
	if err != nil {
		p.t.Fatal(err)
	}
	for line := range strings.Lines(string(log)) {
		if strings.HasPrefix(line, "console.") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	return lines
}

// report fails the step for each new problem of the page, and says what a failed
// step leaves behind.
func (p *foxPage) report() {
	p.t.Helper()
	for _, line := range append(p.Problems(p.t, p.site.url), p.printed()...) {
		if p.told[line] {
			continue
		}
		p.told[line] = true
		// A warning, such as one of the style sheet, breaks nothing.
		if strings.HasPrefix(line, "warning: ") || p.allowed != "" && strings.Contains(line, p.allowed) {
			p.t.Log(line)
		} else {
			p.t.Errorf("console of Firefox: %s", line)
		}
	}
	if !p.t.Failed() {
		return
	}
	p.t.Logf("the page shows: %s", p.shows())
	log, err := os.ReadFile(p.Log)
	if err != nil {
		p.t.Log(err)
	}
	p.t.Logf("end of the log of Firefox:\n%s", log[max(0, len(log)-2048):])
}

// shows returns the visible text of the page.
func (p *foxPage) shows() string {
	p.t.Helper()
	return enginetest.EvalFirefox[string](p.t, p.Firefox, `document.body.innerText.replace(/\s+/g, " ").trim()`)
}

func (p *foxPage) is(condition string) bool {
	p.t.Helper()
	return enginetest.EvalFirefox[bool](p.t, p.Firefox, condition)
}

// frames waits until the page shows the effect of a step.
func (p *foxPage) frames() {
	p.t.Helper()
	enginetest.EvalFirefox[any](p.t, p.Firefox, `(async () => {
		for (let frame = 0; frame < 4; frame++) {
			const {promise, resolve} = Promise.withResolvers();
			requestAnimationFrame(resolve);
			await promise;
		}
	})()`)
}

// waitFor waits until a condition is truthy, and says what the page shows when it
// does not become so.
func (p *foxPage) waitFor(what, condition string) {
	p.t.Helper()
	for limit := time.Now().Add(liveTimeout); !p.is("Promise.resolve(" + condition + ").then(Boolean)"); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(limit) {
			p.t.Fatalf("no %s: the page shows %q", what, p.shows())
		}
	}
}

func (p *foxPage) open(address string) {
	p.t.Helper()
	p.Open(p.t, p.site.url+address)
	p.waitFor("a started page", started)
}

// stubAddress is stubAddressService for a page that is loaded already.
func (p *foxPage) stubAddress() {
	p.t.Helper()
	enginetest.EvalFirefox[any](p.t, p.Firefox, `void (() => {
		const send = window.fetch.bind(window);
		window.fetch = (address, ...rest) => (String(address).startsWith("https://api.ipify.org")
			? Promise.resolve(new window.Response("`+livePublicAddress+`"))
			: send(address, ...rest));
	})()`)
}

// text is feedPage.text.
func (p *foxPage) text(selector string) string {
	p.t.Helper()
	return enginetest.EvalFirefox[string](p.t, p.Firefox, fmt.Sprintf(`(() => {
		const element = document.querySelector(%q);
		return element?.checkVisibility({visibilityProperty: true}) ? element.innerText.replace(/\s+/g, " ").trim() : "";
	})()`, selector))
}

func (p *foxPage) waitText(selector, want string) {
	p.t.Helper()
	p.waitFor(fmt.Sprintf("%s with %q", selector, want), fmt.Sprintf(`(() => {
		const element = document.querySelector(%q);
		return element?.checkVisibility({visibilityProperty: true}) && element.innerText.replace(/\s+/g, " ").includes(%s);
	})()`, selector, jsonOf(p.t, want)))
}

func (p *foxPage) wantText(selector, want string) {
	p.t.Helper()
	if got := p.text(selector); got != want {
		p.t.Errorf("%s shows %q, want %q", selector, got, want)
	}
}

// wantHolds wants each of the texts in an element.
func (p *foxPage) wantHolds(selector string, texts ...string) {
	p.t.Helper()
	got := p.text(selector)
	for _, want := range texts {
		if !strings.Contains(got, want) {
			p.t.Errorf("%s shows %q, without %q", selector, got, want)
		}
	}
}

// shownJS tells whether the first element for the selector is visible.
func shownJS(selector string) string {
	return fmt.Sprintf(`!!document.querySelector(%q)?.checkVisibility({visibilityProperty: true})`, selector)
}

func (p *foxPage) waitVisible(selector string, want bool) {
	p.t.Helper()
	p.waitFor(fmt.Sprintf("%s visible: %t", selector, want), fmt.Sprintf("%s === %t", shownJS(selector), want))
}

func (p *foxPage) wantVisible(selector string, want bool) {
	p.t.Helper()
	if got := p.is(shownJS(selector)); got != want {
		p.t.Errorf("%s visible: %v, want %v", selector, got, want)
	}
}

// wantScreen is feedPage.wantScreen.
func (p *foxPage) wantScreen(want string) {
	p.t.Helper()
	got := enginetest.EvalFirefox[string](p.t, p.Firefox, `(() => {
		const shown = (selector) => document.querySelector(selector).checkVisibility();
		const screens = {home: "#home", joining: "#joining", waiting: "#waiting", transfer: "#trays"};
		return Object.keys(screens).filter((name) => shown(screens[name]) &&
			(name !== "transfer" || !shown("#waiting"))).join();
	})()`)
	if got != want {
		p.t.Errorf("screen %q, want %q", got, want)
	}
}

// tap is livePage.tap.
func (p *foxPage) tap(selector string) {
	p.t.Helper()
	p.waitFor(selector+" that can be clicked", fmt.Sprintf(`(() => {
		const element = document.querySelector(%q);
		if (!element?.checkVisibility({visibilityProperty: true}) || element.disabled) return false;
		element.scrollIntoView({block: "nearest"});
		const {x, y, width, height} = element.getBoundingClientRect();
		return element.contains(document.elementFromPoint(x + width / 2, y + height / 2));
	})()`, selector))
	p.Click(p.t, selector)
	p.frames()
}

func (p *foxPage) waitConnected(other *goPeer, from int) {
	p.t.Helper()
	p.waitText(link, text.LinkState("connected"))
	p.waitText(peer, livePeerName)
	other.waitLink(from)
}

// look is livePage.look.
func (p *foxPage) look(tray string) {
	p.t.Helper()
	if !p.wide && !p.is(fmt.Sprintf(`document.getElementById("%sTray").hasAttribute("data-open")`, tray)) {
		p.tap("#" + tray + "Tab")
	}
}

// rowOf is livePage.rowOf.
func (p *foxPage) rowOf(tray, name string) string {
	p.t.Helper()
	place := fmt.Sprintf(`Array.from(document.querySelectorAll("[data-tray=%s] li")).findIndex((row) =>
		row.querySelector("[data-part=name], [data-part=text]").textContent === %s)`, tray, jsonOf(p.t, name))
	p.waitFor("row of "+name, place+" >= 0")
	return row(tray, enginetest.EvalFirefox[int](p.t, p.Firefox, place)+1)
}

func (p *foxPage) waitRow(tray, name, want string) {
	p.t.Helper()
	p.rowOf(tray, name)
	p.look(tray)
	p.waitText(p.rowOf(tray, name), want)
}

// act presses a button of a row.
func (p *foxPage) act(tray, name, action string) {
	p.t.Helper()
	p.rowOf(tray, name)
	p.look(tray)
	p.tap(p.rowOf(tray, name) + " [data-action=" + action + "]")
}

// waitSaved waits until the download folder holds the finished file with this name
// and at least so many bytes, beside those that the test has looked at and nothing
// else. It returns its path.
func (p *foxPage) waitSaved(name string, size int64) string {
	p.t.Helper()
	want := slices.Sorted(slices.Values(append(slices.Clone(p.saved), name)))
	path := filepath.Join(p.Downloads, name)
	for limit := time.Now().Add(liveTimeout); ; time.Sleep(50 * time.Millisecond) {
		entries, err := os.ReadDir(p.Downloads)
		if err != nil {
			p.t.Fatal(err)
		}
		var found []string
		for _, entry := range entries {
			found = append(found, entry.Name())
		}
		slices.Sort(found)
		// Until a download has ended, its content is in a .part file and the file
		// itself is empty.
		if info, err := os.Stat(path); err == nil && info.Size() >= size && slices.Equal(found, want) {
			p.saved = want
			return path
		}
		if time.Now().After(limit) {
			p.t.Fatalf("Firefox did not save %q: it holds %q, and the page shows %q", name, found, p.shows())
		}
	}
}

// wantStreamed wants so many downloads of this document from the service worker.
// Their frames stay for some minutes.
func (p *foxPage) wantStreamed(count int) {
	p.t.Helper()
	if got := enginetest.EvalFirefox[int](p.t, p.Firefox, `document.querySelectorAll("iframe[src^='`+downloadPrefix+`']").length`); got != count {
		p.t.Errorf("%d downloads came through the service worker, want %d", got, count)
	}
}

// workerAndStores describes the worker of the page and what it keeps.
func (p *foxPage) workerAndStores() string {
	p.t.Helper()
	return enginetest.EvalFirefox[string](p.t, p.Firefox, `(async () => {
		const stores = [];
		for (const name of await caches.keys()) {
			stores.push(name + " with " + (await (await caches.open(name)).keys()).length + " files");
		}
		return "controller " + navigator.serviceWorker.controller?.scriptURL + ", stores " + JSON.stringify(stores);
	})()`)
}
