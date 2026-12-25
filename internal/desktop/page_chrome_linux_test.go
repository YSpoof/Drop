package desktop

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"

	"drop/internal/web"
)

// windowPage is the page in the window of the app, seen over the port of the
// browser. It acts as the user does.
type windowPage struct {
	*testing.T
	ws     *websocket.Conn
	id     string // of the target
	port   string
	lastID atomic.Int64

	mu       sync.Mutex
	answers  map[int64]chan map[string]any
	requests []string // the addresses that the page asked for
}

// openedWindow waits for the window of the app and connects to its page.
func (wa *wholeApp) openedWindow() *windowPage {
	wa.Helper()
	p := &windowPage{T: wa.T, answers: map[int64]chan map[string]any{}}
	var address string
	eventually(wa.T, "the window shows the page", func() bool {
		files, _ := filepath.Glob(filepath.Join(wa.options.DataDir, "browser", "*", "DevToolsActivePort"))
		if len(files) != 1 {
			return false
		}
		content, _ := os.ReadFile(files[0])
		p.port, _, _ = strings.Cut(string(content), "\n")
		var pages []struct {
			ID     string `json:"id"`
			Type   string `json:"type"`
			URL    string `json:"url"`
			Socket string `json:"webSocketDebuggerUrl"`
		}
		resp, err := http.Get("http://127.0.0.1:" + p.port + "/json/list")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		if json.UnmarshalRead(resp.Body, &pages) != nil {
			return false
		}
		for _, page := range pages {
			if page.Type == "page" && strings.HasPrefix(page.URL, "http://127.0.0.1:") {
				p.id, address = page.ID, page.Socket
			}
		}
		return address != ""
	})
	ctx, cancel := context.WithTimeout(wa.Context(), feedLimit)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, address, nil)
	if err != nil {
		wa.Fatal(err)
	}
	ws.SetReadLimit(-1)
	p.ws = ws
	read := make(chan struct{})
	go func() {
		defer close(read)
		p.read()
	}()
	wa.Cleanup(func() {
		ws.CloseNow()
		<-read
	})
	return p
}

func (p *windowPage) read() {
	for {
		_, data, err := p.ws.Read(context.Background())
		if err != nil {
			return
		}
		var message struct {
			ID     int64          `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
			Result map[string]any `json:"result"`
		}
		if json.Unmarshal(data, &message) != nil {
			continue
		}
		p.mu.Lock()
		switch message.Method {
		case "Network.requestWillBeSent":
			request, _ := message.Params["request"].(map[string]any)
			address, _ := request["url"].(string)
			p.requests = append(p.requests, address)
		case "Network.webSocketCreated":
			address, _ := message.Params["url"].(string)
			p.requests = append(p.requests, address)
		}
		if answer := p.answers[message.ID]; answer != nil {
			delete(p.answers, message.ID)
			answer <- message.Result
		}
		p.mu.Unlock()
	}
}

func (p *windowPage) call(method string, params map[string]any) map[string]any {
	p.Helper()
	id, answer := p.lastID.Add(1), make(chan map[string]any, 1)
	p.mu.Lock()
	p.answers[id] = answer
	p.mu.Unlock()
	data, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		p.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(p.Context(), feedLimit)
	defer cancel()
	if err := p.ws.Write(ctx, websocket.MessageText, data); err != nil {
		p.Fatal(err)
	}
	return receive(p.T, method, answer)
}

// eval returns the value of an expression in the page, also of a promise.
func (p *windowPage) eval(expression string) any {
	p.Helper()
	result := p.call("Runtime.evaluate", map[string]any{"expression": expression, "awaitPromise": true, "returnByValue": true})
	if problem := result["exceptionDetails"]; problem != nil {
		p.Fatalf("%s: %v", expression, problem)
	}
	value, _ := result["result"].(map[string]any)
	return value["value"]
}

func (p *windowPage) until(condition string) {
	p.Helper()
	eventually(p.T, condition, func() bool { return p.eval("Boolean("+condition+")") == true })
}

// reload loads the page again, with its requests and what its policy refuses.
func (p *windowPage) reload() {
	p.Helper()
	p.call("Network.enable", nil)
	p.call("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": `globalThis.violations = [];
		addEventListener("securitypolicyviolation", ({effectiveDirective, blockedURI}) => violations.push(effectiveDirective + " " + blockedURI));`})
	p.call("Page.enable", nil)
	p.call("Page.reload", nil)
	p.until("globalThis.violations && document.documentElement?.dataset.drop === 'started'")
	p.call("Page.disable", nil) // It takes part in the question before closing.
}

func (p *windowPage) closeWindow() {
	p.Helper()
	resp, err := http.Get("http://127.0.0.1:" + p.port + "/json/close/" + p.id)
	if err != nil {
		p.Fatal(err)
	}
	resp.Body.Close()
}

// The real page in the real window: "Host on the desktop", "Content policy",
// "Two files and a folder", "Closing the window ends the app", and "Second start"
// of "Values that the page stores".
func TestPageInTheWindow(t *testing.T) {
	peer := startFeedIn(t, t.TempDir(), t.TempDir(), withSignaling(t))
	wa := newWholeApp(t, peer)
	wa.withWindow()
	wa.start()
	page := wa.openedWindow()
	page.until(`document.querySelector("#setupSheet")?.open`) // the first run
	page.eval(`document.getElementById("setupSheet").close()`)
	eventually(t, "the first run is stored", func() bool { return wa.stored().Desktop.PageValues["setupDone"] == "true" })
	page.reload()
	page.until(`document.querySelector("#host:enabled")`)
	if page.eval(`document.querySelector("dialog[open]") === null`) != true {
		t.Error("the first run is there again after a reload")
	}

	public := peer.cfg.server.Origin()
	page.eval(`addEventListener("drop:session", ({detail}) => { globalThis.shareLink = detail.ShareLink; }); document.getElementById("host").click()`)
	page.until("globalThis.shareLink")
	page.until(`document.querySelector("#waiting img").naturalWidth > 0`)
	code := page.eval(`document.querySelector("[data-part=code]").textContent`).(string)
	if got := page.eval("shareLink"); got != public+"/?c="+code {
		t.Errorf("the share link is %v, want that of %s", got, public)
	}
	// internal/web reads the QR code of its handler with a decoder.
	want := httptest.NewRecorder()
	web.New(web.Config{Origin: func(*http.Request) string { return public }}).
		ServeHTTP(want, httptest.NewRequest(http.MethodGet, "/qr?c="+code, nil))
	if got := page.eval(`fetch(document.querySelector("#waiting img").src).then((answer) => answer.text())`); got != want.Body.String() {
		t.Errorf("the QR code does not lead to %s", public)
	}

	dir := t.TempDir()
	var paths []any
	for _, name := range []string{"primeiro.txt", "a+b %20 ç.txt", "fotos/a.jpg"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		top, _, _ := strings.Cut(name, "/")
		paths = append(paths, filepath.Join(dir, top))
	}
	for _, kind := range []string{"dragEnter", "dragOver", "drop"} {
		page.call("Input.dispatchDragEvent", map[string]any{"type": kind, "x": 100, "y": 200, "data": map[string]any{
			"items": []any{}, "files": paths, "dragOperationsMask": 1,
		}})
	}
	for _, name := range []string{"primeiro.txt", "a+b %20 ç.txt", "fotos"} {
		page.until(`Array.from(document.querySelectorAll("#ownTray li [data-part=name]"), (name) => name.textContent).includes("` + name + `")`)
	}
	page.until(`document.getElementById("watchedFolders").innerText.includes("Acompanhando")`)

	if got := page.eval("violations.join()"); got != "" {
		t.Errorf("the policy refused %v", got)
	}
	local := page.eval("location.host")
	page.mu.Lock()
	requests := page.requests
	page.mu.Unlock()
	if len(requests) < 10 {
		t.Errorf("only %d requests were seen", len(requests))
	}
	for _, address := range requests {
		if u, err := url.Parse(address); err != nil || u.Host != local && u.Scheme != "data" {
			t.Errorf("the page requested %s", address)
		}
	}

	page.closeWindow()
	wa.ends(0, "")
	wa.isFree()

	missing := filepath.Join(dir, "x.txt") // "Missing path"
	wa.start(missing)
	page = wa.openedWindow()
	page.until(`document.getElementById("toasts")?.textContent.includes("` + missing + `")`)
	page.until(`document.querySelector("#host:enabled")`)
	if page.eval(`document.querySelector("dialog[open]") === null`) != true {
		t.Error("the first run is there again at the second start")
	}
	page.closeWindow()
	wa.ends(0, "")
	wa.isFree()
	if len(wa.opened) != 0 {
		t.Error("the default browser was opened")
	}
}
