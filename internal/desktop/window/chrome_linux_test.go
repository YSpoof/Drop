package window

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// realBrowser returns the installed browser for a test, and a home folder in
// which it must not touch the settings of a browser. It skips the test unless
// DROP_DESKTOP_TESTS=1 is set.
func realBrowser(t *testing.T) (browser Browser, config string) {
	t.Helper()
	if os.Getenv("DROP_DESKTOP_TESTS") != "1" {
		t.Skip("DROP_DESKTOP_TESTS=1 is not set")
	}
	browsers := Find()
	if len(browsers) == 0 {
		t.Fatal("no Chrome, Chromium or Edge is installed")
	}
	home, err := os.MkdirTemp(os.Getenv("GOTMPDIR"), "w") // short, because the browser puts a socket there
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The last processes may still write when they are killed.
		eventually(t, "the home folder is removed", func() bool { return os.RemoveAll(home) == nil })
	})
	config = filepath.Join(home, "config")
	if err := os.Mkdir(config, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	// Over the bus the browser would leave the limits of the test.
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "disabled:")
	return browsers[0], config
}

func startReal(t *testing.T, browser Browser, options Options) *running {
	t.Helper()
	options.Args = []string{"--headless"}
	r, err := start(t.Context(), browser, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.kill)
	return r
}

// holdersOf returns the processes that name the profile in their arguments.
func holdersOf(t *testing.T, profile string) []string {
	t.Helper()
	files, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		t.Fatal(err)
	}
	var holders []string
	for _, file := range files {
		if line, _ := os.ReadFile(file); strings.Contains(string(line), profile) {
			holders = append(holders, file+" "+strings.ReplaceAll(string(line), "\x00", " "))
		}
	}
	return holders
}

// expectNothingLeft waits for the end of the browser, which can take longer than
// killLimit on a busy disk, and checks that it left no process behind.
func expectNothingLeft(t *testing.T, r *running) {
	t.Helper()
	receive(t, r.process.exited)
	if groupRuns(r.process.pid) {
		t.Error("a process of the group still runs")
	}
	if holders := holdersOf(t, r.profile); len(holders) != 0 {
		t.Errorf("the profile is still in use by %q", holders)
	}
}

func TestChromeStartsAndEnds(t *testing.T) {
	browser, _ := realBrowser(t)
	options := testOptions(t)
	for _, limited := range []bool{false, true} {
		r := startReal(t, browser, options)
		var version struct {
			Product string `json:"product"`
		}
		if err := r.pipe.call(t.Context(), "", "Browser.getVersion", nil, &version); err != nil {
			t.Fatal(err)
		}
		t.Log(version.Product)
		if len(holdersOf(t, r.profile)) == 0 {
			t.Error("the test does not see the processes of the browser")
		}
		if limited {
			r.close(t.Context()) // on a busy computer it kills the browser after closeLimit
			receive(t, r.pipe.ended)
		} else {
			if err := r.pipe.send("", "Browser.close", nil); err != nil {
				t.Fatal(err)
			}
			receive(t, r.process.exited)
			if !r.process.state.Success() {
				t.Errorf("the browser did not end by itself: %v", r.process.state)
			}
		}
		expectNothingLeft(t, r)
	}
}

// TestChromeEndsWithoutThePipe shows that the browser ends by itself when Drop
// dies, also where the system does not kill it.
func TestChromeEndsWithoutThePipe(t *testing.T) {
	browser, _ := realBrowser(t)
	r := startReal(t, browser, testOptions(t))
	begin := time.Now()
	r.pipe.close()
	expectNothingLeft(t, r)
	if took := time.Since(begin); took > 5*time.Second {
		t.Errorf("the browser ended after %v", took)
	}
}

func TestFrozenChromeIsEnded(t *testing.T) {
	browser, _ := realBrowser(t)
	r := startReal(t, browser, testOptions(t))
	if err := syscall.Kill(-r.process.pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	r.close(t.Context())
	if took := time.Since(begin); took > closeLimit+killLimit+slack {
		t.Errorf("the end took %v", took)
	}
	expectNothingLeft(t, r)
}

func TestCrashStaysInTheProfile(t *testing.T) {
	browser, config := realBrowser(t)
	r := startReal(t, browser, testOptions(t))
	session := attachToPage(t, r)
	crashed := make(chan struct{}, 1)
	r.pipe.on("", "Target.targetCrashed", func(jsontext.Value) { signal(crashed) })
	if err := r.pipe.call(t.Context(), "", "Target.setDiscoverTargets", map[string]bool{"discover": true}, nil); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the page crashes", func() bool {
		// The browser refuses it while a page is loading.
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		refused, ok := errors.AsType[*protocolError](r.pipe.call(ctx, session, "Page.crash", nil, nil))
		if ok {
			t.Log(refused)
		}
		return len(crashed) > 0
	})
	reports := func() []string {
		return slices.DeleteFunc(filesBelow(t, r.profile), func(path string) bool { return !strings.HasSuffix(path, ".dmp") })
	}
	eventually(t, "a crash report is in the profile", func() bool { return len(reports()) > 0 })
	r.close(t.Context())
	expectNothingLeft(t, r)
	if files := filesBelow(t, config); len(files) != 0 {
		t.Errorf("files in the folder of the user: %q", files)
	}
}

// attachToPage returns the session of the page that the window opens with.
func attachToPage(t *testing.T, r *running) string {
	t.Helper()
	var targets struct {
		Infos []struct {
			ID  string `json:"targetId"`
			URL string `json:"url"`
		} `json:"targetInfos"`
	}
	page := ""
	eventually(t, "the first page exists", func() bool {
		if err := r.pipe.call(t.Context(), "", "Target.getTargets", nil, &targets); err != nil {
			t.Fatal(err)
		}
		for _, target := range targets.Infos {
			if target.URL == firstPage {
				page = target.ID
			}
		}
		return page != ""
	})
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	params := map[string]any{"targetId": page, "flatten": true}
	if err := r.pipe.call(t.Context(), "", "Target.attachToTarget", params, &attached); err != nil {
		t.Fatal(err)
	}
	// The session answers, and its events arrive.
	enabled := make(chan string, 10)
	off := r.pipe.on(attached.SessionID, "Runtime.executionContextCreated", func(params jsontext.Value) { enabled <- string(params) })
	defer off()
	if err := r.pipe.call(t.Context(), attached.SessionID, "Runtime.enable", nil, nil); err != nil {
		t.Fatal(err)
	}
	if params := receive(t, enabled); !jsontext.Value(params).IsValid() {
		t.Errorf("event %q", params)
	}
	return attached.SessionID
}

// filesBelow returns the regular files below a folder.
func filesBelow(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		// The browser removes files while the test looks.
		if err == nil && entry.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	return files
}

func TestKilledDropLeavesNoChrome(t *testing.T) {
	browser, _ := realBrowser(t)
	options := testOptions(t)
	pgid := killApp(t, options.DataDir, browser.Path, "--headless")
	t.Cleanup(func() { syscall.Kill(-pgid, syscall.SIGKILL) })
	profile := filepath.Join(options.DataDir, "browser", string(Chrome))
	if !waitUntil(5*time.Second, func() bool { return !groupRuns(pgid) && len(holdersOf(t, profile)) == 0 }) {
		t.Errorf("5 seconds later: group runs: %v, processes: %q", groupRuns(pgid), holdersOf(t, profile))
	}
	r := startReal(t, Browser{Chrome, browser.Path}, options)
	r.close(t.Context())
	expectNothingLeft(t, r)
}

func TestStartEndsAnOrphan(t *testing.T) {
	browser, _ := realBrowser(t)
	options := testOptions(t)
	profile, err := makeProfile(options.DataDir, browser.Kind)
	if err != nil {
		t.Fatal(err)
	}
	// Without the pipe the browser does not notice that Drop is gone.
	orphan := startAlone(t, browser.Path, "--headless", "--remote-debugging-port=0", profileArgument+profile, firstPage)
	eventually(t, "the orphan holds the profile", func() bool {
		holder, err := os.Readlink(filepath.Join(profile, "SingletonLock"))
		return err == nil && strings.HasSuffix(holder, "-"+strconv.Itoa(orphan))
	})
	r := startReal(t, browser, options)
	if groupRuns(orphan) {
		t.Error("the orphan still runs")
	}
	r.close(t.Context())
	expectNothingLeft(t, r)
}

// TestChromeAnswerAboveTheLimit shows that the browser puts the number of an
// answer first, which answerID relies on.
func TestChromeAnswerAboveTheLimit(t *testing.T) {
	browser, _ := realBrowser(t)
	r := startReal(t, browser, testOptions(t))
	session := attachToPage(t, r)
	evaluate := func(expression string) (int, error) {
		var evaluated struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		err := r.pipe.call(ctx, session, "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true}, &evaluated)
		return len(evaluated.Result.Value), err
	}
	if _, err := evaluate(`"x".repeat(5 << 20)`); err == nil || !strings.Contains(err.Error(), errTooLarge.Error()) {
		t.Errorf("answer above the limit: %v", err)
	}
	if size, err := evaluate(`"x".repeat(3 << 20)`); err != nil || size != 3<<20 {
		t.Errorf("answer below the limit: %d bytes, %v", size, err)
	}
	if _, err := evaluate(`"\ud800"`); err != nil {
		t.Errorf("answer with half a surrogate pair: %v", err)
	}
}
