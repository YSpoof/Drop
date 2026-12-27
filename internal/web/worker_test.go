package web

import (
	"bytes"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yspoof/templstack/ui/uitest"

	"drop/internal/web/assets"
)

// answer.js has to come before every other script.
func TestWorkerIsAnnounced(t *testing.T) {
	page := uitest.New(t, New(Config{ServiceWorker: true})).Get("/").Body
	_, scripts, _ := strings.Cut(page, "<script")
	if want := ` src="` + assets.Static.URL("ui/answer.js") + `"></script>`; !strings.HasPrefix(scripts, want) {
		t.Errorf("the first script is not%s", want)
	}
	if !strings.Contains(page, "data-templstack-worker") {
		t.Error("the page does not register the worker")
	}
}

func TestWorkerIsOff(t *testing.T) {
	client := uitest.New(t, New(Config{Manifest: true}))
	if strings.Contains(client.Get("/").Body, "data-templstack-worker") {
		t.Error("the page registers a worker")
	}
	// Without a wrapper templstack serves a worker that removes itself.
	if worker := client.Get("/_templstack/serviceWorker.js").Body; strings.Contains(worker, "dropShare") {
		t.Error("the worker is served although it is off")
	}
}

// A worker whose import fails is never installed.
func TestWorkerImports(t *testing.T) {
	const worker = "/_templstack/serviceWorker.js"
	client := uitest.New(t, New(Config{ServiceWorker: true}))
	base, err := url.Parse(worker)
	if err != nil {
		t.Fatal(err)
	}
	imports := regexp.MustCompile(`(?m)^import .* from "(.+)";$`).FindAllStringSubmatch(client.Get(worker).Body, -1)
	if len(imports) != 2 {
		t.Fatalf("imports %q", imports)
	}
	for _, found := range imports {
		address, err := base.Parse(found[1])
		if err != nil {
			t.Fatal(err)
		}
		answer := client.Get(address.Path)
		kind, cache := answer.Header.Get("Content-Type"), answer.Header.Get("Cache-Control")
		if answer.Status != http.StatusOK || !strings.HasPrefix(kind, "text/javascript") || cache != "no-cache" {
			t.Errorf("%s: %d %q, Cache-Control %q", address.Path, answer.Status, kind, cache)
		}
		if strings.Contains(answer.Body, "\nimport ") {
			t.Errorf("%s imports another file", address.Path)
		}
	}
	if answer := uitest.New(t, New(Config{})).Get("/worker/downloads.js"); answer.Status != http.StatusNotFound {
		t.Errorf("without a worker: %d", answer.Status)
	}
}

// The worker at the address of v1 runs as a module and as a classic script,
// because the type is that of the registration of v1.
func TestWorkerOfV1Address(t *testing.T) {
	worker := uitest.New(t, New(Config{})).Get("/service-worker.js").Body
	if worker != leaveV1 {
		t.Error("/service-worker.js is not leaveV1.js")
	}
	for line := range strings.Lines(worker) {
		if strings.HasPrefix(line, "import") || strings.HasPrefix(line, "export") {
			t.Errorf("a classic script cannot hold %q", line)
		}
	}
	if strings.Contains(worker, `"fetch"`) {
		t.Error("the worker takes part in requests")
	}
}

func TestWorkerFiles(t *testing.T) {
	files := strings.Join(workerFiles(), " ")
	for name, want := range map[string]bool{
		"ui/web.js": true, "js/wire.js": true, "media/openSans.woff2": true, "media/icon192.png": true,
		"media/preview.webp": false, "media/screenshotNarrow.webp": false, "media/screenshotWide.webp": false,
		"ui/desktop.js": false, "ui/desktopFeed.js": false, "ui/desktopNotices.js": false, "ui/desktopShell.js": false,
	} {
		if got := strings.Contains(files, assets.Static.URL(name)); got != want {
			t.Errorf("%s in the list: %t", name, got)
		}
	}
}

// Covers "Worker missing" of the requirement "Failed share".
func TestShareAtTheServer(t *testing.T) {
	server := httptest.NewServer(New(Config{Manifest: true}))
	defer server.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var form bytes.Buffer
	parts := multipart.NewWriter(&form)
	file, err := parts.CreateFormFile("files", "a.bin")
	if err != nil {
		t.Fatal(err)
	}
	file.Write(make([]byte, 5<<20))
	parts.Close()

	for name, body := range map[string]io.Reader{"with a file": &form, "empty": nil} {
		r, err := http.NewRequest(http.MethodPost, server.URL+"/web-share-catcher/?utm_medium=PWA&utm_source=share", body)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", parts.FormDataContentType())
		r.Header.Set("Origin", "null")
		answer, err := client.Do(r)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		answer.Body.Close()
		if answer.StatusCode != http.StatusSeeOther || answer.Header.Get("Location") != "/?shared=failed" || answer.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d to %q, Cache-Control %q", name, answer.StatusCode, answer.Header.Get("Location"), answer.Header.Get("Cache-Control"))
		}
	}
}

// endless is a request body without an end.
type endless struct{ read int64 }

func (e *endless) Read(p []byte) (int, error) {
	e.read += int64(len(p))
	return len(p), nil
}

func (e *endless) Close() error { return nil }

func TestLostShareIsReadUpToALimit(t *testing.T) {
	body := &endless{}
	r := httptest.NewRequest(http.MethodPost, "/web-share-catcher/", nil)
	r.Body = body
	w := httptest.NewRecorder()
	New(Config{Manifest: true}).ServeHTTP(w, r)
	if body.read != 100<<20 || w.Code != http.StatusSeeOther {
		t.Errorf("status %d after %d bytes", w.Code, body.read)
	}
}

// A body that comes byte by byte ends at the limit, and its connection too.
func TestSlowLostShare(t *testing.T) {
	const limit = 200 * time.Millisecond
	done := make(chan struct{})
	share := lostShare(limit)
	server := httptest.NewServer(noStore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		share.ServeHTTP(w, r)
	})))
	defer server.Close()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "POST / HTTP/1.1\r\nHost: drop.example\r\nContent-Length: 1000000\r\n\r\n")
	start := time.Now()
	for time.Since(start) < 30*time.Second {
		if _, err := conn.Write([]byte{0}); err != nil {
			break // the server has closed the connection
		}
		time.Sleep(limit / 10)
	}
	select {
	case <-done:
	default:
		t.Fatal("the server still reads")
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the connection was open for %v", took)
	}
}
