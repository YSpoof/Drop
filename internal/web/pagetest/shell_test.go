package pagetest

import (
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"

	"drop/internal/text"
	"drop/internal/web/enginetest"
)

// visit loads another address of the site and waits for the framework. The browser
// would ask first about transfers that a scenario left unfinished, so there are none.
func (p *feedPage) visit(address string) {
	p.t.Helper()
	origin := enginetest.Eval[string](p.t, p.Page, `(() => {
		dispatchEvent(new CustomEvent("drop:counts", {detail: {ToSend: 0, ToSendTexts: 0, Unfinished: 0, Unsaved: 0}}));
		return location.origin;
	})()`)
	run(p.t, p.Page, chromedp.Navigate(origin+address))
	p.Wait(p.t, `document.documentElement.dataset.templstack === "ready"`)
}

// The feed when nothing has happened yet.
var attached = []event{
	{"type": "reset"},
	{"type": "browserInfo", "storage": "disk", "saveByTap": false, "missing": []string{}},
	{"type": "settings", "autoDownload": false, "name": ""},
	{"type": "resetEnd"},
}

// attach plays the state on attaching, with more events before its end.
func (p *feedPage) attach(more ...event) {
	p.t.Helper()
	last := len(attached) - 1
	p.push(slices.Concat(attached[:last], more, attached[last:])...)
	// The start looks for shared files before the user or the address can connect.
	p.Wait(p.t, `document.querySelector("#host:enabled") || feed.hasCommands()`)
}

// atEachSize runs a scenario on a new page at address, in windows of both sizes.
func (p *feedPage) atEachSize(t *testing.T, scenario, address string, run func(p *feedPage, wide bool)) {
	for _, width := range widths {
		t.Run(scenario+"/"+strconv.FormatInt(width, 10), func(t *testing.T) {
			p := &feedPage{p.Page, t}
			p.resize(width)
			p.visit(address)
			p.Wait(t, started)
			run(p, width >= 900)
		})
	}
}

// asked is a command that the shell sent.
type asked struct {
	Type string `json:"type"`
	Code string `json:"code"`
	Text string `json:"text"`
	Name string `json:"name"`
	On   bool   `json:"on"`
}

func (p *feedPage) wantAsked(want ...asked) {
	p.t.Helper()
	p.do("")
	got := enginetest.Eval[[]asked](p.t, p.Page, "feed.takeCommands()")
	if !slices.Equal(got, want) {
		p.t.Errorf("commands %+v, want %+v", got, want)
	}
}

// wantToasts compares the messages on the page, as "kind: text".
func (p *feedPage) wantToasts(want ...string) {
	p.t.Helper()
	got := enginetest.Eval[[]string](p.t, p.Page,
		"Array.from(document.querySelectorAll('#toasts [data-kind]'), (toast) => `${toast.dataset.kind}: ${toast.querySelector('p').textContent}`)")
	if !slices.Equal(got, want) {
		p.t.Errorf("messages %q, want %q", got, want)
	}
}

// wantScreen wants exactly one screen, with the focus on its heading unless it
// is the first one.
func (p *feedPage) wantScreen(want string) {
	p.t.Helper()
	got := enginetest.Eval[string](p.t, p.Page, `(() => {
		const shown = (selector) => document.querySelector(selector).checkVisibility();
		const screens = {home: "#home", joining: "#joining", waiting: "#waiting", transfer: "#trays"};
		return Object.keys(screens).filter((name) => shown(screens[name]) &&
			(name !== "transfer" || !shown("#waiting"))).join();
	})()`)
	if got != want {
		p.t.Errorf("screen %q, want %q", got, want)
	}
}

func (p *feedPage) wantHeadingFocused() {
	p.t.Helper()
	if !p.is(`document.activeElement.localName === "h1" && document.activeElement.checkVisibility()`) {
		p.t.Error("the focus is not on the heading of the screen")
	}
}

// insert puts the text into the element that has the focus, as a paste does.
func (p *feedPage) insert(text string) {
	p.t.Helper()
	if _, err := chromedp.Call(p.Context(), input.InsertText, input.InsertTextParams{Text: text}); err != nil {
		p.t.Fatal(err)
	}
	p.do("")
}

func (p *feedPage) field() string {
	p.t.Helper()
	return enginetest.Eval[string](p.t, p.Page, `document.getElementById("code").value`)
}

func (p *feedPage) wantField(want string) {
	p.t.Helper()
	boxes := enginetest.Eval[string](p.t, p.Page, `Array.from(document.querySelectorAll("#code ~ span"), (box) => box.textContent).join("")`)
	if got := p.field(); got != want || boxes != want {
		p.t.Errorf("the field holds %q and shows %q, want %q", got, boxes, want)
	}
}

const (
	receivedTray = "#trays > section:last-of-type"
	hostButton   = "#host"
	codeField    = "#code"
	failure      = "#codeError"
	link         = "[data-part=linkState]"
	peer         = "[data-part=peerName]"
)

var (
	hostSession = event{"type": "sessionStarted", "role": "host"}
	guest4821   = event{"type": "sessionStarted", "role": "guest", "code": "4821"}
)

func codeIs(code string) event { return event{"type": "code", "code": code} }

func linkWith(state string, more event) event {
	all := linkState(state)
	for name, value := range more {
		all[name] = value
	}
	return all
}

func ended(outcome string, more event) event {
	all := event{"type": "sessionEnded", "outcome": outcome}
	for name, value := range more {
		all[name] = value
	}
	return all
}

func connectedTo(name string, lan bool) event {
	return linkWith("connected", event{"deviceId": "d1", "peerName": name, "lan": lan, "peer": "new"})
}

// A start before the framework has bound the page waits for it, and one after it
// does not. Covers "Dependence on the feed" for the moment of the start.
func TestStartWithTheFramework(t *testing.T) {
	p := openShell(t, "/?hold")
	p.Wait(t, `document.documentElement.dataset.held === ""`)
	p.do(`delete document.documentElement.dataset.templstack; window.done = false; feed.begin().then(() => { done = true; })`)
	if p.is("feed.listens() || done") {
		t.Error("the interface started before the page was ready")
	}
	p.do(`document.documentElement.dataset.templstack = "ready"; document.dispatchEvent(new CustomEvent("templstack:ready"))`)
	p.Wait(t, "done")
	p.attach()
	p.wantVisible(hostButton+":enabled", true)

	p.visit("/?hold")
	p.Wait(t, `document.documentElement.dataset.held === ""`)
	enginetest.Eval[any](t, p.Page, "feed.begin()") // the event does not come again
	p.attach()
	p.wantVisible(hostButton+":enabled", true)
}

// tapDisabled taps a button that is disabled.
func (p *feedPage) tapDisabled(selector string) {
	p.t.Helper()
	p.wantVisible(selector+":disabled", true)
	p.do(fmt.Sprintf(`document.querySelector(%q).click()`, selector))
}

func TestReadyToConnect(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Fast tap while the page starts", "/?c=4821", func(p *feedPage, wide bool) {
		p.wantVisible(codeField+":disabled", true)
		p.tapDisabled(hostButton)
		p.wantAsked()
		p.attach()
		p.wantAsked(asked{Type: "join", Code: "4821"})
	})

	// The feed answers late, as that of the desktop app does.
	page.atEachSize(t, "Double click", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.doubleClick(hostButton)
		p.wantAsked(asked{Type: "host"})
		p.wantVisible(hostButton+":disabled", true)
		p.push(event{"type": "commandFailed", "command": "host", "reason": "state"})
		p.wantVisible(hostButton+":enabled", true)
		x, y := p.middle(hostButton)
		run(p.t, p.Page, chromedp.MouseClickXY(x, y))
		run(p.t, p.Page, chromedp.MouseClickXY(x, y, chromedp.ClickCount(2)))
		p.wantAsked(asked{Type: "host"})
		p.push(hostSession, codeIs("4821"))
		p.wantScreen("waiting")
	})

	page.atEachSize(t, "Enter after the fourth digit", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.click(codeField)
		p.press("482")
		run(p.t, p.Page, chromedp.KeyEvent("1\r"))
		p.do(`document.querySelector("#home form").requestSubmit()`)
		p.wantAsked(asked{Type: "join", Code: "4821"})
	})

	page.atEachSize(t, "Answer lost with the engine", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.click(hostButton)
		p.push(attached...)
		p.wantVisible(hostButton+":enabled", true)
	})

	page.atEachSize(t, "New code right after leaving", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.click(hostButton)
		p.push(hostSession, codeIs("4821"))
		p.click("#leave")
		p.wantScreen("home")
		p.tapDisabled(hostButton)
		p.wantAsked(asked{Type: "host"}, asked{Type: "end"})
		p.push(ended("ended", nil))
		p.wantVisible(hostButton+":enabled", true)
		p.click(hostButton)
		p.wantAsked(asked{Type: "host"})
	})
}

// The feed of the desktop app learns the name of the device from its engine.
func TestNameOfTheDeviceComesLate(t *testing.T) {
	p := openShell(t, "/?lateName")
	p.attach()
	p.push(guest4821)
	if got := enginetest.Eval[string](t, p.Page, `document.querySelector("[data-part=ownName]").textContent`); got != "Celular Android" {
		t.Errorf("this device is %q", got)
	}
}

func TestSecondStart(t *testing.T) {
	p := openShell(t, "/")
	if got := enginetest.Eval[string](t, p.Page, `feed.begin().then(() => "started", ({message}) => message)`); got != "alreadyStarted" {
		t.Errorf("the second start: %q", got)
	}
	p.attach()
	p.click(hostButton)
	p.wantAsked(asked{Type: "host"})
}

func TestDependenceOnTheFeed(t *testing.T) {
	page := openShell(t, "/")
	items := []event{ownFile("o1", "a.txt", 10), offer("r1", "b.txt", 20), received("r1", "receiving")}

	page.atEachSize(t, "Feed attached again", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.push(guest4821, connectedTo("Galaxy de Ana", true))
		p.push(items...)
		p.wantAsked()
		replay := event{"type": "sessionStarted", "role": "guest", "code": "4821", "linked": true}
		p.attach(append([]event{replay, connectedTo("Galaxy de Ana", true)}, items...)...)
		p.wantScreen("transfer")
		p.wantText(peer, "Galaxy de Ana")
		p.wantText(link, "Conectado")
		for _, tray := range []string{ownTray, receivedTray} {
			if got := enginetest.Eval[int](p.t, p.Page, fmt.Sprintf(`document.querySelectorAll("%s li").length`, tray)); got != 1 {
				p.t.Errorf("%d rows in %s, want 1", got, tray)
			}
		}
		p.wantAsked()
		p.wantToasts()
	})

	page.atEachSize(t, "Engine without browser parts", "/", func(p *feedPage, wide bool) {
		p.push(event{"type": "reset"}, event{"type": "settings", "autoDownload": false, "name": ""}, event{"type": "resetEnd"})
		p.Wait(p.t, `document.querySelector("#host:enabled") !== null`)
		p.click(hostButton)
		p.wantAsked(asked{Type: "host"})
		p.push(hostSession, codeIs("4821"), connectedTo("Galaxy de Ana", false), offer("r1", "b.txt", 20), received("r1", "done"))
		p.wantScreen("transfer")
		p.wantVisible(receivedTray+" [data-action=save]", false)
	})
}

// What the shell asks for beside the session, from the events of its table.
func TestShellActions(t *testing.T) {
	p := openShell(t, "/")
	p.attach(ownFile("o1", "a.txt", 10), ownFile("o2", "b.txt", 10),
		offer("r1", "c.txt", 20), received("r1", "done"), copies("ready", "r1"))
	ask := func(name, detail string) {
		p.do(fmt.Sprintf(`dispatchEvent(new CustomEvent("drop:%s", {detail: %s}))`, name, detail))
	}
	ask("sendText", `"olá"`)
	p.wantAsked(asked{Type: "addText", Text: "olá"})
	ask("saveSettings", `{Name: "Ana", AutoDownload: true, Notify: false, NotifyBlocked: false, SetupDone: true, DonationDue: false, Developer: false}`)
	p.wantAsked(asked{Type: "setName", Name: "Ana"}, asked{Type: "setAutoDownload", On: true})
	if !p.is("feed.store.values().setupDone") {
		t.Error("the settings were not stored")
	}
	ask("saveAll", "null")
	p.wantCommand("save", "r1")
	ask("discardAll", `"toSend"`)
	p.wantCommand("remove", "added-o1", "added-o2")
	ask("discardAll", `"received"`)
	p.wantCommand("dismiss", "r1")
	p.do(`feed.store.countFile(true, 5)`)
	ask("resetStats", "null")
	if p.is("feed.store.values().sentFiles > 0") {
		t.Error("the statistics were not reset")
	}
}

// The shell gets the counts at most 4 times per second.
func TestCountsAreRare(t *testing.T) {
	p := openShell(t, "/")
	p.attach()
	p.do(`window.counts = []; addEventListener("drop:counts", ({detail}) => counts.push(detail))`)
	p.pass(1000)
	p.do("counts.length = 0")
	for i := range 20 {
		p.push(offer(fmt.Sprintf("r%d", i), fmt.Sprintf("%d.txt", i), 1), received(fmt.Sprintf("r%d", i), "pulled"))
		p.pass(50)
	}
	got := enginetest.Eval[[]map[string]int](t, p.Page, "counts")
	if len(got) < 2 || len(got) > 4 || got[len(got)-1]["Unfinished"] < 15 {
		t.Errorf("counts in one second: %v", got)
	}
}

// The page asks the framework for nothing after its load: an answer to an older
// build would load the page again and end the session.
func TestNoRequestToTheFramework(t *testing.T) {
	p := openShell(t, "/")
	const requests = `performance.getEntriesByType("resource").filter(({name}) => new URL(name).pathname.startsWith("/_templstack/")).length`
	p.attach()
	before := enginetest.Eval[int](t, p.Page, requests)
	p.click(hostButton)
	p.push(hostSession, codeIs("4821"), connectedTo("Galaxy de Ana", true), offer("r1", "a.txt", 1))
	p.click("#leave")
	p.push(ended("ended", nil))
	p.attach()
	p.click(codeField)
	p.press("4821")
	p.push(guest4821, ended("joinFailed", event{"reason": "invalid"}))
	p.wantScreen("home")
	if got := enginetest.Eval[int](t, p.Page, requests); got != before {
		t.Errorf("%d requests to the framework after the load", got-before)
	}
}

// wantFits wants nothing on the page to be wider than the window.
func (p *feedPage) wantFits(screen string) {
	p.t.Helper()
	p.wantNone(screen+" is wider than the window", "element.getBoundingClientRect().right > innerWidth + 0.5")
	p.wantNoSidewaysScroll(screen)
}

func (p *feedPage) wantNoSidewaysScroll(screen string) {
	p.t.Helper()
	p.wantNone(screen+" scrolls sideways", `element.scrollWidth > element.clientWidth &&
		(element.localName === "html" || ["auto", "scroll"].includes(getComputedStyle(element).overflowX))`)
}

// wantNone wants no visible element for a condition.
func (p *feedPage) wantNone(what, condition string) {
	p.t.Helper()
	found := enginetest.Eval[[]string](p.t, p.Page, `Array.from(document.querySelectorAll("html, header *, main *, dialog[open], dialog[open] *"))
		.filter((element) => element.checkVisibility({visibilityProperty: true}) && !element.closest(".sr-only") && (`+condition+`))
		.map((element) => element.outerHTML.slice(0, 200))`)
	if len(found) > 0 {
		p.t.Errorf("%s: %q", what, found)
	}
}

// wantReachable wants controls that are large enough and that nothing covers once
// they are scrolled into view.
func (p *feedPage) wantReachable(screen string, selectors ...string) {
	p.t.Helper()
	for _, selector := range selectors {
		if !p.is(fmt.Sprintf(`(() => {
			const element = document.querySelector(%q);
			element.scrollIntoView({block: "nearest"});
			const {x, y, width, height} = element.getBoundingClientRect();
			return width >= 44 && height >= 44 && element.contains(document.elementFromPoint(x + width / 2, y + height / 2));
		})()`, selector)) {
			p.t.Errorf("%s: %s cannot be reached", screen, selector)
		}
	}
}

// Every screen fits a small phone without scrolling sideways, and what it needs
// can be reached.
func TestSmallPhone(t *testing.T) {
	p := openShell(t, "/")
	run(t, p.Page, chromedp.EmulateViewport(320, 568))
	fits := func(screen string, reachable ...string) {
		t.Helper()
		p.wantFits(screen)
		p.wantReachable(screen, reachable...)
	}
	p.attach()
	fits("home", hostButton, codeField, "[data-key]", "[popovertarget=appMenu]")
	p.push(guest4821)
	fits("joining", "#cancel")
	p.push(ended("joinFailed", event{"reason": "invalid"}))
	fits("home with a failure", hostButton, codeField)
	p.push(hostSession, codeIs("4821"), ownFile("o1", "a.txt", 5), event{"type": "server", "state": "disconnected"})
	fits("waiting", leaveButton, "#copyLink", "#copyCode", phoneAdd)
	p.push(connectedTo("Um nome de dispositivo com quarenta letra", true))
	fits("transfer", leaveButton, "#trays [role=tab]", phoneAdd)
	p.push(linkState("reconnecting"))
	fits("reconnecting", leaveButton, phoneAdd)
	p.push(offer("r1", "b.txt", 5), received("r1", "receiving"))
	p.pass(250)
	p.click(leaveButton)
	fits("leave question", "#stay", "#leaveNow", leaveSheet+" [title=Fechar]")
	p.click("#stay")
	p.push(ended("lost", nil))
	fits("ended", leaveButton, goHome, receivedTray+" footer [popovertarget=addMenu]")
	p.push(guest4821, ended("updateNeeded", nil))
	fits("update", "#updateNow", updateSheet+" [title=Fechar]")
}

// wantWhole wants the text of an element to be on the screen, with nothing cut off.
func (p *feedPage) wantWhole(screen, selector string) {
	p.t.Helper()
	problem := enginetest.Eval[string](p.t, p.Page, fmt.Sprintf(`(() => {
		const element = document.querySelector(%q);
		if (!element?.checkVisibility({visibilityProperty: true}) || !element.textContent.trim()) return "shows nothing";
		const text = document.createRange();
		text.selectNodeContents(element);
		const {left, right, top, bottom} = text.getBoundingClientRect();
		for (let each = element; each !== document.body; each = each.parentElement) {
			const {overflowX, overflowY} = getComputedStyle(each);
			const box = each.getBoundingClientRect();
			if (overflowX !== "visible" && (left < box.left - 1 || right > box.right + 1)) return "is cut";
			if (overflowY === "hidden" && (top < box.top - 1 || bottom > box.bottom + 1)) return "is cut";
		}
		return left < 0 || right > innerWidth ? "leaves the window" : "";
	})()`, selector))
	if problem != "" {
		p.t.Errorf("%s: %s %s", screen, selector, problem)
	}
}

// Covers "Window sizes and enlarged text" for text at 200 percent, and that no
// information is left out for it.
func TestNothingIsLostWithEnlargedText(t *testing.T) {
	const name = "Notebook da Ana Beatriz da contabilidade"
	p := openShell(t, "/")
	p.do(`document.documentElement.style.fontSize = "200%"`)
	p.attach()
	p.push(guest4821, connectedTo(name, true))
	var events []event
	for i := range 248 {
		id := fmt.Sprint("r", i)
		events = append(events, offer(id, fmt.Sprintf("Fotos/%d.jpg", i), 10))
		if i < 97 {
			events = append(events, received(id, "done"))
		}
	}
	p.push(events...)
	for _, size := range [][2]int64{{380, 800}, {320, 568}} {
		run(t, p.Page, chromedp.EmulateViewport(size[0], size[1]))
		p.do("")
		at := fmt.Sprintf("%d by %d", size[0], size[1])
		p.wantText(peer, name)
		p.wantWhole(at, peer)
		p.wantText("[data-part=lan]", text.LabelLAN)
		p.wantWhole(at, "[data-part=lan] > span")
		p.wantText("#receivedTab [data-part=tabState]", "97 de 248 prontos")
		p.wantWhole(at, "#receivedTab [data-part=tabState]")
		for _, tab := range []string{"#ownTab", "#receivedTab"} {
			p.wantWhole(at, tab+" span")
			// Where the browser knows the language, it breaks the name between syllables.
			if !p.is(fmt.Sprintf(`getComputedStyle(document.querySelector("%s span")).hyphens === "auto" && document.documentElement.lang === "pt-BR"`, tab)) {
				t.Errorf("%s: the name of %s is not hyphenated", at, tab)
			}
		}
		p.wantNoSidewaysScroll(at)
	}
}

// Covers "Window sizes and enlarged text" for the controls at 200 percent.
func TestEnlargedText(t *testing.T) {
	p := openShell(t, "/")
	p.resize(380)
	p.do(`document.documentElement.style.fontSize = "200%"`)
	p.attach()
	p.wantNoSidewaysScroll("home")
	p.wantReachable("home", hostButton, codeField, "[data-key]", "[popovertarget=appMenu]")
	p.push(hostSession, codeIs("4821"), ownFile("o1", "a.txt", 5))
	p.wantNoSidewaysScroll("waiting")
	p.wantReachable("waiting", leaveButton, "#copyLink")
	p.push(connectedTo("Galaxy de Ana", true), offer("r1", "b.txt", 5))
	p.picture("transferEnlarged-light-380")
	p.wantNoSidewaysScroll("transfer")
	p.wantReachable("transfer", leaveButton, "#trays [role=tab]")
	// The list shows at least a whole row, on a small phone too.
	for _, size := range [][2]int64{{380, 800}, {320, 568}} {
		run(t, p.Page, chromedp.EmulateViewport(size[0], size[1]))
		p.do("")
		list := enginetest.Eval[[]int](t, p.Page, `[document.querySelector("`+receivedTray+` [data-part=scroller]").clientHeight, document.querySelector("`+receivedTray+` li").offsetHeight]`)
		if list[0] < list[1] {
			t.Errorf("%d by %d: a list of %d pixels has no room for a row of %d", size[0], size[1], list[0], list[1])
		}
		p.wantReachable("transfer", receivedTray+" li [data-action=download]", receivedTray+" [data-part=downloadAll]", leaveButton)
	}
}
