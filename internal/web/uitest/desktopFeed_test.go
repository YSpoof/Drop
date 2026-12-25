package uitest

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/coder/websocket"

	"drop/internal/web/enginetest"
)

func TestDesktopFeed(t *testing.T) {
	unit(t, "desktopFeed_test.js")
}

// appWait limits each wait for the page.
const appWait = time.Minute

const emptyState = `{"type":"reset"} {"type":"resetEnd"}`

// desktopApp stands in for the app at the other end of the WebSocket.
type desktopApp struct {
	t           *testing.T
	browser     *enginetest.Browser
	page        *enginetest.Page
	away        atomic.Bool // refuses the page
	connections chan *appConnection
}

type appConnection struct {
	t        *testing.T
	ws       *websocket.Conn
	commands chan string
}

// openDesktop opens a page that has the feed, store and host as desk and the
// events of the feed in events.
func openDesktop(t *testing.T) *desktopApp {
	t.Helper()
	app := &desktopApp{t: t, connections: make(chan *appConnection, 100)}
	server := enginetest.NewServer(t)
	server.Handle(uiPath, http.StripPrefix(uiPath, http.FileServer(http.Dir("../assets/ui"))))
	server.Handle("/feed", app)
	app.browser = enginetest.NewProfile(t).Start(t)
	app.page = app.browser.Open(t, server.URL+enginetest.AssetPath+"harness/blank.html")
	app.load()
	return app
}

func (a *desktopApp) load() {
	a.t.Helper()
	enginetest.Eval[any](a.t, a.page, `import("../ui/desktopFeed.js").then(({createDesktopFeed}) => {
		globalThis.desk = createDesktopFeed();
		globalThis.events = [];
		desk.feed.subscribe((event) => events.push(event));
		addEventListener("dragover", (event) => event.preventDefault());
		addEventListener("drop", (event) => {
			event.preventDefault();
			desk.feed.addDropped(event.dataTransfer);
		});
		addEventListener("paste", (event) => desk.feed.addDropped(event.clipboardData));
	})`)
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
	c := &appConnection{t: a.t, ws: ws, commands: make(chan string, 1000)}
	a.connections <- c
	for {
		_, data, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		c.commands <- string(data)
	}
}

func (a *desktopApp) connection() *appConnection {
	a.t.Helper()
	select {
	case c := <-a.connections:
		return c
	case <-time.After(appWait):
		a.t.Fatal("the page did not connect")
		return nil
	}
}

// say sends JSON objects with white space between them.
func (c *appConnection) say(messages string) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), appWait)
	defer cancel()
	for message := range strings.FieldsSeq(messages) {
		if err := c.ws.Write(ctx, websocket.MessageText, []byte(message)); err != nil {
			c.t.Fatal(err)
		}
	}
}

// command returns the next command of the page.
func (c *appConnection) command() string {
	c.t.Helper()
	select {
	case command := <-c.commands:
		return command
	case <-time.After(appWait):
		c.t.Fatal("no command from the page")
		return ""
	}
}

func (c *appConnection) wantCommand(want string) {
	c.t.Helper()
	if got := c.command(); got != want {
		c.t.Errorf("command %s, want %s", got, want)
	}
}

// wantDropped returns the number of the next batch, which has count objects.
func (c *appConnection) wantDropped(count int) int {
	c.t.Helper()
	var got struct {
		Type  string `json:"type"`
		Batch int    `json:"batch"`
		Count int    `json:"count"`
	}
	if err := json.Unmarshal([]byte(c.command()), &got); err != nil {
		c.t.Fatal(err)
	}
	if got.Type != "dropped" || got.Count != count {
		c.t.Fatalf("command %+v, want dropped with %d objects", got, count)
	}
	return got.Batch
}

func (c *appConnection) answerBatch(batch int, refused string) {
	c.t.Helper()
	c.say(`{"type":"dropResult","batch":` + strconv.Itoa(batch) + `,"refused":` + refused + `}`)
}

// takeEvents waits until the feed has sent an event of this type, and returns
// and forgets all events.
func (a *desktopApp) takeEvents(until string) []map[string]any {
	a.t.Helper()
	a.page.Wait(a.t, `events.some(({type}) => type === "`+until+`")`)
	return enginetest.Eval[[]map[string]any](a.t, a.page, `events.splice(0)`)
}

type example struct {
	Name        string         `json:"name"`
	BrowserOnly bool           `json:"browserOnly"`
	JSON        map[string]any `json:"json"`
}

func (e example) text(t *testing.T) string {
	t.Helper()
	data, err := json.Marshal(e.JSON)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// feedExamples returns the examples that concern the desktop app.
func feedExamples(t *testing.T) (events, commands []example) {
	t.Helper()
	for _, path := range []string{"../enginetest/testdata/feed.json", "../../desktop/testdata/feed.json"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var file struct{ Events, Commands []example }
		if err := json.Unmarshal(data, &file, json.MatchCaseInsensitiveNames(true)); err != nil {
			t.Fatal(err)
		}
		events = append(events, file.Events...)
		commands = append(commands, file.Commands...)
	}
	browserOnly := func(e example) bool { return e.BrowserOnly }
	return slices.DeleteFunc(events, browserOnly), slices.DeleteFunc(commands, browserOnly)
}

func TestDesktopFeedMessages(t *testing.T) {
	app := openDesktop(t)
	c := app.connection()
	c.say(emptyState)
	app.takeEvents("resetEnd")
	events, commands := feedExamples(t)
	if len(events) < 40 || len(commands) < 25 {
		t.Fatalf("only %d events and %d commands", len(events), len(commands))
	}

	send := func(e example) {
		ctx, cancel := context.WithTimeout(context.Background(), appWait)
		defer cancel()
		if err := c.ws.Write(ctx, websocket.MessageText, []byte(e.text(t))); err != nil {
			t.Fatal(err)
		}
	}
	// An event that is always passed on tells that the one before it was handled.
	const mark = `{"type":"mark"}`
	var final []example
	for _, e := range events {
		t.Run(e.Name, func(t *testing.T) {
			want := []map[string]any{e.JSON, {"type": "mark"}}
			switch e.JSON["type"] {
			case "detached", "quitting":
				final = append(final, e)
				return
			case "reset", "resetEnd":
				return // They come as a pair, below.
			case "dropResult":
				want[0]["names"] = slices.Repeat([]any{""}, len(e.JSON["refused"].([]any)))
			case "pageValues", "stats", "reminder":
				want = want[1:]
			}
			send(e)
			c.say(mark)
			if got := app.takeEvents("mark"); !reflect.DeepEqual(got, want) {
				t.Errorf("events %v, want %v", got, want)
			}
		})
	}
	got := enginetest.Eval[string](t, app.page, `JSON.stringify([desk.store.values().sentFiles,
		desk.store.values().sentBytes, desk.store.donationDue(), desk.host.defaultName()])`)
	if want := `[3,3000,true,"PC-ANA"]`; got != want {
		t.Errorf("store and host have %s, want %s", got, want)
	}
	c.say(emptyState)
	if got := app.takeEvents("resetEnd"); len(got) != 2 || got[0]["type"] != "reset" {
		t.Errorf("events %v, want reset and resetEnd", got)
	}

	for _, e := range commands {
		t.Run(e.Name, func(t *testing.T) {
			enginetest.Eval[any](t, app.page, `desk.feed.send(`+e.text(t)+`)`)
			var got map[string]any
			if err := json.Unmarshal([]byte(c.command()), &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, e.JSON) {
				t.Errorf("command %v, want %v", got, e.JSON)
			}
		})
	}

	if len(final) != 2 {
		t.Fatalf("%d final events, want 2", len(final))
	}
	for _, e := range final {
		t.Run(e.Name, func(t *testing.T) {
			app.page.Reload(t)
			app.load()
			c = app.connection()
			send(e)
			if got := app.takeEvents(e.JSON["type"].(string)); !reflect.DeepEqual(got, []map[string]any{e.JSON}) {
				t.Errorf("events %v, want %v", got, e.JSON)
			}
		})
	}
}

func TestDesktopFeedLostConnectionToTheApp(t *testing.T) {
	app := openDesktop(t)
	c := app.connection()
	c.say(emptyState)
	app.takeEvents("resetEnd")

	closed := time.Now()
	c.ws.CloseNow()
	c = app.connection()
	if after := time.Since(closed); after < 900*time.Millisecond {
		t.Errorf("connected again after %v, want 1 second", after)
	}
	c.say(emptyState)
	app.takeEvents("resetEnd")
	enginetest.Eval[any](t, app.page, `desk.feed.send({type: "host"})`)
	c.wantCommand(`{"type":"host"}`)

	app.away.Store(true)
	c.ws.CloseNow()
	if got := app.takeEvents("connectionLost"); len(got) != 1 {
		t.Errorf("events %v, want connectionLost", got)
	}
	app.away.Store(false)
	c = app.connection()
	c.say(emptyState)
	if got := app.takeEvents("resetEnd"); len(got) != 2 {
		t.Errorf("events %v, want the state", got)
	}
	// The refused attempts.
	for _, problem := range app.browser.Problems() {
		if !strings.Contains(problem, "/feed") {
			t.Error(problem)
		}
	}
}

func TestDesktopFeedValuesThatThePageStores(t *testing.T) {
	app := openDesktop(t)
	c := app.connection()
	c.say(`{"type":"reset"} {"type":"desktopInfo","window":"app"} {"type":"pageValues","values":{}} {"type":"resetEnd"}`)
	app.takeEvents("resetEnd")
	const state = `JSON.stringify([desk.store.firstRunDue(), desk.store.values().notify])`
	if got := enginetest.Eval[string](t, app.page, state); got != "[true,true]" {
		t.Errorf("at the first start: %s", got)
	}
	enginetest.Eval[any](t, app.page, `desk.store.save({setupDone: true, notify: false, developer: false})`)
	stored := map[string]string{}
	for range 2 {
		var command struct{ Type, Key, Value string }
		if err := json.Unmarshal([]byte(c.command()), &command, json.MatchCaseInsensitiveNames(true)); err != nil {
			t.Fatal(err)
		}
		if command.Type != "setPageValue" {
			t.Errorf("command %+v, want setPageValue", command)
		}
		stored[command.Key] = command.Value
	}

	// The next start.
	app.page.Reload(t)
	app.load()
	c = app.connection()
	values, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	c.say(`{"type":"reset"} {"type":"desktopInfo","window":"app"} {"type":"pageValues","values":` + string(values) +
		`} {"type":"resetEnd"}`)
	app.takeEvents("resetEnd")
	if got := enginetest.Eval[string](t, app.page, state); got != "[false,false]" {
		t.Errorf("at the second start: %s", got)
	}

	// The app has no room for one more key.
	enginetest.Eval[any](t, app.page, `desk.store.save({developer: true})`)
	c.wantCommand(`{"type":"setPageValue","key":"developer","value":"true"}`)
	c.say(`{"type":"commandFailed","command":"setPageValue","reason":"invalid"}`)
	if got := app.takeEvents("commandFailed"); len(got) != 1 || got[0]["command"] != "setPageValue" {
		t.Errorf("events %v, want the refusal", got)
	}
	// Like in a browser that stores nothing, the value holds for this page only.
	const developer = `desk.store.values().developer`
	if !enginetest.Eval[bool](t, app.page, developer) {
		t.Error("the page forgot the refused value at once")
	}
	c.ws.CloseNow()
	c = app.connection()
	c.say(`{"type":"reset"} {"type":"pageValues","values":` + string(values) + `} {"type":"resetEnd"}`)
	app.takeEvents("resetEnd")
	if enginetest.Eval[bool](t, app.page, developer) {
		t.Error("the refused value is there after the app has sent its values")
	}
}

// readPaths does what the app does for a batch: it asks the browser for the path
// of each object.
func (a *desktopApp) readPaths(batch int) []string {
	a.t.Helper()
	ctx, cancel := context.WithTimeout(a.page.Context(), appWait)
	defer cancel()
	list, err := chromedp.Call(ctx, runtime.Evaluate,
		runtime.EvaluateParams{Expression: "dropBatches.get(" + strconv.Itoa(batch) + ")"})
	if err != nil {
		a.t.Fatal(err)
	}
	own := true
	properties, err := chromedp.Call(ctx, runtime.GetProperties,
		runtime.GetPropertiesParams{ObjectID: list.Result.ObjectID, OwnProperties: &own})
	if err != nil {
		a.t.Fatal(err)
	}
	var paths []string
	for _, property := range properties.Result {
		if _, err := strconv.Atoi(property.Name); err != nil {
			continue // length
		}
		info, err := chromedp.Call(ctx, dom.GetFileInfo, dom.GetFileInfoParams{ObjectID: property.Value.ObjectID})
		if err != nil {
			a.t.Fatal(err)
		}
		paths = append(paths, info.Path)
	}
	return paths
}

func (a *desktopApp) wantRefused(names ...any) {
	a.t.Helper()
	got := a.takeEvents("dropResult")
	names = append([]any{}, names...) // not nil
	if len(got) != 1 || !reflect.DeepEqual(got[0]["names"], names) {
		a.t.Errorf("events %v, want a dropResult that names %q", got, names)
	}
	if left := enginetest.Eval[int](a.t, a.page, "dropBatches.size"); left != 0 {
		a.t.Errorf("%d batches left", left)
	}
}

func TestDesktopFeedObjects(t *testing.T) {
	app := openDesktop(t)
	c := app.connection()
	c.say(emptyState)
	app.takeEvents("resetEnd")

	t.Run("Two files and a folder", func(t *testing.T) {
		dir := t.TempDir()
		paths := []string{filepath.Join(dir, "a b.txt"), filepath.Join(dir, "ç.txt"), filepath.Join(dir, "fotos")}
		for _, path := range []string{paths[0], paths[1], filepath.Join(paths[2], "a.jpg")} {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		data := &input.DragData{Items: []*input.DragDataItem{}, Files: paths, DragOperationsMask: 1}
		for _, kind := range []input.DispatchDragEventType{
			input.DispatchDragEventTypeDragEnter,
			input.DispatchDragEventTypeDragOver,
			input.DispatchDragEventTypeDrop,
		} {
			_, err := chromedp.Call(app.page.Context(), input.DispatchDragEvent,
				input.DispatchDragEventParams{Type: kind, X: 10, Y: 10, Data: data})
			if err != nil {
				t.Fatal(err)
			}
		}
		batch := c.wantDropped(3)
		if got := app.readPaths(batch); !slices.Equal(got, paths) {
			t.Errorf("paths %q, want %q", got, paths)
		}
		c.answerBatch(batch, "[]")
		app.wantRefused()
	})

	t.Run("File from an archive program", func(t *testing.T) {
		// No script can make an object with a path, so the app only says that the
		// first one had one.
		enginetest.Eval[any](t, app.page, `(() => {
			const dataTransfer = new DataTransfer();
			for (const name of ["a.txt", "b.txt"]) dataTransfer.items.add(new File(["x"], name));
			dispatchEvent(new DragEvent("drop", {dataTransfer, cancelable: true}));
		})()`)
		batch := c.wantDropped(2)
		if got := app.readPaths(batch); !slices.Equal(got, []string{"", ""}) {
			t.Errorf("paths %q, want none", got)
		}
		c.answerBatch(batch, "[1]")
		app.wantRefused("b.txt")
	})

	t.Run("Screenshot in the clipboard", func(t *testing.T) {
		for _, name := range []string{"clipboard-read", "clipboard-write"} {
			_, err := chromedp.CallBrowser(app.page.Context(), browser.SetPermission, browser.SetPermissionParams{
				Permission: &browser.PermissionDescriptor{Name: name}, Setting: browser.PermissionSettingGranted,
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		enginetest.Eval[any](t, app.page, `(async () => {
			const blob = await new OffscreenCanvas(2, 2).getContext("2d").canvas.convertToBlob();
			await navigator.clipboard.write([new ClipboardItem({"image/png": blob})]);
		})()`)
		for _, params := range []input.DispatchKeyEventParams{
			{Type: input.DispatchKeyEventTypeKeyDown, Commands: []string{"Paste"}},
			{Type: input.DispatchKeyEventTypeKeyUp},
		} {
			params.Modifiers, params.Key, params.Code, params.WindowsVirtualKeyCode = 2, "v", "KeyV", 86
			if _, err := chromedp.Call(app.page.Context(), input.DispatchKeyEvent, params); err != nil {
				t.Fatal(err)
			}
		}
		batch := c.wantDropped(1)
		if got := app.readPaths(batch); !slices.Equal(got, []string{""}) {
			t.Errorf("paths %q, want none", got)
		}
		c.answerBatch(batch, "[0]")
		app.wantRefused("image.png")
	})

	t.Run("Picture read from the clipboard", func(t *testing.T) {
		enginetest.Eval[any](t, app.page, `desk.feed.addFiles([new File(["x"], "image.png", {type: "image/png"})])`)
		batch := c.wantDropped(1)
		if got := app.readPaths(batch); !slices.Equal(got, []string{""}) {
			t.Errorf("paths %q, want none", got)
		}
		c.answerBatch(batch, "[0]")
		app.wantRefused("image.png")
	})
}
