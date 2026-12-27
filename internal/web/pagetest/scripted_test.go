package pagetest

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"

	"drop/internal/text"
	"drop/internal/web"
	"drop/internal/web/assets"
	"drop/internal/web/enginetest"
)

// event is an event of the feed. A field without a value is left out.
type event map[string]any

// command is a command that the interface sent, with the type of the browser
// event in which it was sent.
type command struct {
	Type   string   `json:"type"`
	IDs    []string `json:"ids"`
	During string   `json:"during"`
}

// message is a short message that the interface asked to show.
type message struct {
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Label string `json:"label"`
}

// feedPage is the transfer screen with a feed that the test plays. Time stands
// still for the interface until pass is called.
type feedPage struct {
	*enginetest.Page
	t *testing.T
}

// openFeed opens the page of the app with testdata/scripted/feed.js as its
// entry.
func openFeed(t *testing.T) *feedPage {
	t.Helper()
	ui := strings.TrimSuffix(assets.Static.URL("ui/web.js"), "web.js")
	mux := http.NewServeMux()
	mux.Handle("/", web.New(web.Config{Entry: "/scripted/feed.js?ui=" + ui}))
	mux.Handle("/scripted/", http.StripPrefix("/scripted/", http.FileServer(http.Dir("testdata/scripted"))))
	mux.HandleFunc("/scripted/clock.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "../uitest/testdata/clock.js")
	})
	mux.HandleFunc("/scripted/texts.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(text.TrayTextsJSON()))
	})
	p := &feedPage{open(t, mux), t}
	p.Wait(t, started)
	return p
}

const started = `document.documentElement.dataset.drop === "started"`

// widths are those of a phone and of a computer. The height is 800.
var widths = []int64{380, 1280}

// atEachWidth runs a scenario on a new page in windows of both sizes.
func (p *feedPage) atEachWidth(t *testing.T, scenario string, run func(p *feedPage, wide bool)) {
	for _, width := range widths {
		t.Run(scenario+"/"+strconv.FormatInt(width, 10), func(t *testing.T) {
			p := &feedPage{p.Page, t}
			p.resize(width)
			p.start()
			run(p, width >= 900)
		})
	}
}

// start loads the page again and opens a session with empty trays.
func (p *feedPage) start() {
	p.t.Helper()
	p.Reload(p.t)
	p.Wait(p.t, started)
	p.push(event{"type": "reset"}, event{"type": "resetEnd"}, guestSession, linkState("connected"))
}

func (p *feedPage) resize(width int64) {
	p.t.Helper()
	run(p.t, p.Page, chromedp.EmulateViewport(width, 800))
}

// push plays events and waits until the page shows them.
func (p *feedPage) push(events ...event) {
	p.t.Helper()
	list, err := json.Marshal(events)
	if err != nil {
		p.t.Fatal(err)
	}
	p.do(fmt.Sprintf("feed.push(%s)", list))
}

// do runs a statement and waits until the page shows its effect.
func (p *feedPage) do(statement string) {
	p.t.Helper()
	enginetest.Eval[any](p.t, p.Page, "(async () => { "+statement+"; await feed.drawn(); })()")
}

// pass lets time go by for the interface.
func (p *feedPage) pass(millis int) {
	p.t.Helper()
	p.do(fmt.Sprintf("feed.pass(%d)", millis))
}

// middle returns the middle of the first element for the selector, which it
// scrolls into view. Nothing may cover it.
func (p *feedPage) middle(selector string) (x, y float64) {
	p.t.Helper()
	at := enginetest.Eval[[]float64](p.t, p.Page, fmt.Sprintf(`(() => {
		const element = document.querySelector(%q);
		element?.scrollIntoView({block: "nearest"});
		const {x, y, width, height} = element?.getBoundingClientRect() ?? {};
		const middle = [x + width / 2, y + height / 2];
		return element?.contains(document.elementFromPoint(...middle)) ? middle : [];
	})()`, selector))
	if len(at) != 2 {
		p.t.Fatalf("%s cannot be clicked", selector)
	}
	return at[0], at[1]
}

// click presses the mouse on the first element for the selector.
func (p *feedPage) click(selector string) {
	p.t.Helper()
	x, y := p.middle(selector)
	run(p.t, p.Page, chromedp.MouseClickXY(x, y))
	p.do("")
}

// doubleClick clicks twice at the same place. The page shows the effect of the
// first click before the second one.
func (p *feedPage) doubleClick(selector string) {
	p.t.Helper()
	p.doubleClickAt(p.middle(selector))
}

func (p *feedPage) doubleClickAt(x, y float64) {
	p.t.Helper()
	for n := range 2 {
		run(p.t, p.Page, chromedp.MouseClickXY(x, y, chromedp.ClickCount(n+1)))
		p.do("")
	}
}

// pressAndRelease does something while the mouse is held down on an element.
func (p *feedPage) pressAndRelease(selector string, between func()) {
	p.t.Helper()
	x, y := p.middle(selector)
	mouse := func(kind input.DispatchMouseEventType) {
		_, err := chromedp.Call(p.Context(), input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type: kind, X: x, Y: y, Button: input.MouseButtonLeft, ClickCount: 1,
		})
		if err != nil {
			p.t.Fatal(err)
		}
	}
	mouse(input.DispatchMouseEventTypeMousePressed)
	between()
	mouse(input.DispatchMouseEventTypeMouseReleased)
	p.do("")
}

// press types keys, such as those of the package kb.
func (p *feedPage) press(keys string) {
	p.t.Helper()
	run(p.t, p.Page, chromedp.KeyEvent(keys))
	p.do("")
}

// text returns the visible text of the first element for the selector, with
// single spaces, and "" when it is not visible.
func (p *feedPage) text(selector string) string {
	p.t.Helper()
	return enginetest.Eval[string](p.t, p.Page, fmt.Sprintf(`(() => {
		const element = document.querySelector(%q);
		return element?.checkVisibility({visibilityProperty: true}) ? element.innerText.replace(/\s+/g, " ").trim() : "";
	})()`, selector))
}

func (p *feedPage) wantText(selector, want string) {
	p.t.Helper()
	if got := p.text(selector); got != want {
		p.t.Errorf("%s shows %q, want %q", selector, got, want)
	}
}

func (p *feedPage) wantVisible(selector string, want bool) {
	p.t.Helper()
	if got := p.is(fmt.Sprintf(`!!document.querySelector(%q)?.checkVisibility({visibilityProperty: true})`, selector)); got != want {
		p.t.Errorf("%s visible: %v, want %v", selector, got, want)
	}
}

// is tells whether a condition holds in the page.
func (p *feedPage) is(condition string) bool {
	p.t.Helper()
	return enginetest.Eval[bool](p.t, p.Page, condition)
}

// names returns the names of the rows in a tray.
func (p *feedPage) names(tray string) []string {
	p.t.Helper()
	return enginetest.Eval[[]string](p.t, p.Page, fmt.Sprintf(
		`Array.from(document.querySelectorAll("[data-tray=%s] [data-part=name]"), (name) => name.textContent)`, tray))
}

func (p *feedPage) wantNames(tray string, want ...string) {
	p.t.Helper()
	if got := p.names(tray); !slices.Equal(got, want) {
		p.t.Errorf("rows of %s: %q, want %q", tray, got, want)
	}
}

// actions returns the names of the visible buttons of a row, as a screen reader
// reads them.
func (p *feedPage) actions(row string) []string {
	p.t.Helper()
	return enginetest.Eval[[]string](p.t, p.Page, fmt.Sprintf(
		`Array.from(document.querySelectorAll(%q), (button) => button.textContent.trim())`,
		row+" [data-action]:not([hidden], [data-action=open], [data-action=expand])"))
}

func (p *feedPage) wantActions(row string, want ...string) {
	p.t.Helper()
	if got := p.actions(row); !slices.Equal(got, want) {
		p.t.Errorf("actions of %s: %q, want %q", row, got, want)
	}
}

// commands returns the commands since the last call.
func (p *feedPage) commands() []command {
	p.t.Helper()
	return enginetest.Eval[[]command](p.t, p.Page, "feed.takeCommands()")
}

// wantCommand wants exactly one command since the last call.
func (p *feedPage) wantCommand(kind string, ids ...string) {
	p.t.Helper()
	got := p.commands()
	if len(got) != 1 || got[0].Type != kind || !slices.Equal(got[0].IDs, ids) {
		p.t.Errorf("commands %.300v, want one %s of %.300v", got, kind, ids)
	}
}

func (p *feedPage) wantNoCommand() {
	p.t.Helper()
	if got := p.commands(); len(got) != 0 {
		p.t.Errorf("commands %.300v, want none", got)
	}
}

// messages returns the short messages since the last call.
func (p *feedPage) messages() []message {
	p.t.Helper()
	return enginetest.Eval[[]message](p.t, p.Page, "feed.takeMessages()")
}

// row is the selector of the n-th row of a tray, from 1.
func row(tray string, n int) string {
	return fmt.Sprintf("[data-tray=%s] li:nth-child(%d)", tray, n)
}

// Events of the feed.

var (
	guestSession = event{"type": "sessionStarted", "role": "guest", "code": "4821"}
	sessionLost  = event{"type": "sessionEnded", "outcome": "lost"}
)

func linkState(state string) event { return event{"type": "linkState", "state": state} }

func ownFile(id, name string, size int64) event {
	return event{"type": "ownItem", "id": id, "addedId": "added-" + id, "kind": "file", "name": name, "size": size}
}

func ownText(id, body string) event {
	return event{"type": "ownItem", "id": id, "addedId": "added-" + id, "kind": "text", "text": body}
}

func ownState(id, state string) event {
	return event{"type": "ownState", "id": id, "addedId": "added-" + id, "state": state}
}

func offer(id, name string, size int64) event {
	return event{"type": "offerReceived", "id": id, "kind": "file", "name": name, "size": size, "held": 0}
}

func offerText(id, body string) []event {
	return []event{{"type": "offerReceived", "id": id, "kind": "text", "text": body}, received(id, "done")}
}

func received(id, state string) event {
	return event{"type": "receivedState", "id": id, "state": state}
}

func withdrawn(id string) event { return event{"type": "offerRemoved", "id": id} }

func progress(id string, own bool, bytes, size int64) event {
	return event{"type": "progress", "id": id, "own": own, "bytes": bytes, "size": size}
}

// browserInfo is what the browser engine says about itself. Without a limit it has
// a service worker.
func browserInfo(fileLimit int64) event {
	about := event{"type": "browserInfo", "missing": []string{}}
	if fileLimit > 0 {
		about["fileLimit"] = fileLimit
	}
	return about
}

// again is the state of a finished file that the other device still offers.
func again(id string) event {
	return event{"type": "receivedState", "id": id, "state": "done", "again": true}
}

func copies(state string, ids ...string) event {
	return event{"type": "copyState", "ids": ids, "state": state}
}

// because adds the reason of a failure.
func because(state event, reason string) event {
	state["reason"] = reason
	return state
}
