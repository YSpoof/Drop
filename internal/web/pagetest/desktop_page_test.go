package pagetest

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/coder/websocket"

	"drop/internal/web"
	"drop/internal/web/assets"
	"drop/internal/web/enginetest"
)

const (
	publicSite = "https://drop.lzart.com.br"
	ownName    = "[data-part=ownName]"
	// A text that nobody named stands for the end of what the app sent before.
	syncName = "sync"
)

// desktopPage is the page of the desktop app, with its own entry, in front of a
// stand-in for the app at the other end of the WebSocket.
type desktopPage struct {
	*feedPage
	origin  string
	browser *enginetest.Browser
	app     *desktopApp
	asked   func() []string // the addresses that the page requested
}

type desktopApp struct {
	away        atomic.Bool // refuses the page
	connections chan *websocket.Conn
	ws          *websocket.Conn // the one in use
	commands    chan event
	synced      int
}

func (a *desktopApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if a.away.Load() {
		http.Error(w, "away", http.StatusServiceUnavailable)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	// The page leaves an app that says nothing for a second, which a test can take.
	if ws.Write(r.Context(), websocket.MessageText, []byte(`{"type":"reset"}`)) != nil {
		return
	}
	a.connections <- ws
	for {
		_, data, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		var command event
		if json.Unmarshal(data, &command) == nil {
			a.commands <- command
		}
	}
}

// openDesktop opens the page with the policy of the local server of the app. The
// script prepare runs before those of each document.
func openDesktop(t *testing.T, prepare string) *desktopPage {
	t.Helper()
	server := enginetest.NewServer(t)
	host := strings.TrimPrefix(server.URL, "http://")
	app := &desktopApp{connections: make(chan *websocket.Conn, 100), commands: make(chan event, 1000)}
	site := web.New(web.Config{
		Entry:  assets.Static.URL("ui/desktop.js"),
		Origin: func(*http.Request) string { return publicSite },
	})
	server.Handle("GET /feed", app)
	server.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; "+
			"img-src 'self' data:; connect-src 'self' ws://"+host+"; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		site.ServeHTTP(w, r)
	}))
	browser := enginetest.NewProfile(t).Start(t)
	page := browser.Open(t, "about:blank")
	_, err := chromedp.Call(page.Context(), cdppage.AddScriptToEvaluateOnNewDocument, cdppage.AddScriptToEvaluateOnNewDocumentParams{
		Source: `globalThis.violations = [];
			addEventListener("securitypolicyviolation", ({effectiveDirective}) => violations.push(effectiveDirective));
			addEventListener("drop:counts", ({detail}) => { globalThis.unfinished = detail.Unfinished; });
			globalThis.feed = {async drawn() {
				for (let frame = 0; frame < 4; frame++) {
					const {promise, resolve} = Promise.withResolvers();
					requestAnimationFrame(resolve);
					await promise;
				}
			}};` + prepare,
	})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var requests []string
	err = chromedp.Listen(page.Context(), func(ev any) {
		mu.Lock()
		defer mu.Unlock()
		switch ev := ev.(type) {
		case *network.EventRequestWillBeSent:
			requests = append(requests, ev.Request.URL)
		case *network.EventWebSocketCreated:
			requests = append(requests, ev.URL)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	d := &desktopPage{
		feedPage: &feedPage{page, t}, origin: server.URL, browser: browser, app: app,
		asked: func() []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(requests)
		},
	}
	d.resize(1024)
	return d
}

// in returns the same page for a scenario of its own.
func (d *desktopPage) in(t *testing.T) *desktopPage {
	other := *d
	other.feedPage = &feedPage{d.Page, t}
	return &other
}

// load opens the page again, and connects it with the app.
func (d *desktopPage) load() {
	d.t.Helper()
	d.navigate()
	d.connect()
}

func (d *desktopPage) navigate() {
	d.t.Helper()
	// The browser would ask before it leaves transfers.
	enginetest.Eval[any](d.t, d.Page, `dispatchEvent(new CustomEvent("drop:counts", {detail: {ToSend: 0, ToSendTexts: 0, Unfinished: 0, Unsaved: 0}}))`)
	run(d.t, d.Page, chromedp.Navigate(d.origin+"/"))
}

func (d *desktopPage) connect() {
	d.t.Helper()
	select {
	case d.app.ws = <-d.app.connections:
	case <-time.After(time.Minute):
		d.t.Fatal("the page did not connect")
	}
	for len(d.app.commands) > 0 {
		<-d.app.commands
	}
}

// say sends events to the page, without waiting for it.
func (d *desktopPage) say(events ...event) {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(d.t.Context(), time.Minute)
	defer cancel()
	for _, e := range events {
		data, err := json.Marshal(e)
		if err != nil {
			d.t.Fatal(err)
		}
		if err := d.app.ws.Write(ctx, websocket.MessageText, data); err != nil {
			d.t.Fatal(err)
		}
	}
}

// tell sends events and waits until the page shows them.
func (d *desktopPage) tell(events ...event) {
	d.t.Helper()
	d.say(events...)
	d.app.synced++
	name := syncName + strings.Repeat("a", d.app.synced%30+1)
	d.say(storedSettings(name, false))
	d.waitFor(`document.querySelector("` + ownName + `").textContent === "` + name + `"`)
	d.do("")
}

func (d *desktopPage) waitFor(condition string) {
	d.t.Helper()
	d.Wait(d.t, condition)
}

// linuxInfo is what the app says about itself in its own window. More fields
// replace these, and one that is nil is left out.
func linuxInfo(more event) event {
	info := event{
		"type": "desktopInfo", "platform": "linux", "window": "app", "version": "build-1", "computerName": "notebook-ana",
		"siteOrigin": publicSite, "downloadDir": "/home/ana/Downloads", "downloadDirSet": false, "downloadDirOk": true,
		"menuEntry": false,
	}
	for name, value := range more {
		if value == nil {
			delete(info, name)
		} else {
			info[name] = value
		}
	}
	return info
}

var usedBefore = event{"setupDone": "true"}

// snapshot is the state on attaching. more comes before its end.
func snapshot(info, values event, more ...event) []event {
	return slices.Concat([]event{
		{"type": "reset"}, info, {"type": "pageValues", "values": values},
		{"type": "stats", "uploadFiles": 0, "uploadBytes": 0, "downloadFiles": 0, "downloadBytes": 0},
		storedSettings("", false),
	}, more, []event{{"type": "resetEnd"}})
}

// attach plays the state on attaching for a user who has used the app before.
func (d *desktopPage) attach(info event, more ...event) {
	d.t.Helper()
	d.attachWith(info, usedBefore, more...)
}

func (d *desktopPage) attachWith(info, values event, more ...event) {
	d.t.Helper()
	d.say(snapshot(info, values, more...)...)
	d.waitFor(started)
	d.waitFor(`document.querySelector("#host:enabled")`)
	d.do("")
}

// loadWith is load and attach, with the events of a session that has a link.
func (d *desktopPage) loadConnected(info event, more ...event) {
	d.t.Helper()
	d.load()
	d.attach(info)
	d.tell(append([]event{guest4821, connectedTo("Galaxy de Ana", false)}, more...)...)
	d.wantScreen("transfer")
}

// wantSent wants the next command of the page.
func (d *desktopPage) wantSent(want event) {
	d.t.Helper()
	if got := d.sent(); !reflect.DeepEqual(got, want) {
		d.t.Errorf("command %v, want %v", got, want)
	}
}

func (d *desktopPage) sent() event {
	d.t.Helper()
	select {
	case command := <-d.app.commands:
		return command
	case <-time.After(time.Minute):
		d.t.Fatal("no command from the page")
		return nil
	}
}

// wantNothingSent sends a command of its own, before which no other may come.
func (d *desktopPage) wantNothingSent() {
	d.t.Helper()
	enginetest.Eval[any](d.t, d.Page, `dispatchEvent(new CustomEvent("drop:desktopCommand", {detail: {Type: "openDownloads", Id: "", On: false}}))`)
	d.wantSent(event{"type": "openDownloads"})
}

// waitToast waits for a message that says this.
func (d *desktopPage) waitToast(kind, text string) {
	d.t.Helper()
	quoted, err := json.Marshal(text)
	if err != nil {
		d.t.Fatal(err)
	}
	d.waitFor(`Array.from(document.querySelectorAll("#toasts [data-kind=` + kind + `] p"), (toast) => toast.textContent).includes(` + string(quoted) + `)`)
}

// wantOwnRequests wants that the page asked nobody but the local server, and that
// nothing was against its policy.
func (d *desktopPage) wantOwnRequests() {
	d.t.Helper()
	asked := d.asked()
	if len(asked) < 10 {
		d.t.Errorf("only %d requests were seen", len(asked))
	}
	own, err := url.Parse(d.origin)
	if err != nil {
		d.t.Fatal(err)
	}
	for _, address := range asked {
		if u, err := url.Parse(address); err != nil || u.Scheme != "data" && u.Host != own.Host {
			d.t.Errorf("the page requested %s", address)
		}
	}
	if got := enginetest.Eval[[]string](d.t, d.Page, "violations"); len(got) > 0 {
		d.t.Errorf("violations of the policy: %q", got)
	}
}
