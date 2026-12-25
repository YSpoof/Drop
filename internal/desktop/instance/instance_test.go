package instance

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The test binary runs as an app when these variables are set.
const (
	dirVariable  = "INSTANCE_TEST_DIR"
	muteVariable = "INSTANCE_TEST_MUTE" // the app never calls Done
)

func TestMain(m *testing.M) {
	if dir := os.Getenv(dirVariable); dir != "" {
		os.Exit(run(dir, os.Getenv(muteVariable) != "", os.Args[1:]))
	}
	os.Exit(m.Run())
}

// run is one start of the app. It says how the start ended. As the running app
// it prints each request, closes on the input "close" and ends with its input.
func run(dir string, mute bool, paths []string) int {
	app, err := Start(context.Background(), dir, paths)
	switch {
	case errors.Is(err, ErrHandedOver):
		fmt.Println("handed")
		return 0
	case errors.Is(err, ErrNoAnswer):
		fmt.Println("no answer")
		return 1
	case err != nil:
		fmt.Println(err)
		return 2
	}
	defer app.Release()
	if app.SocketError() != nil {
		fmt.Println("app without socket")
	} else {
		fmt.Println("app")
	}
	go func() {
		for r := range app.Requests() {
			sent := make([][]byte, len(r.Paths))
			for n, path := range r.Paths {
				sent[n] = []byte(path)
			}
			line, _ := json.Marshal(sent)
			fmt.Printf("request %s\n", line)
			if !mute {
				r.Done()
			}
		}
	}()
	for input := bufio.NewScanner(os.Stdin); input.Scan(); {
		if input.Text() == "close" {
			app.Close()
			fmt.Println("closed")
		}
	}
	return 0
}

// process is one start of the app in its own process.
type process struct {
	cmd   *exec.Cmd
	input io.WriteCloser
	lines chan string
}

type options struct {
	mute    bool
	workDir string
}

func startProcess(t *testing.T, dir string, o options, paths ...string) *process {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := &process{cmd: exec.Command(program, paths...), lines: make(chan string, 100)}
	p.cmd.Dir = o.workDir
	p.cmd.Env = append(os.Environ(), dirVariable+"="+dir, "GORACE=atexit_sleep_ms=0")
	if o.mute {
		p.cmd.Env = append(p.cmd.Env, muteVariable+"=1")
	}
	p.cmd.Stderr = os.Stderr
	if p.input, err = p.cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	output, err := p.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(p.lines)
		for scanner := bufio.NewScanner(output); scanner.Scan(); {
			p.lines <- scanner.Text()
		}
	}()
	t.Cleanup(p.kill)
	return p
}

func (p *process) line(t *testing.T) string {
	t.Helper()
	select {
	case line, ok := <-p.lines:
		if !ok {
			t.Fatal("the process ended")
		}
		return line
	case <-time.After(30 * time.Second):
		t.Fatal("the process says nothing")
		return ""
	}
}

func (p *process) expect(t *testing.T, want string) {
	t.Helper()
	if line := p.line(t); line != want {
		t.Fatalf("process said %q, want %q", line, want)
	}
}

func (p *process) request(t *testing.T) []string {
	t.Helper()
	line := p.line(t)
	data, ok := strings.CutPrefix(line, "request ")
	var sent [][]byte
	if !ok || json.Unmarshal([]byte(data), &sent) != nil {
		t.Fatalf("process said %q, want a request", line)
	}
	paths := make([]string, len(sent))
	for n, path := range sent {
		paths[n] = string(path)
	}
	return paths
}

// silent fails when the process says something within a short time.
func (p *process) silent(t *testing.T, wait time.Duration) {
	t.Helper()
	select {
	case line := <-p.lines:
		t.Fatalf("process said %q, want nothing", line)
	case <-time.After(wait):
	}
}

// exit closes the input, waits for the end and returns the exit code.
func (p *process) exit(t *testing.T) int {
	t.Helper()
	_ = p.input.Close()
	for line := range p.lines {
		t.Errorf("process also said %q", line)
	}
	_ = p.cmd.Wait() // the exit code says what happened
	return p.cmd.ProcessState.ExitCode()
}

// kill ends the process as SIGKILL does. It does nothing after exit.
func (p *process) kill() {
	_ = p.cmd.Process.Kill()
	for range p.lines {
	}
	_ = p.cmd.Wait()
}

func startApp(t *testing.T, dir string, o options) *process {
	t.Helper()
	p := startProcess(t, dir, o)
	p.expect(t, "app")
	return p
}

// secondStart runs a start that must hand its paths over.
func secondStart(t *testing.T, app *process, dir string, o options, paths ...string) []string {
	t.Helper()
	second := startProcess(t, dir, o, paths...)
	got := app.request(t)
	second.expect(t, "handed")
	if code := second.exit(t); code != 0 {
		t.Fatalf("second start: exit code %d", code)
	}
	return got
}

func TestSecondStartHandsOverItsPaths(t *testing.T) {
	dir := t.TempDir()
	app := startApp(t, dir, options{})
	// The working directory as the second start sees it, without links.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(home, "with space", "a b.txt")
	notUTF8 := filepath.Join(home, "n\xff\xfe.txt")

	got := secondStart(t, app, dir, options{workDir: home}, "foto.jpg", other, notUTF8)
	if want := []string{filepath.Join(home, "foto.jpg"), other, notUTF8}; !slices.Equal(got, want) {
		t.Errorf("paths %q, want %q", got, want)
	}
	// Started again without files: only the window is raised.
	if got := secondStart(t, app, dir, options{}); len(got) != 0 {
		t.Errorf("paths %q, want none", got)
	}
}

func TestStartWaitsForAClosingApp(t *testing.T) {
	dir := t.TempDir()
	app := startApp(t, dir, options{})
	fmt.Fprintln(app.input, "close")
	app.expect(t, "closed")

	next := startProcess(t, dir, options{}, filepath.Join(dir, "a"))
	next.silent(t, time.Second)
	if code := app.exit(t); code != 0 {
		t.Fatalf("app: exit code %d", code)
	}
	next.expect(t, "app")
}

// Starts whose requests the app did not finish open after it: one as the app,
// which the others then reach.
func TestStartsThatAClosingAppDidNotFinish(t *testing.T) {
	const count = 4
	dir := t.TempDir()
	app := startApp(t, dir, options{mute: true})
	var starts []*process
	for n := range count {
		starts = append(starts, startProcess(t, dir, options{}, filepath.Join(dir, fmt.Sprint(n))))
		app.request(t)
	}
	fmt.Fprintln(app.input, "close")
	app.expect(t, "closed")
	app.exit(t)

	var winner *process
	handed := 0
	for _, p := range starts {
		switch line := p.line(t); line {
		case "app":
			if winner != nil {
				t.Fatal("two apps")
			}
			winner = p
		case "handed":
			handed++
		default:
			t.Fatalf("start said %q", line)
		}
	}
	if winner == nil || handed != count-1 {
		t.Fatalf("%d handed over", handed)
	}
	for range count - 1 {
		winner.request(t)
	}
}

func TestStartGivesUpOnAnAppThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	app := startApp(t, dir, options{mute: true})

	began := time.Now()
	second := startProcess(t, dir, options{}, filepath.Join(dir, "a"))
	app.request(t)
	second.expect(t, "no answer")
	if waited := time.Since(began); waited < startWait {
		t.Errorf("gave up after %v", waited)
	}
	if code := second.exit(t); code != 1 {
		t.Errorf("exit code %d", code)
	}
	app.silent(t, 300*time.Millisecond) // the request was sent once
}

func TestStartAfterTheAppWasKilled(t *testing.T) {
	dir := t.TempDir()
	app := startApp(t, dir, options{})
	app.kill()
	if _, err := os.Lstat(filepath.Join(dir, socketName)); err != nil {
		t.Fatalf("no stale socket: %v", err)
	}

	next := startApp(t, dir, options{})
	secondStart(t, next, dir, options{})
}

func TestSocketPathAboveTheLimit(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), strings.Repeat("d", maxSocketPath))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	app := startProcess(t, dir, options{})
	app.expect(t, "app without socket")

	second := startProcess(t, dir, options{})
	second.expect(t, "no answer")
	if code := second.exit(t); code != 1 {
		t.Errorf("exit code %d", code)
	}
}

// newApp is the running app in the process of the test.
func newApp(t *testing.T, dir string) *Instance {
	t.Helper()
	app, err := Start(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Release)
	if err := app.SocketError(); err != nil {
		t.Fatal(err)
	}
	return app
}

func receive(t *testing.T, app *Instance) Request {
	t.Helper()
	select {
	case r := <-app.Requests():
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no request")
		return Request{}
	}
}

// startLater runs a second start in the background and returns its result.
func startLater(dir string, paths ...string) <-chan error {
	result := make(chan error, 1)
	go func() {
		_, err := Start(context.Background(), dir, paths)
		result <- err
	}()
	return result
}

func TestFiftyStartsAtOnce(t *testing.T) {
	const count = 50
	dir := t.TempDir()
	app := newApp(t, dir)
	var wg sync.WaitGroup
	for n := range count {
		wg.Go(func() {
			_, err := Start(context.Background(), dir, []string{filepath.Join(dir, fmt.Sprint(n))})
			if !errors.Is(err, ErrHandedOver) {
				t.Error(err)
			}
		})
	}
	seen := map[string]bool{}
	for range count {
		r := receive(t, app)
		seen[r.Paths[0]] = true
		r.Done()
	}
	wg.Wait()
	if len(seen) != count {
		t.Errorf("%d different requests", len(seen))
	}
}

// An app that has the lock and no socket yet is waited for.
func TestStartWaitsForTheSocket(t *testing.T) {
	dir := t.TempDir()
	file, err := lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	result := startLater(dir)
	time.Sleep(300 * time.Millisecond)

	app := open(file, filepath.Join(dir, socketName))
	defer app.Release()
	receive(t, app).Done()
	if err := <-result; !errors.Is(err, ErrHandedOver) {
		t.Fatal(err)
	}
}

func dial(t *testing.T, dir string, count int) []net.Conn {
	t.Helper()
	conns := make([]net.Conn, count)
	for n := range conns {
		conn, err := net.Dial("unix", filepath.Join(dir, socketName))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		conns[n] = conn
	}
	return conns
}

func TestConnectionsAreLimited(t *testing.T) {
	dir := t.TempDir()
	app := newApp(t, dir)
	before := runtime.NumGoroutine()
	idle := dial(t, dir, 200)
	time.Sleep(500 * time.Millisecond)
	// One goroutine serves each connection that the app reads from.
	if served := runtime.NumGoroutine() - before; served > maxConnections {
		t.Errorf("%d connections served at once", served)
	}

	result := startLater(dir)
	for _, conn := range idle {
		_ = conn.Close()
	}
	receive(t, app).Done()
	if err := <-result; !errors.Is(err, ErrHandedOver) {
		t.Fatal(err)
	}

	// Closing does not wait for a free place.
	dial(t, dir, maxConnections+1)
	time.Sleep(100 * time.Millisecond)
	began := time.Now()
	app.Release()
	if waited := time.Since(began); waited > time.Second {
		t.Errorf("closing took %v", waited)
	}
}

// Without locks every start gets the lock, so the socket tells that an app runs.
func TestStartWithoutLocks(t *testing.T) {
	dir := t.TempDir()
	app := newApp(t, dir)
	real := tryLock
	tryLock = func(*os.File) error { return nil }
	t.Cleanup(func() { tryLock = real })

	for range 2 { // the second time shows that the socket is still there
		result := startLater(dir)
		receive(t, app).Done()
		if err := <-result; !errors.Is(err, ErrHandedOver) {
			t.Fatal(err)
		}
	}
}

func TestStartEndsWithItsContext(t *testing.T) {
	dir := t.TempDir()
	newApp(t, dir)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	// The app never reads its requests.
	if _, err := Start(ctx, dir, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestRefusedRequests(t *testing.T) {
	dir := t.TempDir()
	app := newApp(t, dir)
	path, err := json.Marshal([]byte(filepath.Join(dir, "a")))
	if err != nil {
		t.Fatal(err)
	}
	valid := `{"v":1,"paths":[` + string(path) + `]}`
	for name, sent := range map[string]string{
		"wrong version":    `{"v":2,"paths":[]}` + "\n",
		"no version":       `{"paths":[]}` + "\n",
		"not a request":    "show\n",
		"no line end":      valid,
		"above the limit":  valid + strings.Repeat(" ", maxRequest) + "\n",
		"relative path":    `{"v":1,"paths":["Zm90by5qcGc="]}` + "\n",
		"one bad path":     `{"v":1,"paths":[` + string(path) + `,""]}` + "\n",
		"path as raw text": `{"v":1,"paths":["/a b"]}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			conn, err := net.Dial("unix", filepath.Join(dir, socketName))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			// The app stops reading a line that is too long, so writing may fail.
			_, _ = io.WriteString(conn, sent)
			_ = conn.(*net.UnixConn).CloseWrite()
			reply, err := bufio.NewReader(conn).ReadString('\n')
			if err != nil || reply != `{"ok":false}`+"\n" {
				t.Fatalf("answer %q, %v", reply, err)
			}
		})
	}

	result := startLater(dir, filepath.Join(dir, "b"))
	r := receive(t, app)
	if want := []string{filepath.Join(dir, "b")}; !slices.Equal(r.Paths, want) {
		t.Errorf("paths %q, want %q", r.Paths, want)
	}
	r.Done()
	if err := <-result; !errors.Is(err, ErrHandedOver) {
		t.Fatal(err)
	}
}

func TestCloseLeavesNoGoroutine(t *testing.T) {
	dir := t.TempDir()
	before := runtime.NumGoroutine()
	app := newApp(t, dir)

	// One connection that sends nothing, one request that the app received and
	// did not finish, and one that it did not receive.
	idle, err := net.Dial("unix", filepath.Join(dir, socketName))
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	line, err := encodeRequest(nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- send(ctx, filepath.Join(dir, socketName), line) }()
	}
	unfinished := receive(t, app)

	app.Close()
	app.Close()
	unfinished.Done()
	for range 2 {
		if err := <-results; err == nil || ctx.Err() != nil {
			t.Errorf("unfinished request: %v", err)
		}
	}
	if _, ok := <-app.Requests(); ok {
		t.Error("requests after Close")
	}
	if _, err := os.Lstat(filepath.Join(dir, socketName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("socket after Close: %v", err)
	}
	if file, err := lock(dir); err == nil {
		t.Error("Close released the lock")
		_ = file.Close()
	}
	app.Release()
	app.Release()
	file, err := lock(dir)
	if err != nil {
		t.Fatalf("lock after Release: %v", err)
	}
	_ = file.Close()

	_ = idle.Close()
	for deadline := time.Now().Add(5 * time.Second); runtime.NumGoroutine() > before; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			stacks := make([]byte, 1<<20)
			t.Fatalf("goroutines left:\n%s", stacks[:runtime.Stack(stacks, true)])
		}
	}
}
