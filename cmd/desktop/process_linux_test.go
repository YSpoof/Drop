package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"drop/internal/desktop/instance"
	"drop/internal/desktop/window"
	"drop/internal/signaling"
	"drop/internal/text"
)

// patience bounds every wait for something that must happen. The computer can be
// busy.
const patience = time.Minute

func eventually(t *testing.T, what string, isIt func() bool) {
	t.Helper()
	if !within(patience, isIt) {
		t.Fatalf("not within %v: %s", patience, what)
	}
}

func within(limit time.Duration, isIt func() bool) bool {
	for deadline := time.Now().Add(limit); !isIt(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			return false
		}
	}
	return true
}

// computer is what the app finds in these tests: a home folder and a PATH of its
// own, with an xdg-open and a zenity that only write down what they get. Nothing
// of the user is reached.
type computer struct {
	*testing.T
	home string
	bin  string
	env  []string
	tabs int // the addresses that the test has read
}

func newComputer(t *testing.T) *computer {
	t.Helper()
	// Short, because the browser and the app put sockets below it.
	home, err := os.MkdirTemp(os.Getenv("GOTMPDIR"), "p")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The last processes may still write when they are killed.
		eventually(t, "the home folder is removed", func() bool { return os.RemoveAll(home) == nil })
	})
	c := &computer{T: t, home: home, bin: filepath.Join(home, "bin")}
	if err := os.Mkdir(c.bin, 0o700); err != nil {
		t.Fatal(err)
	}
	c.env = []string{
		appVariable + "=1", "PATH=" + c.bin, "HOME=" + home, "TMPDIR=" + home,
		"XDG_DATA_HOME=" + filepath.Join(home, "data"), "XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		// Over the bus the browser would leave the limits of the test.
		"DBUS_SESSION_BUS_ADDRESS=disabled:",
		"DROP_WS_URL=ws://127.0.0.1:1/ws",
	}
	c.program("xdg-open", `printf '%s\n' "$1" >> '`+c.path("opened")+`'`)
	c.program("zenity", `printf '%s\n' "$*" >> '`+c.path("messages")+`'`)
	return c
}

// withBrowser installs the real browser, without a display. It also gets a port,
// over which the test acts as the user of the window. It skips the test unless
// DROP_DESKTOP_TESTS=1 is set.
func withBrowser(t *testing.T) *computer {
	t.Helper()
	if os.Getenv("DROP_DESKTOP_TESTS") != "1" {
		t.Skip("DROP_DESKTOP_TESTS=1 is not set")
	}
	browsers := window.Find()
	if len(browsers) == 0 {
		t.Fatal("no Chrome, Chromium or Edge is installed")
	}
	c := newComputer(t)
	c.program(filepath.Base(browsers[0].Path),
		"PATH=/usr/bin:/bin\nexport PATH\nexec '"+browsers[0].Path+`' --headless --remote-debugging-port=0 "$@"`)
	return c
}

// withSignaling gives the app a signaling server that it can reach.
func (c *computer) withSignaling() {
	c.Helper()
	handler := signaling.NewServer(signaling.NewHub(signaling.HubConfig{}), signaling.ServerOptions{})
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.Run(ctx)
	}()
	server := httptest.NewServer(handler)
	c.Cleanup(func() {
		stop()
		server.Close()
		<-done
	})
	c.env = append(c.env, "DROP_WS_URL=ws"+strings.TrimPrefix(server.URL, "http"))
}

func (c *computer) path(name string) string { return filepath.Join(c.home, name) }

func (c *computer) dataDir() string { return c.path("data/Drop") }

func (c *computer) program(name, script string) {
	c.Helper()
	if err := os.WriteFile(filepath.Join(c.bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		c.Fatal(err)
	}
}

// file creates a file to send, in the folder in which the app starts.
func (c *computer) file(name string) {
	c.Helper()
	if err := os.WriteFile(c.path(name), []byte(name), 0o600); err != nil {
		c.Fatal(err)
	}
}

// process is a running app.
type process struct {
	*exec.Cmd
	t      *testing.T
	stderr bytes.Buffer // valid once exited is closed
	exited chan struct{}
}

func (c *computer) start(args ...string) *process {
	c.Helper()
	p := &process{Cmd: exec.Command(os.Args[0], args...), t: c.T, exited: make(chan struct{})}
	p.Env, p.Dir, p.Stderr = c.env, c.home, &p.stderr
	if err := p.Start(); err != nil {
		c.Fatal(err)
	}
	go func() {
		_ = p.Wait() // the state has the exit code
		close(p.exited)
	}()
	c.Cleanup(func() {
		_ = p.Process.Kill() // it has ended, unless the test failed
		<-p.exited
	})
	return p
}

func (p *process) signal(signal syscall.Signal) {
	p.t.Helper()
	if err := p.Process.Signal(signal); err != nil {
		p.t.Fatal(err)
	}
}

// ends waits for the exit code and what the user reads about it.
func (p *process) ends(code int, sentence string) {
	p.t.Helper()
	select {
	case <-p.exited:
	case <-time.After(patience):
		p.t.Fatal("the app does not end")
	}
	if got := p.ProcessState.ExitCode(); got != code {
		p.t.Errorf("code = %d, want %d", got, code)
	}
	if sentence != "" {
		sentence += "\n"
	}
	if got := p.stderr.String(); got != sentence {
		p.t.Errorf("stderr = %q, want %q", got, sentence)
	}
}

// lines returns the lines that a program of the test has written.
func (c *computer) lines(name string) []string {
	content, _ := os.ReadFile(c.path(name)) // missing before the first line
	lines := strings.Split(string(content), "\n")
	return lines[:len(lines)-1] // the last one is empty or not whole yet
}

// wantNothingLeft checks that the app has ended in order: no process has its
// browser profile, and nothing holds the lock.
func (c *computer) wantNothingLeft() {
	c.Helper()
	if left := c.browserProcesses(); len(left) != 0 {
		c.Errorf("processes are left: %q", left)
	}
	free, err := instance.Start(c.Context(), c.dataDir(), nil)
	if err != nil {
		c.Fatal(err)
	}
	free.Release()
	log, err := os.ReadFile(filepath.Join(c.dataDir(), "desktop.log"))
	if err != nil || !bytes.Contains(log, []byte("msg=end")) || bytes.Contains(log, []byte("took too long")) {
		c.Errorf("log = %s, %v", log, err)
	}
	if inWindow := len(c.lines("opened")) == 0; inWindow != bytes.Contains(log, []byte("msg=browser path=")) {
		c.Errorf("the log does not tell which browser showed the page: %s", log)
	}
}

// browserProcesses returns the arguments of the processes with the profile of
// the app.
func (c *computer) browserProcesses() (found []string) {
	c.Helper()
	files, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		c.Fatal(err)
	}
	for _, file := range files {
		// A process can end while the test looks.
		if line, _ := os.ReadFile(file); bytes.Contains(line, []byte(filepath.Join(c.dataDir(), "browser"))) {
			found = append(found, strings.ReplaceAll(string(line), "\x00", " "))
		}
	}
	return found
}

// event is a message of the feed, or an answer of the browser.
type event map[string]any

// socket is a WebSocket with messages in JSON.
type socket struct {
	t *testing.T
	*websocket.Conn
}

func dial(t *testing.T, address string, header http.Header) socket {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, address, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(-1)
	t.Cleanup(func() { ws.CloseNow() })
	return socket{t, ws}
}

// until reads messages up to one for which isIt reports true.
func (s socket) until(what string, isIt func(event) bool) event {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), patience)
	defer cancel()
	for {
		_, data, err := s.Read(ctx)
		if err != nil {
			s.t.Fatalf("no %s: %v", what, err)
		}
		var e event
		if err := json.Unmarshal(data, &e); err != nil {
			s.t.Fatal(err)
		}
		if isIt(e) {
			return e
		}
	}
}

func (s socket) untilType(kind string) {
	s.t.Helper()
	s.until(kind, func(e event) bool { return e["type"] == kind })
}

func (s socket) untilItem(name string) {
	s.t.Helper()
	s.until(name, func(e event) bool { return e["type"] == "ownItem" && e["name"] == name })
}

// tab opens the next address that the default browser gets, and connects to the
// feed as the page does.
func (c *computer) tab() socket {
	c.Helper()
	c.tabs++
	eventually(c.T, "the default browser is opened", func() bool { return len(c.lines("opened")) >= c.tabs })
	address := c.lines("opened")[c.tabs-1]
	req, err := http.NewRequestWithContext(c.Context(), http.MethodGet, address, nil)
	if err != nil {
		c.Fatal(err)
	}
	resp, err := http.DefaultTransport.RoundTrip(req) // follows no redirect
	if err != nil {
		c.Fatal(err)
	}
	resp.Body.Close()
	if len(resp.Cookies()) != 1 {
		c.Fatalf("status %d without a cookie", resp.StatusCode)
	}
	cookie, origin := resp.Cookies()[0], "http://"+req.URL.Host
	return dial(c.T, "ws://"+req.URL.Host+"/feed", http.Header{
		"Origin": {origin}, "Cookie": {cookie.Name + "=" + cookie.Value},
	})
}

// page is the page in the window of the app, as the browser lists it.
type page struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	URL    string `json:"url"`
	Socket string `json:"webSocketDebuggerUrl"`
}

// devTools asks the browser over its port. It reports false while the browser
// does not answer.
func (c *computer) devTools(path string, result any) bool {
	files, _ := filepath.Glob(filepath.Join(c.dataDir(), "browser", "*", "DevToolsActivePort"))
	if len(files) != 1 {
		return false
	}
	content, _ := os.ReadFile(files[0])
	port, _, _ := strings.Cut(string(content), "\n")
	req, err := http.NewRequestWithContext(c.Context(), http.MethodGet, "http://127.0.0.1:"+port+path, nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK && (result == nil || json.UnmarshalRead(resp.Body, result) == nil)
}

func (c *computer) pages() []page {
	var all []page
	c.devTools("/json/list", &all)
	return slices.DeleteFunc(all, func(p page) bool { return p.Type != "page" })
}

// window waits until the window shows the page of the app.
func (c *computer) window() page {
	c.Helper()
	var pages []page
	eventually(c.T, "the window shows the page", func() bool {
		pages = c.pages()
		return len(pages) == 1 && strings.HasPrefix(pages[0].URL, "http://127.0.0.1:")
	})
	return pages[0]
}

// call sends a command to the page and returns its result.
func (s socket) call(method string, params event) event {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), patience)
	defer cancel()
	data, err := json.Marshal(event{"id": 1, "method": method, "params": params})
	if err != nil {
		s.t.Fatal(err)
	}
	if err := s.Write(ctx, websocket.MessageText, data); err != nil {
		s.t.Fatal(err)
	}
	answer := s.until("answer to "+method, func(e event) bool { return e["id"] == 1.0 })
	result, ok := answer["result"].(map[string]any)
	if !ok {
		s.t.Fatalf("%s: %v", method, answer)
	}
	return result
}

// untilShown waits until the page has a text in the list of the items to send.
func (s socket) untilShown(text string) {
	s.t.Helper()
	s.untilTrue(`document.getElementById("ownTray")?.textContent.includes("` + text + `")`)
}

// untilTrue waits until a condition holds in the page.
func (s socket) untilTrue(condition string) {
	s.t.Helper()
	eventually(s.t, condition, func() bool {
		result := s.call("Runtime.evaluate", event{"expression": condition})
		return result["result"].(map[string]any)["value"] == true
	})
}

func TestSignalsEndTheApp(t *testing.T) {
	for _, signal := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(signal.String(), func(t *testing.T) {
			c := newComputer(t)
			app := c.start()
			tab := c.tab()
			tab.untilType("resetEnd")
			app.signal(signal)
			tab.untilType("quitting")
			app.ends(0, "")
			c.wantNothingLeft()
		})
	}
}

// Requirement "One running app", with the page in the default browser.
func TestSecondStartHandsOverAFile(t *testing.T) {
	c := newComputer(t)
	c.file("foto.jpg")
	app := c.start()
	first := c.tab()
	first.untilType("resetEnd")
	c.start("foto.jpg").ends(0, "")
	second := c.tab()
	second.untilItem("foto.jpg")
	first.untilType("detached")
	app.signal(syscall.SIGTERM)
	app.ends(0, "")
	c.wantNothingLeft()
}

func TestStartAfterTheAppWasKilled(t *testing.T) {
	c := newComputer(t)
	killed := c.start()
	c.tab().untilType("resetEnd")
	killed.signal(syscall.SIGKILL)
	<-killed.exited
	app := c.start()
	c.tab().untilType("resetEnd")
	app.signal(syscall.SIGTERM)
	app.ends(0, "")
	c.wantNothingLeft()
}

// Requirements "Fatal errors" and "No way to show a page".
func TestFatalErrorsOfTheProcess(t *testing.T) {
	for name, tt := range map[string]struct {
		change   func(*computer)
		sentence string
	}{
		"Wrong server address": {
			func(c *computer) { c.env = append(c.env, "DROP_WS_URL=ftp://x") }, text.ErrServerURL("ftp://x"),
		},
		"No browser at all": {func(c *computer) { c.program("xdg-open", "exit 3") }, text.ErrNoBrowser},
	} {
		t.Run(name, func(t *testing.T) {
			c := newComputer(t)
			tt.change(c)
			c.start().ends(1, tt.sentence)
			if messages := c.lines("messages"); len(messages) != 1 || !strings.Contains(messages[0], tt.sentence) {
				t.Errorf("messages = %q", messages)
			}
		})
	}
}

// A signal closes the message of a fatal error too.
func TestSignalDuringTheMessage(t *testing.T) {
	c := newComputer(t)
	c.env = append(c.env, "DROP_WS_URL=ftp://x")
	c.program("zenity", `echo $$ > '`+c.path("box")+`'; exec /usr/bin/sleep 600`)
	app := c.start()
	eventually(t, "the message is open", func() bool { return len(c.lines("box")) == 1 })
	box, err := strconv.Atoi(c.lines("box")[0])
	if err != nil {
		t.Fatal(err)
	}
	app.signal(syscall.SIGTERM)
	app.ends(1, text.ErrServerURL("ftp://x"))
	eventually(t, "the message is closed", func() bool { return syscall.Kill(box, 0) == syscall.ESRCH })
}

func TestSignalEndsTheAppWithItsWindow(t *testing.T) {
	c := withBrowser(t)
	app := c.start()
	c.window()
	app.signal(syscall.SIGTERM)
	app.ends(0, "")
	c.wantNothingLeft()
}

func TestClosedWindowEndsTheApp(t *testing.T) {
	c := withBrowser(t)
	app := c.start()
	if !c.devTools("/json/close/"+c.window().ID, nil) {
		t.Fatal("the window does not close")
	}
	app.ends(0, "")
	c.wantNothingLeft()
}

// Requirement "Drop ends first".
func TestWindowOfAKilledApp(t *testing.T) {
	c := withBrowser(t)
	killed := c.start()
	c.window()
	if len(c.browserProcesses()) == 0 {
		t.Fatal("the test does not see the processes of the browser")
	}
	killed.signal(syscall.SIGKILL)
	if !within(5*time.Second, func() bool { return len(c.browserProcesses()) == 0 }) {
		t.Errorf("5 seconds later: %q", c.browserProcesses())
	}
	app := c.start()
	c.window()
	app.signal(syscall.SIGTERM)
	app.ends(0, "")
	c.wantNothingLeft()
}

// Requirement "One running app" and the paths of dropped files, with a window.
func TestFilesReachTheWindow(t *testing.T) {
	c := withBrowser(t)
	for _, name := range []string{"primeiro.txt", "segundo.txt", "solto.txt"} {
		c.file(name)
	}
	c.withSignaling()
	app := c.start("primeiro.txt")
	shown := c.window()
	page := dial(t, shown.Socket, nil)
	page.untilShown("primeiro.txt")

	c.start("segundo.txt").ends(0, "")
	page.untilShown("segundo.txt")

	// The page takes a drop only where it shows the items to send.
	page.untilTrue(`document.querySelector("#host:enabled") !== null`)
	page.call("Runtime.evaluate", event{"expression": `document.querySelector("dialog[open]")?.close(); document.getElementById("host").click()`})
	page.untilTrue(`document.getElementById("waiting").checkVisibility()`)

	for _, kind := range []string{"dragEnter", "dragOver", "drop"} {
		page.call("Input.dispatchDragEvent", event{"type": kind, "x": 100, "y": 100, "data": event{
			"items": []any{}, "files": []string{c.path("solto.txt")}, "dragOperationsMask": 1,
		}})
	}
	page.untilShown("solto.txt")

	if pages := c.pages(); len(pages) != 1 || pages[0] != shown {
		t.Errorf("windows = %+v, want %+v", pages, shown)
	}
	if opened := c.lines("opened"); len(opened) != 0 {
		t.Errorf("the default browser got %q", opened)
	}
	app.signal(syscall.SIGTERM)
	app.ends(0, "")
	c.wantNothingLeft()
}
