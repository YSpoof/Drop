package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"drop/internal/build"
	"drop/internal/downloads"
	"drop/internal/signaling"
	"drop/internal/web"
	"drop/internal/web/assets"
)

// newSite returns the handler of the server as run wires it, with one client
// program. Its signaling server runs until the end of the test.
func newSite(t *testing.T) http.Handler {
	t.Helper()
	server := signaling.NewServer(signaling.NewHub(signaling.HubConfig{Version: build.Version}), signaling.ServerOptions{})
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.Run(ctx)
	}()
	t.Cleanup(func() {
		stop()
		<-done
	})
	clients := downloads.New(fstest.MapFS{downloads.LinuxCLI: {Data: []byte("linux cli")}})
	return site(routes(server), clients)
}

func deploy(t *testing.T, version string) {
	old := build.Version
	build.Version = version
	t.Cleanup(func() { build.Version = old })
}

// ask sends a request as a browser does that loads a page. Headers are pairs of
// name and value.
func ask(h http.Handler, method, target string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.Header.Set("Accept", "text/html,*/*;q=0.8")
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const immutable = "public, max-age=31536000, immutable"

// Covers "Any answer" of the requirement "Security headers", the policy with and
// without analytics, and the cache rules of every route.
func TestEveryAnswer(t *testing.T) {
	const google = " https://www.googletagmanager.com"
	t.Run("deployed", func(t *testing.T) { testEveryAnswer(t, "3372a14", "drop.example", google, " ws://drop.example ") })
	t.Run("local build", func(t *testing.T) { testEveryAnswer(t, "dev", "localhost:4321", "", " ws://localhost:4321 ") })
	t.Run("host with a semicolon", func(t *testing.T) { testEveryAnswer(t, "3372a14", "a;script-src", google, " ") })
}

// testEveryAnswer asks a real server, so the answer to a WebSocket request is
// among them. scripts and socket are what the policy allows besides the site.
func testEveryAnswer(t *testing.T, version, host, scripts, socket string) {
	deploy(t, version)
	server := httptest.NewServer(newSite(t))
	defer server.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	qrStatus := http.StatusOK
	if strings.Contains(host, ";") {
		qrStatus = http.StatusBadRequest
	}
	page := ask(newSite(t), http.MethodGet, "/").Body.String()
	framework := func(pattern string) string {
		found := regexp.MustCompile(pattern).FindString(page)
		if found == "" {
			t.Fatalf("the page names no %s", pattern)
		}
		return found
	}
	upgrade := http.Header{
		"Connection":            {"Upgrade"},
		"Upgrade":               {"websocket"},
		"Sec-Websocket-Version": {"13"},
		"Sec-Websocket-Key":     {"dGhlIHNhbXBsZSBub25jZQ=="},
	}
	foreign := upgrade.Clone()
	foreign.Set("Origin", "https://other.example")

	tests := []struct {
		name, method, path string
		header             http.Header
		status             int
		cache              string
	}{
		{"page", "GET", "/", nil, 200, "private, no-cache"},
		{"page, head", "HEAD", "/", nil, 200, "private, no-cache"},
		{"share link", "GET", "/?c=4821", nil, 200, "private, no-cache"},
		{"page, wrong method", "DELETE", "/", nil, 405, "no-store"},
		{"runtime", "GET", framework(`/_templstack/runtime-[0-9a-f]+/runtime\.js`), nil, 200, immutable},
		{"stylesheet", "GET", framework(`/_templstack/[^"]+\.css`), nil, 200, immutable},
		{"runtime of an older build", "GET", "/_templstack/runtime-0/runtime.js", nil, 404, "no-store"},
		{"script", "GET", assets.Static.URL("ui/web.js"), nil, 200, immutable},
		{"icons", "GET", assets.Static.URL("media/icons.svg"), nil, 200, immutable},
		{"file of an older build", "GET", "/static/0123456789abcdef/ui/web.js", nil, 404, "no-store"},
		{"manifest", "GET", "/manifest.json", nil, 200, "no-cache"},
		{"robots", "GET", "/robots.txt", nil, 200, "no-cache"},
		{"worker", "GET", "/_templstack/serviceWorker.js", nil, 200, "no-cache"},
		{"address of the v1 worker", "GET", "/service-worker.js", nil, 200, "no-cache"},
		{"share without a worker", "POST", "/web-share-catcher/", nil, 303, "no-store"},
		{"QR code", "GET", "/qr?c=4821", nil, qrStatus, "no-store"},
		{"QR code, not a code", "GET", "/qr?c=https://other.example", nil, 400, "no-store"},
		{"download", "GET", "/downloads/" + downloads.LinuxCLI, nil, 200, "no-cache"},
		{"missing download", "GET", "/downloads/" + downloads.LinuxApp, nil, 404, "no-store"},
		{"downloads", "GET", "/downloads/", nil, 404, "no-store"},
		{"download, wrong method", "POST", "/downloads/" + downloads.LinuxCLI, nil, 405, ""},
		{"address of v1", "GET", "/share/?hostid=abc&code=0312", nil, 302, "no-store"},
		{"unknown address", "GET", "/abc", nil, 404, "no-store"},
		{"unknown address, wrong method", "POST", "/abc", nil, 404, "no-store"},
		{"unclean address", "GET", "/x/../abc", nil, 307, ""},
		{"health", "GET", "/health", nil, 200, "no-store"},
		{"health, wrong method", "POST", "/health", nil, 405, ""},
		{"WebSocket", "GET", "/ws", upgrade, 101, ""},
		{"WebSocket, foreign origin", "GET", "/ws", foreign, 403, ""},
		{"WebSocket, no upgrade", "GET", "/ws", nil, 426, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := http.NewRequestWithContext(t.Context(), tt.method, server.URL+tt.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tt.header != nil {
				r.Header = tt.header
			}
			r.Header.Set("Accept", "text/html")
			r.Host = host
			answer, err := client.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			answer.Body.Close()
			if answer.StatusCode != tt.status {
				t.Errorf("status %d, want %d", answer.StatusCode, tt.status)
			}
			if got := answer.Header.Get("Cache-Control"); got != tt.cache {
				t.Errorf("Cache-Control %q, want %q", got, tt.cache)
			}
			for name, want := range map[string]string{
				"X-Content-Type-Options": "nosniff",
				"Referrer-Policy":        "strict-origin-when-cross-origin",
				"Permissions-Policy":     "camera=(), microphone=(), geolocation=()",
			} {
				if got := answer.Header.Values(name); len(got) != 1 || got[0] != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			// templstack adds a second policy to an SVG file. A browser obeys both.
			policy := answer.Header.Get("Content-Security-Policy")
			for _, want := range []string{
				"default-src 'none'; script-src 'self'" + scripts + "; style-src 'self'; ",
				"; connect-src 'self'" + socket + "https://api.ipify.org",
				"; frame-ancestors 'none'",
			} {
				if !strings.Contains(policy, want) {
					t.Errorf("the policy has no %q: %s", want, policy)
				}
			}
			if strings.Contains(policy, ";script-src") {
				t.Errorf("the host is part of the policy: %s", policy)
			}
		})
	}
}

// Covers "Hosts of the analytics service SHALL be allowed only when analytics
// is on": a local build has none.
func TestAnalyticsOnlyWhenDeployed(t *testing.T) {
	for version, want := range map[string]bool{"dev": false, "3372a14": true} {
		deploy(t, version)
		policy := ask(newSite(t), http.MethodGet, "/").Header().Get("Content-Security-Policy")
		if got := strings.Contains(policy, "google"); got != want {
			t.Errorf("build %s: hosts of Google in the policy: %t, want %t", version, got, want)
		}
	}
}

// Covers "Address of the v1 worker": the way to v2 is there in every
// configuration, so switching our own worker off strands nobody on v1.
func TestMoveFromV1IsServed(t *testing.T) {
	for name, h := range map[string]http.Handler{
		"the server": newSite(t),
		"worker off": web.New(web.Config{Manifest: true}),
	} {
		leave := ask(h, http.MethodGet, "/service-worker.js")
		if leave.Code != http.StatusOK || leave.Header().Get("Content-Type") != "text/javascript; charset=utf-8" ||
			!strings.Contains(leave.Body.String(), `name.startsWith("drop-")`) {
			t.Errorf("%s: /service-worker.js: %d %q", name, leave.Code, leave.Header().Get("Content-Type"))
		}
		page := ask(h, http.MethodGet, "/").Body.String()
		if !strings.Contains(page, `<script src="`+assets.Static.URL("ui/answer.js")+`">`) {
			t.Errorf("%s: the page does not load answer.js", name)
		}
		if got, want := strings.Contains(page, "data-templstack-worker"), name == "the server"; got != want {
			t.Errorf("%s: the page registers a worker: %t", name, got)
		}
	}
}

// net/http answers this request itself unless told otherwise.
func TestOptionsForTheServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	exited := make(chan error, 1)
	go func() {
		exited <- run(ctx, env(nil), func(string) (net.Listener, error) { return ln, nil }, io.Discard)
	}()
	defer func() {
		stop()
		if err := <-exited; err != nil {
			t.Error(err)
		}
	}()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(testTimeout))
	io.WriteString(conn, "OPTIONS * HTTP/1.1\r\nHost: drop.example\r\n\r\n")
	answer, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	answer.Body.Close()
	if !strings.HasPrefix(answer.Header.Get("Content-Security-Policy"), "default-src 'none'") || answer.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("%s with headers %v", answer.Status, answer.Header)
	}
}

// Covers "Share link" and "New deployment" of the requirement "The page".
func TestPageForAnyQuery(t *testing.T) {
	h := newSite(t)
	for _, target := range []string{"/", "/?c=4821", "/?utm_medium=PWA&utm_source=launcher", "/?shared=1", "/?_form=x&%zz"} {
		w := ask(h, http.MethodGet, target)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="trays"`) {
			t.Errorf("%s: %d without the page", target, w.Code)
		}
		if got := w.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Errorf("%s: Content-Type %q", target, got)
		}
	}
}

// Covers "Download of the CLI" through the whole server.
func TestDownloadIsMounted(t *testing.T) {
	w := ask(newSite(t), http.MethodGet, "/downloads/"+downloads.LinuxCLI)
	if w.Body.String() != "linux cli" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("%q, %q", w.Body, w.Header().Get("Content-Disposition"))
	}
}

// Covers "Signaling and health unchanged": both routes answer with and without
// the web app alike, apart from the new headers.
func TestSignalingAndHealthUnchanged(t *testing.T) {
	server := signaling.NewServer(signaling.NewHub(signaling.HubConfig{}), signaling.ServerOptions{})
	alone := routes(server)
	whole := site(alone, downloads.New(fstest.MapFS{}))
	added := []string{"Referrer-Policy", "Permissions-Policy", "Content-Security-Policy", "X-Content-Type-Options"}
	for _, target := range []string{"/health", "/ws"} {
		for _, method := range []string{"GET", "HEAD", "POST", "OPTIONS"} {
			for _, origin := range []string{"", "https://other.example"} {
				var headers []string
				if origin != "" {
					headers = []string{"Origin", origin}
				}
				before, after := ask(alone, method, target, headers...), ask(whole, method, target, headers...)
				if after.Code != before.Code || after.Body.String() != before.Body.String() {
					t.Errorf("%s %s from %q: %d %q, want %d %q", method, target, origin, after.Code, after.Body, before.Code, before.Body)
				}
				for _, name := range added {
					before.Header().Del(name)
					after.Header().Del(name)
				}
				got, want := url.Values(after.Header()).Encode(), url.Values(before.Header()).Encode()
				if got != want {
					t.Errorf("%s %s from %q: headers %s, want %s", method, target, origin, got, want)
				}
			}
		}
	}
}

// Covers "Long session".
func TestLongSession(t *testing.T) {
	const limit = 50 * time.Millisecond
	server := httptest.NewUnstartedServer(newSite(t))
	server.Config.ReadHeaderTimeout = limit
	server.Config.IdleTimeout = limit
	server.Start()
	defer server.Close()
	address := strings.TrimPrefix(server.URL, "http://")

	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	session, _, err := signaling.Dial(ctx, "ws://"+address+"/ws", signaling.Hello{
		Kind: signaling.KindCLI, Version: "dev", DeviceID: "device-1", Name: "Laptop",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	// A connection without a request is closed at the limit, so it has passed.
	idle, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	idle.SetDeadline(time.Now().Add(testTimeout))
	if _, err := io.ReadAll(idle); err != nil {
		t.Fatalf("the server did not close an idle connection: %v", err)
	}
	time.Sleep(4 * limit)

	if err := session.Send(ctx, signaling.Host{}); err != nil {
		t.Fatal(err)
	}
	if message, err := session.Receive(ctx); err != nil {
		t.Errorf("the session ended: %v", err)
	} else if _, ok := message.(signaling.Code); !ok {
		t.Errorf("answer %T, want a code", message)
	}
}

// Covers "Local build" of the requirement "Usage measurement" for the page.
func TestAnalyticsIdentifier(t *testing.T) {
	for version, want := range map[string]bool{"3372a14": true, "dev": false} {
		deploy(t, version)
		page := ask(newSite(t), http.MethodGet, "/").Body.String()
		if got := strings.Contains(page, `data-analytics="`+analyticsID+`"`); got != want {
			t.Errorf("build %s: identifier in the page: %t, want %t", version, got, want)
		}
		if !strings.Contains(page, `data-build="`+version+`"`) {
			t.Errorf("build %s: the page does not name its build", version)
		}
	}
}
