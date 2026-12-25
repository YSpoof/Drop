package enginetest_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

const blank = enginetest.AssetPath + "harness/blank.html"

// inner runs one test of this binary in a process of its own and returns its
// output, for checks of how the harness fails.
func inner(t *testing.T, test string, env ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+test+"$", "-test.v")
	cmd.Env = append(append(os.Environ(), "DROP_WEB_INNER=1"), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func onlyInner(t *testing.T) {
	t.Helper()
	if os.Getenv("DROP_WEB_INNER") != "1" {
		t.Skip("run by another test")
	}
}

func TestServer(t *testing.T) {
	server := enginetest.NewServer(t)
	for path, contentType := range map[string]string{
		blank: "text/html; charset=utf-8",
		enginetest.AssetPath + "harness/assert.js":   "text/javascript; charset=utf-8",
		enginetest.AssetPath + "test/assert_test.js": "text/javascript; charset=utf-8",
		enginetest.AssetPath + "js/wire.js":          "text/javascript; charset=utf-8",
		enginetest.AssetPath + "ui/sessionState.js":  "text/javascript; charset=utf-8",
		"/vectors/signaling.json":                    "application/json",
		"/vectors/transfer.json":                     "application/json",
		"/vectors/names.json":                        "application/json",
		"/vectors/signals.json":                      "application/json",
	} {
		res, err := http.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != http.StatusOK || len(body) == 0 || res.Header.Get("Content-Type") != contentType {
			t.Errorf("%s: status %d, type %q, %d bytes, %v", path, res.StatusCode, res.Header.Get("Content-Type"), len(body), err)
		}
	}
}

func TestSecureContext(t *testing.T) {
	server := enginetest.NewServer(t)
	p := enginetest.NewProfile(t).Start(t).Open(t, server.URL+blank)
	if !enginetest.Eval[bool](t, p, "isSecureContext") {
		t.Error("the page is no secure context")
	}
}

func TestProblems(t *testing.T) {
	server := enginetest.NewServer(t)
	b := enginetest.NewProfile(t).Start(t)
	p := b.Open(t, server.URL+blank)
	for name, c := range map[string]struct{ script, want string }{
		"uncaught error":      {`setTimeout(() => { throw new Error("boom") })`, "boom"},
		"unhandled rejection": {`void Promise.reject(new Error("dropped"))`, "dropped"},
		"missing file":        {`fetch("/missing")`, "status 404"},
		"no server":           {`fetch("http://127.0.0.1:1/").catch(() => {})`, "ERR_"},
		"error in a worker": {
			`new Worker(URL.createObjectURL(new Blob(['throw new Error("in worker")'])))`,
			"in worker",
		},
		"missing file in a worker": {
			`new Worker(URL.createObjectURL(new Blob(['fetch(location.origin + "/gone")'])))`,
			"/gone",
		},
		"missing worker": {`new Worker("/noworker.js", {type: "module"})`, "/noworker.js"},
		"refused socket": {`new WebSocket("ws://" + location.host + "/nows")`, "/nows"},
	} {
		t.Run(name, func(t *testing.T) {
			enginetest.Eval[any](t, p, "void "+c.script)
			var found []string
			for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				found = append(found, b.Problems()...)
				if slices.ContainsFunc(found, func(s string) bool { return strings.Contains(s, c.want) }) {
					return
				}
			}
			t.Errorf("no problem with %q in %q", c.want, found)
		})
	}
}

func TestPageErrorFailsTest(t *testing.T) {
	enginetest.NewServer(t)
	out, err := inner(t, "TestInnerPageError")
	if err == nil || !strings.Contains(out, "page error: Error: boom") {
		t.Errorf("err %v, output:\n%s", err, out)
	}
}

func TestInnerPageError(t *testing.T) {
	onlyInner(t)
	server := enginetest.NewServer(t)
	p := enginetest.NewProfile(t).Start(t).Open(t, server.URL+blank)
	enginetest.Eval[any](t, p, `{
		const {promise, resolve} = Promise.withResolvers();
		setTimeout(() => { resolve(); throw new Error("boom") });
		promise;
	}`)
}

func TestNoBrowser(t *testing.T) {
	enginetest.NewServer(t)
	out, err := inner(t, "TestSecureContext", "DROP_CHROME=/nonexistent/chrome")
	if err == nil || !strings.Contains(out, "no browser found") {
		t.Errorf("err %v, output:\n%s", err, out)
	}
}

func TestProfileReuse(t *testing.T) {
	server := enginetest.NewServer(t)
	profile := enginetest.NewProfile(t)
	first := profile.Start(t)
	enginetest.Eval[any](t, first.Open(t, server.URL+blank), `localStorage.setItem("kept", "yes")`)
	first.Close()
	p := profile.Start(t).Open(t, server.URL+blank)
	if got := enginetest.Eval[string](t, p, `localStorage.getItem("kept")`); got != "yes" {
		t.Errorf("kept %q", got)
	}
}

func TestTabs(t *testing.T) {
	server := enginetest.NewServer(t)
	b := enginetest.NewProfile(t).Start(t)
	first, second := b.Open(t, server.URL+blank), b.Open(t, server.URL+blank)
	enginetest.Eval[any](t, first, `localStorage.setItem("shared", "1"); sessionStorage.setItem("own", "1")`)
	second.Wait(t, `localStorage.getItem("shared") === "1"`)
	first.Reload(t)
	if enginetest.Eval[string](t, first, `sessionStorage.getItem("own")`) != "1" {
		t.Error("session storage lost in a reload")
	}

	ctx, cancel := context.WithTimeout(first.Context(), time.Second)
	defer cancel()
	// A crashed tab never answers.
	_, _ = chromedp.Call(ctx, page.Crash, struct{}{})
	first.Close()
	if got := b.Problems(); !slices.Equal(got, []string{"page crashed"}) {
		t.Errorf("problems of a crash: %q", got)
	}
	b.Open(t, server.URL+blank).Wait(t, `localStorage.getItem("shared")`)
}

func TestDownload(t *testing.T) {
	server := enginetest.NewServer(t)
	b := enginetest.NewProfile(t).Start(t)
	p := b.Open(t, server.URL+blank)
	enginetest.Eval[any](t, p, `{
		const link = document.createElement("a");
		link.href = URL.createObjectURL(new Blob(["content"]));
		link.download = "note.txt";
		link.click();
	}`)
	got := b.Download(t)
	data, err := os.ReadFile(got.Path)
	if err != nil || got.Name != "note.txt" || !bytes.Equal(data, []byte("content")) {
		t.Errorf("name %q, content %q, %v", got.Name, data, err)
	}
}

// processes returns the root process, its descendants, and the processes whose
// command line names the profile.
func processes(t *testing.T, root int) []int {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	cmdline := func(pid int) string {
		data, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		return strings.ReplaceAll(string(data), "\x00", " ")
	}
	_, after, _ := strings.Cut(cmdline(root), "--user-data-dir=")
	dir, _, found := strings.Cut(after, "/profile")
	if !found {
		t.Fatalf("no profile in the command line of %d", root)
	}
	parents, pids := map[int]int{}, []int{root}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == root {
			continue
		}
		if strings.Contains(cmdline(pid), dir) {
			pids = append(pids, pid)
			continue
		}
		stat, _ := os.ReadFile("/proc/" + e.Name() + "/stat")
		// The parent is the second field after the name in parentheses.
		if fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:])); len(fields) > 1 {
			parents[pid], _ = strconv.Atoi(fields[1])
		}
	}
	for i := 0; i < len(pids); i++ {
		for pid, parent := range parents {
			if parent == pids[i] && !slices.Contains(pids, pid) {
				pids = append(pids, pid)
			}
		}
	}
	return pids
}

func TestNoProcessLeft(t *testing.T) {
	server := enginetest.NewServer(t)
	b := enginetest.NewProfile(t).Start(t)
	b.Open(t, server.URL+blank)
	pids := processes(t, b.PID())
	if len(pids) < 3 {
		t.Fatalf("expected Chrome and its children, got %v", pids)
	}
	b.Close()
	alive := func(pid int) bool {
		_, err := os.Stat("/proc/" + strconv.Itoa(pid))
		return err == nil
	}
	for end := time.Now().Add(5 * time.Second); slices.ContainsFunc(pids, alive); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("processes left: %v", slices.DeleteFunc(pids, func(pid int) bool { return !alive(pid) }))
		}
	}
	t.Logf("Chrome %d and %d other processes ended", pids[0], len(pids)-1)
}
