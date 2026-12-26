package enginetest

import (
	"bufio"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Firefox is a running headless Firefox with one tab, driven through Marionette,
// its own automation protocol: Firefox does not speak the one of Chrome. It
// does not fail a test for the problems of its pages by itself, as Browser does:
// Problems returns them.
type Firefox struct {
	// Timeout limits each load and evaluation.
	Timeout time.Duration
	// Downloads is the folder that receives the downloads.
	Downloads string
	// Log is the file with the output of the process.
	Log     string
	conn    net.Conn
	reader  *bufio.Reader
	command int
	close   func()
}

// StartFirefox starts the Firefox binary with a fresh profile, to whose
// preferences the lines of prefs are added. At the end of the test the browser is
// closed and the profile removed.
func StartFirefox(t testing.TB, binary string, prefs ...string) *Firefox {
	t.Helper()
	skipWithoutWeb(t)
	// Below $GOTMPDIR when it is set. Removed after the cleanup below has ended
	// the process.
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile")
	// Firefox writes outside its profile too, so it gets a home of its own.
	home := filepath.Join(dir, "home")
	downloads := filepath.Join(dir, "downloads")
	tmp := filepath.Join(dir, "tmp")
	for _, sub := range []string{profile, home, downloads, tmp} {
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	user := fmt.Sprintf(`user_pref("marionette.port", %d);
user_pref("browser.download.folderList", 2);
user_pref("browser.download.dir", %q);
`, port, downloads) + strings.Join(prefs, "\n")
	if err := os.WriteFile(filepath.Join(profile, "user.js"), []byte(user), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(dir, "firefox.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	cmd := exec.Command(binary, "--headless", "--marionette", "--no-remote", "--profile", profile)
	cmd.Env = append(os.Environ(), "HOME="+home, "TMPDIR="+tmp,
		"DBUS_SESSION_BUS_ADDRESS=disabled:", "MOZ_CRASHREPORTER_DISABLE=1",
		// For the scripts of privileged.
		"MOZ_REMOTE_ALLOW_SYSTEM_ACCESS=1")
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatalf("start firefox: %v", err)
	}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		_ = cmd.Wait() // a killed or crashed browser shows in the commands
	}()

	f := &Firefox{Timeout: defaultTimeout, Downloads: downloads, Log: log.Name()}
	f.close = sync.OnceFunc(func() {
		if f.conn != nil {
			if _, err := f.call("Marionette:Quit", struct{}{}, closeTimeout); err != nil {
				t.Errorf("close firefox: %v", err)
			}
			f.conn.Close()
		}
		select {
		case <-exited:
		case <-time.After(closeTimeout):
			t.Errorf("firefox did not end within %v: killed", closeTimeout)
			_ = cmd.Process.Kill()
			<-exited
		}
	})
	t.Cleanup(f.Close)

	if err := f.connect(port, exited); err != nil {
		// Nothing to quit, so do not wait for it to end by itself.
		_ = cmd.Process.Kill()
		f.conn = nil
		output, _ := os.ReadFile(log.Name())
		t.Fatalf("start firefox: %v\n%s", err, output)
	}
	return f
}

// Open loads url in the tab and waits for its load event.
func (f *Firefox) Open(t testing.TB, url string) {
	t.Helper()
	err := f.setTimeout("pageLoad", f.Timeout)
	if err == nil {
		_, err = f.call("WebDriver:Navigate", map[string]string{"url": url}, f.Timeout)
	}
	if err != nil {
		t.Fatalf("open %s: %v", url, err)
	}
}

// Close shuts Firefox down and waits until its process has ended.
func (f *Firefox) Close() { f.close() }

// Wait waits until the JavaScript expression condition is truthy.
func (f *Firefox) Wait(t testing.TB, condition string) {
	t.Helper()
	EvalFirefox[any](t, f, `(async () => {
		while (!(`+condition+`)) {
			const pause = Promise.withResolvers();
			setTimeout(pause.resolve, 50);
			await pause.promise;
		}
	})()`)
}

// Click clicks the middle of the first element for the CSS selector. Unlike a
// click that a script makes, the page takes it as one of the user. It fails when
// another element lies there.
func (f *Firefox) Click(t testing.TB, selector string) {
	t.Helper()
	element := f.find(t, selector)
	if _, err := f.call("WebDriver:ElementClick", map[string]string{"id": element}, f.Timeout); err != nil {
		t.Fatalf("click %s: %v", selector, err)
	}
}

// SendKeys types text into the first element for the CSS selector. For a file
// input, text is the path of the file to choose, without a dialog.
func (f *Firefox) SendKeys(t testing.TB, selector, text string) {
	t.Helper()
	params := map[string]string{"id": f.find(t, selector), "text": text}
	if _, err := f.call("WebDriver:ElementSendKeys", params, f.Timeout); err != nil {
		t.Fatalf("type into %s: %v", selector, err)
	}
}

// find returns the reference of the first element for the CSS selector.
func (f *Firefox) find(t testing.TB, selector string) string {
	t.Helper()
	result, err := f.call("WebDriver:FindElement",
		map[string]string{"using": "css selector", "value": selector}, f.Timeout)
	var answer struct {
		Value map[string]string `json:"value"`
	}
	if err == nil {
		err = json.Unmarshal(result, &answer)
	}
	if err != nil {
		t.Fatalf("find %s: %v", selector, err)
	}
	// The name that WebDriver gives to a reference of an element.
	return answer.Value["element-6066-11e4-a52e-4f735466cecf"]
}

// SetWindowSize sets the outer size of the window, also below the least width
// that Firefox gives its windows.
func (f *Firefox) SetWindowSize(t testing.TB, width, height int) {
	t.Helper()
	f.privileged(t, `document.documentElement.style.minWidth = "0";`)
	size := map[string]int{"width": width, "height": height}
	if _, err := f.call("WebDriver:SetWindowRect", size, f.Timeout); err != nil {
		t.Fatalf("set the window to %dx%d: %v", width, height, err)
	}
}

// The script of Problems.
const problemsScript = `const [origin] = arguments;
return Services.console.getMessageArray()
	.filter((message) => message instanceof Ci.nsIScriptError && message.sourceName.startsWith(origin))
	.map((message) => (message.flags & Ci.nsIScriptError.warningFlag ? "warning: " : "error: ") +
		message.errorMessage + " (" + message.sourceName + ":" + message.lineNumber + ")");`

// Problems returns the errors and warnings that the console of the browser holds
// since the start for sources whose address begins with origin: uncaught errors,
// rejections and violations of a policy among them. What a page writes with
// console methods is not there.
func (f *Firefox) Problems(t testing.TB, origin string) []string {
	t.Helper()
	var problems []string
	if err := json.Unmarshal(f.privileged(t, problemsScript, origin), &problems); err != nil {
		t.Fatalf("read the console: %v", err)
	}
	return problems
}

// privileged runs the body of a function with the rights of the browser itself,
// and returns what it returns as JSON.
func (f *Firefox) privileged(t testing.TB, script string, args ...string) jsontext.Value {
	t.Helper()
	setContext := func(context string) {
		t.Helper()
		if _, err := f.call("Marionette:SetContext", map[string]string{"value": context}, f.Timeout); err != nil {
			t.Fatalf("set the context %s: %v", context, err)
		}
	}
	setContext("chrome")
	defer setContext("content")
	result, err := f.call("WebDriver:ExecuteScript",
		map[string]any{"script": script, "args": args}, f.Timeout)
	var answer struct {
		Value jsontext.Value `json:"value"`
	}
	if err == nil {
		err = json.Unmarshal(result, &answer)
	}
	if err != nil {
		t.Fatalf("run a script of the browser: %v", err)
	}
	return answer.Value
}

// The value travels as JSON text, which keeps Marionette's own conversion of
// objects out of it. The eval is that of Marionette's sandbox, because the
// Content-Security-Policy of the app refuses the one of the page. Each
// evaluation has a new sandbox, so globalThis names the window of the page: what
// an expression puts there is kept for the next ones.
const evalScript = `const [expression, done] = arguments;
Promise.resolve().then(() => ((globalThis) => eval(expression))(window)).then(
	(value) => done({value: JSON.stringify(value) ?? "null"}),
	(error) => done({error: String(error) + "\n" + (error?.stack ?? "")}),
);`

// EvalFirefox is Eval for Firefox: it evaluates expression in the page, waits
// for it if it is a promise, and decodes the value into a T. A thrown error or a
// rejection fails the test. Use EvalFirefox[any] when the value may be
// undefined.
func EvalFirefox[T any](t testing.TB, f *Firefox, expression string) T {
	t.Helper()
	var value T
	if err := f.eval(expression, &value); err != nil {
		t.Fatalf("evaluate %s: %v", expression, err)
	}
	return value
}

// Try is EvalFirefox, but it returns the error instead of failing the test, for
// a page that another one may replace while it is asked.
func (f *Firefox) Try(expression string, into any) error { return f.eval(expression, into) }

func (f *Firefox) eval(expression string, into any) error {
	if err := f.setTimeout("script", f.Timeout); err != nil {
		return err
	}
	result, err := f.call("WebDriver:ExecuteAsyncScript",
		map[string]any{"script": evalScript, "args": []string{expression}}, f.Timeout)
	if err != nil {
		return err
	}
	var answer struct {
		Value struct {
			Value string `json:"value"`
			Error string `json:"error"`
		} `json:"value"`
	}
	if err := json.Unmarshal(result, &answer); err != nil {
		return err
	}
	if answer.Value.Error != "" {
		return errors.New(answer.Value.Error)
	}
	// Names match as in Eval, whatever their case.
	return json.Unmarshal([]byte(answer.Value.Value), into, json.MatchCaseInsensitiveNames(true))
}

// connect waits until Marionette listens on port and opens a session.
func (f *Firefox) connect(port int, exited <-chan struct{}) error {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.Now().Add(defaultTimeout)
	for {
		conn, err := net.DialTimeout("tcp", address, time.Second)
		if err == nil {
			f.conn, f.reader = conn, bufio.NewReader(conn)
			break
		}
		if time.Now().After(deadline) {
			return err
		}
		select {
		case <-exited:
			return errors.New("firefox ended before it listened")
		case <-time.After(100 * time.Millisecond):
		}
	}
	if err := f.conn.SetDeadline(deadline); err != nil {
		return err
	}
	if _, err := f.receive(); err != nil { // the greeting
		return err
	}
	_, err := f.call("WebDriver:NewSession", struct{}{}, defaultTimeout)
	return err
}

// setTimeout sets one of the limits that Marionette keeps itself.
func (f *Firefox) setTimeout(kind string, limit time.Duration) error {
	_, err := f.call("WebDriver:SetTimeouts", map[string]int64{kind: limit.Milliseconds()}, closeTimeout)
	return err
}

// call sends one command and returns its result. Commands run one at a time.
func (f *Firefox) call(name string, params any, timeout time.Duration) (jsontext.Value, error) {
	f.command++
	message, err := json.Marshal([]any{0, f.command, name, params})
	if err != nil {
		return nil, err
	}
	// Longer than the limit of Marionette, so that its error arrives.
	if err := f.conn.SetDeadline(time.Now().Add(timeout + 10*time.Second)); err != nil {
		return nil, err
	}
	if _, err := fmt.Fprintf(f.conn, "%d:%s", len(message), message); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	body, err := f.receive()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	var answer []jsontext.Value // 1, id, error, result
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(answer) != 4 || string(answer[1]) != strconv.Itoa(f.command) {
		return nil, fmt.Errorf("%s: unexpected answer %.200s", name, body)
	}
	if string(answer[2]) != "null" {
		return nil, fmt.Errorf("%s: %s", name, answer[2])
	}
	return answer[3], nil
}

// receive reads one message, "<length>:<json>".
func (f *Firefox) receive() ([]byte, error) {
	head, err := f.reader.ReadString(':')
	if err != nil {
		return nil, err
	}
	length, err := strconv.Atoi(strings.TrimSuffix(head, ":"))
	if err != nil {
		return nil, err
	}
	body := make([]byte, length)
	_, err = io.ReadFull(f.reader, body)
	return body, err
}

// freePort returns a port of 127.0.0.1 that was free a moment ago.
func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	return port, listener.Close()
}
