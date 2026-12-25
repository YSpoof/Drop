package desktop

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// serverTimeout bounds every wait for something that must happen.
const serverTimeout = 20 * time.Second

// logBuffer collects the log of a server.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// serverTest is a running Server. Its handler answers "page", echoes one
// WebSocket message at a time at /feed, and holds a request at /slow.
type serverTest struct {
	*testing.T
	srv     *Server
	log     *logBuffer
	reached atomic.Int32  // requests that came through to the handler
	held    chan struct{} // gets a value when /slow is reached
	client  *http.Client
	served  chan error
}

// startServer runs a server until the test ends. edit changes it before the
// first request and may be nil.
func startServer(t *testing.T, edit func(*Server)) *serverTest {
	t.Helper()
	st := &serverTest{T: t, log: &logBuffer{}, held: make(chan struct{}, 1), served: make(chan error, 1)}
	release := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "page") })
	mux.HandleFunc("/feed", echo)
	mux.HandleFunc("/slow", func(http.ResponseWriter, *http.Request) {
		st.held <- struct{}{}
		<-release
	})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.reached.Add(1)
		mux.ServeHTTP(w, r)
	})
	srv, err := NewServer(handler, slog.New(slog.NewTextHandler(st.log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(srv)
	}
	st.srv = srv
	transport := &http.Transport{}
	st.client = &http.Client{
		Transport:     transport,
		Timeout:       serverTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	go func() { st.served <- srv.Serve() }()
	t.Cleanup(func() {
		close(release)
		transport.CloseIdleConnections()
		ctx, cancel := context.WithTimeout(context.Background(), serverTimeout)
		defer cancel()
		srv.Shutdown(ctx)
	})
	return st
}

// echo sends every message of a WebSocket back until the request ends.
func echo(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	for {
		kind, data, err := ws.Read(r.Context())
		if err != nil || ws.Write(r.Context(), kind, data) != nil {
			return
		}
	}
}

// request returns a request that passes every check.
func (st *serverTest) request(method, path string) *http.Request {
	st.Helper()
	req, err := http.NewRequestWithContext(st.Context(), method, st.srv.Origin()+path, nil)
	if err != nil {
		st.Fatal(err)
	}
	req.AddCookie(st.srv.Cookie())
	if method == http.MethodPost {
		req.Header.Set("Origin", st.srv.Origin())
	}
	return req
}

// upgrade returns the request that opens the WebSocket, as a browser sends it.
func (st *serverTest) upgrade() *http.Request {
	st.Helper()
	req := st.request(http.MethodGet, "/feed")
	req.Header.Set("Origin", st.srv.Origin())
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	return req
}

// do sends a request and returns the answer and its body.
func (st *serverTest) do(req *http.Request) (*http.Response, string) {
	st.Helper()
	resp, err := st.client.Do(req)
	if err != nil {
		st.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusSwitchingProtocols {
		return resp, ""
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		st.Fatal(err)
	}
	return resp, string(body)
}

// refused checks that a request gets a status with all headers and nothing of
// the app, and does not reach the handler.
func (st *serverTest) refused(req *http.Request, status int) {
	st.Helper()
	before := st.reached.Load()
	resp, body := st.do(req)
	if resp.StatusCode != status {
		st.Errorf("status %d, want %d", resp.StatusCode, status)
	}
	if want := http.StatusText(status) + "\n"; body != want {
		st.Errorf("body %q, want %q", body, want)
	}
	if st.reached.Load() != before {
		st.Error("the request reached the handler")
	}
	st.checkHeaders(resp)
}

func (st *serverTest) checkHeaders(resp *http.Response) {
	st.Helper()
	port := strconv.Itoa(st.srv.port)
	for name, want := range map[string]string{
		"Content-Security-Policy": "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; " +
			"img-src 'self' data:; connect-src 'self' ws://127.0.0.1:" + port + "; " +
			"base-uri 'none'; form-action 'self'; frame-ancestors 'none'",
		"X-Content-Type-Options":       "nosniff",
		"Referrer-Policy":              "no-referrer",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Cache-Control":                "no-store",
	} {
		if got := resp.Header.Values(name); len(got) != 1 || got[0] != want {
			st.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// exchange sends raw text over a connection and reads one answer.
func exchange(t *testing.T, conn net.Conn, text string) *http.Response {
	t.Helper()
	conn.SetDeadline(time.Now().Add(serverTimeout))
	if _, err := io.WriteString(conn, text); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func (st *serverTest) dial() net.Conn {
	st.Helper()
	conn, err := net.Dial("tcp4", st.srv.host)
	if err != nil {
		st.Fatal(err)
	}
	st.Cleanup(func() { conn.Close() })
	return conn
}

// dialFeed opens the WebSocket as the page does.
func (st *serverTest) dialFeed() *websocket.Conn {
	st.Helper()
	req := st.upgrade()
	header := http.Header{"Origin": req.Header["Origin"], "Cookie": req.Header["Cookie"]}
	ctx, cancel := context.WithTimeout(st.Context(), serverTimeout)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, "ws://"+st.srv.host+"/feed", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		st.Fatal(err)
	}
	st.checkHeaders(resp)
	st.Cleanup(func() { ws.CloseNow() })
	return ws
}

func (st *serverTest) echoes(ws *websocket.Conn) {
	st.Helper()
	ctx, cancel := context.WithTimeout(st.Context(), serverTimeout)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte("hi")); err != nil {
		st.Fatal(err)
	}
	if _, data, err := ws.Read(ctx); err != nil || string(data) != "hi" {
		st.Fatalf("got %q, %v", data, err)
	}
}

func TestAcceptedRequests(t *testing.T) {
	st := startServer(t, nil)
	tests := map[string]*http.Request{
		"GET":                 st.request(http.MethodGet, "/"),
		"HEAD":                st.request(http.MethodHead, "/"),
		"POST":                st.request(http.MethodPost, "/"),
		"load by the app":     st.request(http.MethodGet, "/"),
		"load by the page":    st.request(http.MethodGet, "/"),
		"cookies of others":   st.request(http.MethodGet, "/"),
		"GET with own origin": st.request(http.MethodGet, "/"),
	}
	tests["load by the app"].Header.Set("Sec-Fetch-Site", "none")
	tests["load by the page"].Header.Set("Sec-Fetch-Site", "same-origin")
	tests["cookies of others"].AddCookie(&http.Cookie{Name: "drop_1", Value: "x"})
	tests["GET with own origin"].Header.Set("Origin", st.srv.Origin())
	for name, req := range tests {
		t.Run(name, func(t *testing.T) {
			before := st.reached.Load()
			resp, body := st.do(req)
			if resp.StatusCode != http.StatusOK || (req.Method != http.MethodHead && body != "page") {
				t.Errorf("status %d, body %q", resp.StatusCode, body)
			}
			if st.reached.Load() != before+1 {
				t.Error("the request did not reach the handler")
			}
			st.checkHeaders(resp)
		})
	}
	t.Run("WebSocket", func(t *testing.T) { st.echoes(st.dialFeed()) })
}

func TestHandlerReplacesCacheControl(t *testing.T) {
	st := startServer(t, func(s *Server) {
		s.handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		})
	})
	resp, _ := st.do(st.request(http.MethodGet, "/static/abc/app.js"))
	if got := resp.Header.Values("Cache-Control"); len(got) != 1 || !strings.Contains(got[0], "immutable") {
		t.Errorf("Cache-Control %q", got)
	}
}

// Every refusal of the requirements "Host check", "Secret of the run" and
// "Origin check" on its own: the rest of each request is right.
func TestRefusedRequests(t *testing.T) {
	st := startServer(t, nil)
	port := strconv.Itoa(st.srv.port)
	cookie := st.srv.Cookie()
	setHost := func(host string) func(*http.Request) {
		return func(r *http.Request) { r.Host = host }
	}
	setHeader := func(name string, values ...string) func(*http.Request) {
		return func(r *http.Request) { r.Header[name] = values }
	}
	wrong := strings.Repeat("0", len(cookie.Value))
	get := func() *http.Request { return st.request(http.MethodGet, "/") }
	post := func() *http.Request { return st.request(http.MethodPost, "/") }
	put := func() *http.Request { return st.request(http.MethodPut, "/") }
	options := func() *http.Request { return st.request(http.MethodOptions, "/") }

	tests := map[string]struct {
		request func() *http.Request
		change  func(*http.Request)
		status  int
	}{
		"Host: name that leads to this computer": {get, setHost("evil.example:" + port), http.StatusForbidden},
		"Host: localhost":                        {get, setHost("localhost:" + port), http.StatusForbidden},
		"Host: another port":                     {get, setHost("127.0.0.1:1"), http.StatusForbidden},
		"Host: no port":                          {get, setHost("127.0.0.1"), http.StatusForbidden},
		"Host: IPv6":                             {get, setHost("[::1]:" + port), http.StatusForbidden},

		"method: PUT":     {put, setHeader("Origin", st.srv.Origin()), http.StatusMethodNotAllowed},
		"method: OPTIONS": {options, setHeader("Origin", st.srv.Origin()), http.StatusMethodNotAllowed},

		"Origin: page on another local port, WebSocket": {st.upgrade, setHeader("Origin", "http://127.0.0.1:3000"), http.StatusForbidden},
		"Origin: WebSocket without an origin":           {st.upgrade, func(r *http.Request) { r.Header.Del("Origin") }, http.StatusForbidden},
		"Origin: POST without an origin":                {post, func(r *http.Request) { r.Header.Del("Origin") }, http.StatusForbidden},
		"Origin: foreign on GET":                        {get, setHeader("Origin", "https://evil.example"), http.StatusForbidden},
		"Origin: foreign on POST":                       {post, setHeader("Origin", "https://evil.example"), http.StatusForbidden},
		"Origin: localhost":                             {get, setHeader("Origin", "http://localhost:"+port), http.StatusForbidden},
		"Origin: https":                                 {get, setHeader("Origin", "https://127.0.0.1:"+port), http.StatusForbidden},
		"Origin: longer than ours":                      {get, setHeader("Origin", st.srv.Origin()+"0"), http.StatusForbidden},
		"Origin: null":                                  {get, setHeader("Origin", "null"), http.StatusForbidden},
		"Origin: empty":                                 {get, setHeader("Origin", ""), http.StatusForbidden},
		"Origin: ours twice":                            {get, setHeader("Origin", st.srv.Origin(), st.srv.Origin()), http.StatusForbidden},
		"Origin: ours and a foreign one":                {post, setHeader("Origin", st.srv.Origin(), "https://evil.example"), http.StatusForbidden},

		"Sec-Fetch-Site: same-site":                  {get, setHeader("Sec-Fetch-Site", "same-site"), http.StatusForbidden},
		"Sec-Fetch-Site: cross-site":                 {get, setHeader("Sec-Fetch-Site", "cross-site"), http.StatusForbidden},
		"Sec-Fetch-Site: cross-site with our Origin": {st.upgrade, setHeader("Sec-Fetch-Site", "cross-site"), http.StatusForbidden},
		"Sec-Fetch-Site: two values":                 {get, setHeader("Sec-Fetch-Site", "same-origin", "cross-site"), http.StatusForbidden},

		"cookie: missing":                    {get, setHeader("Cookie"), http.StatusUnauthorized},
		"cookie: missing for a script":       {func() *http.Request { return st.request(http.MethodGet, "/static/app.js") }, setHeader("Cookie"), http.StatusUnauthorized},
		"cookie: missing on WebSocket":       {st.upgrade, setHeader("Cookie"), http.StatusUnauthorized},
		"cookie: wrong, of the right length": {get, setHeader("Cookie", cookie.Name+"="+wrong), http.StatusUnauthorized},
		"cookie: start of the right one":     {get, setHeader("Cookie", cookie.Name+"="+cookie.Value[:63]), http.StatusUnauthorized},
		"cookie: empty":                      {get, setHeader("Cookie", cookie.Name+"="), http.StatusUnauthorized},
		"cookie: name of another port":       {get, setHeader("Cookie", "drop_1="+cookie.Value), http.StatusUnauthorized},
		"cookie: right one and a wrong one":  {get, setHeader("Cookie", cookie.Name+"="+cookie.Value+"; "+cookie.Name+"="+wrong), http.StatusUnauthorized},
		"cookie: right one twice":            {get, setHeader("Cookie", cookie.Name+"="+cookie.Value, cookie.Name+"="+cookie.Value), http.StatusUnauthorized},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			sub := &serverTest{T: t, srv: st.srv, client: st.client}
			req := tt.request()
			tt.change(req)
			sub.refused(req, tt.status)
			if n := st.reached.Load(); n != 0 {
				t.Errorf("the handler was reached %d times", n)
			}
		})
	}
}

// Requests that the client of net/http does not send.
func TestRefusedRawRequests(t *testing.T) {
	st := startServer(t, nil)
	host, port, cookie := st.srv.host, strconv.Itoa(st.srv.port), st.srv.Cookie()
	rest := "Cookie: " + cookie.Name + "=" + cookie.Value + "\r\n\r\n"
	for name, tt := range map[string]struct {
		text   string
		status int
	}{
		"whole address with a foreign Host": {"GET http://" + host + "/ HTTP/1.1\r\nHost: evil.example\r\n" + rest, http.StatusForbidden},
		"no Host in HTTP/1.0":               {"GET / HTTP/1.0\r\n" + rest, http.StatusForbidden},
		"Host with a dot after the address": {"GET / HTTP/1.1\r\nHost: 127.0.0.1.:" + port + "\r\n" + rest, http.StatusForbidden},
		"Host with a dot at the end":        {"GET / HTTP/1.1\r\nHost: " + host + ".\r\n" + rest, http.StatusForbidden},
		"OPTIONS for the whole server":      {"OPTIONS * HTTP/1.1\r\nHost: " + host + "\r\n" + rest, http.StatusMethodNotAllowed},
		"OPTIONS * with a foreign Host":     {"OPTIONS * HTTP/1.1\r\nHost: evil.example\r\n" + rest, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			resp := exchange(t, st.dial(), tt.text)
			if resp.StatusCode != tt.status {
				t.Errorf("status %d, want %d", resp.StatusCode, tt.status)
			}
		})
	}
	if n := st.reached.Load(); n != 0 {
		t.Errorf("the handler was reached %d times", n)
	}
}

// net/http refuses these itself, before the checks and without the headers of
// the policy. None may reach the handler, although the cookie is right.
func TestRequestsRefusedByNetHTTP(t *testing.T) {
	st := startServer(t, nil)
	host, cookie := "Host: "+st.srv.host+"\r\n", st.srv.Cookie()
	rest := "Cookie: " + cookie.Name + "=" + cookie.Value + "\r\n\r\n"
	for name, tt := range map[string]struct {
		text   string
		status int
	}{
		"malformed request line": {"GET /\r\n" + host + rest, http.StatusBadRequest},
		"malformed header":       {"GET / HTTP/1.1\r\n" + host + "Bad Header: x\r\n" + rest, http.StatusBadRequest},
		"no Host":                {"GET / HTTP/1.1\r\n" + rest, http.StatusBadRequest},
		"right Host twice":       {"GET / HTTP/1.1\r\n" + host + host + rest, http.StatusBadRequest},
		"right and foreign Host": {"GET / HTTP/1.1\r\n" + host + "Host: evil.example\r\n" + rest, http.StatusBadRequest},
		"unknown Expect":         {"GET / HTTP/1.1\r\n" + host + "Expect: something\r\n" + rest, http.StatusExpectationFailed},
		"unknown encoding":       {"POST / HTTP/1.1\r\n" + host + "Transfer-Encoding: gzip\r\n" + rest, http.StatusNotImplemented},
		"unknown version":        {"GET / HTTP/3.0\r\n" + host + rest, http.StatusHTTPVersionNotSupported},
		"header too large": {
			"GET / HTTP/1.1\r\n" + host + "X: " + strings.Repeat("x", http.DefaultMaxHeaderBytes+8<<10),
			http.StatusRequestHeaderFieldsTooLarge,
		},
	} {
		t.Run(name, func(t *testing.T) {
			resp := exchange(t, st.dial(), tt.text)
			if resp.StatusCode != tt.status {
				t.Errorf("status %d, want %d", resp.StatusCode, tt.status)
			}
		})
	}
	if n := st.reached.Load(); n != 0 {
		t.Errorf("the handler was reached %d times", n)
	}
}

// A refused client can neither hold its connection nor use it again.
func TestRefusedConnectionIsClosed(t *testing.T) {
	st := startServer(t, func(s *Server) {
		s.connUser = func(netip.AddrPort, netip.AddrPort) (string, error) { return "another", nil }
	})
	get := "GET / HTTP/1.1\r\nHost: " + st.srv.host + "\r\n\r\n"
	for name, text := range map[string]string{
		"five requests at once":  strings.Repeat(get, 5),
		"POST without its body":  "POST / HTTP/1.1\r\nHost: " + st.srv.host + "\r\nContent-Length: 1000\r\n\r\n",
		"POST without its chunk": "POST / HTTP/1.1\r\nHost: " + st.srv.host + "\r\nTransfer-Encoding: chunked\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			before := strings.Count(st.log.String(), "\n")
			conn := st.dial()
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.WriteString(conn, text); err != nil {
				t.Fatal(err)
			}
			answer, err := io.ReadAll(conn)
			if err != nil && !errors.Is(err, syscall.ECONNRESET) {
				t.Errorf("the connection is still open: %v", err)
			}
			if n := strings.Count(string(answer), "HTTP/1.1 403"); n != 1 {
				t.Errorf("%d answers, want 1: %q", n, answer)
			}
			if !strings.Contains(string(answer), "Connection: close\r\n") {
				t.Errorf("the answer does not end the connection: %q", answer)
			}
			if n := strings.Count(st.log.String(), "\n") - before; n != 1 {
				t.Errorf("%d lines in the log, want 1", n)
			}
		})
	}
}

func TestRefusalsInTheLogAreLimited(t *testing.T) {
	st := startServer(t, func(s *Server) {
		s.connUser = func(netip.AddrPort, netip.AddrPort) (string, error) { return "another", nil }
	})
	for range maxLoggedRefusals + 10 {
		st.refused(st.request(http.MethodGet, "/"), http.StatusForbidden)
	}
	lines := strings.Split(strings.TrimSpace(st.log.String()), "\n")
	if len(lines) != maxLoggedRefusals+1 || !strings.Contains(lines[maxLoggedRefusals-1], "reason=") ||
		!strings.Contains(lines[maxLoggedRefusals], "further refusals are not logged") {
		t.Errorf("%d lines, the last one %q", len(lines), lines[len(lines)-1])
	}
}

// Scenario "Secret of an earlier run".
func TestSecretOfAnEarlierRun(t *testing.T) {
	earlier, st := startServer(t, nil), startServer(t, nil)
	if earlier.srv.secret == st.srv.secret {
		t.Fatal("two runs have the same secret")
	}
	old := earlier.srv.Cookie()
	old.Name = st.srv.Cookie().Name // the system gave out the same port again
	req := st.request(http.MethodGet, "/")
	req.Header.Del("Cookie")
	req.AddCookie(old)
	st.refused(req, http.StatusUnauthorized)
}

func TestCookie(t *testing.T) {
	st := startServer(t, nil)
	c := st.srv.Cookie()
	if c.Name != "drop_"+strconv.Itoa(st.srv.port) || len(c.Value) != 64 {
		t.Errorf("name %q, value of %d characters", c.Name, len(c.Value))
	}
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" {
		t.Errorf("attributes of %q", c.Name)
	}
}

// Requirement "Only the user of the app": cookie, Host and Origin are right.
func TestForeignOrUnknownOwner(t *testing.T) {
	for name, tt := range map[string]struct {
		user  string
		err   error
		calls int32
	}{
		"Another user has the cookie": {user: "another", calls: 1},
		"Unknown owner":               {err: errNoOwner, calls: ownerTries},
		"Lookup fails":                {err: errors.New("denied"), calls: 1},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			st := startServer(t, func(s *Server) {
				s.connUser = func(netip.AddrPort, netip.AddrPort) (string, error) {
					calls.Add(1)
					return tt.user, tt.err
				}
			})
			st.refused(st.upgrade(), http.StatusForbidden)
			if got := calls.Load(); got != tt.calls {
				t.Errorf("%d lookups, want %d", got, tt.calls)
			}
			// The user comes before every other check.
			req := st.request(http.MethodPut, "/")
			req.Host = "evil.example"
			req.Header.Del("Cookie")
			st.refused(req, http.StatusForbidden)
			if !strings.Contains(st.log.String(), "request refused") {
				t.Error("the log does not name the refused connection")
			}
			if tt.user != "" && !strings.Contains(st.log.String(), tt.user) {
				t.Error("the log does not name the user")
			}
		})
	}
}

func TestOwnerIsLookedUpOncePerConnection(t *testing.T) {
	var calls atomic.Int32
	var client, server netip.AddrPort
	st := startServer(t, func(s *Server) {
		s.connUser = func(c, srv netip.AddrPort) (string, error) {
			// The row is missing at first.
			if calls.Add(1) < ownerTries {
				return "", errNoOwner
			}
			client, server = c, srv
			return s.appUser, nil
		}
	})
	conn := st.dial()
	cookie := st.srv.Cookie()
	for range 3 {
		resp := exchange(t, conn, "GET / HTTP/1.1\r\nHost: "+st.srv.host+"\r\nCookie: "+cookie.Name+"="+cookie.Value+"\r\n\r\n")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
	}
	if got := calls.Load(); got != ownerTries {
		t.Errorf("%d lookups, want %d", got, ownerTries)
	}
	if client.String() != conn.LocalAddr().String() || server.String() != st.srv.host {
		t.Errorf("looked up %v to %v", client, server)
	}
}

// Scenario "Another user has the ticket", and the checks that an address
// without the cookie still gets.
func TestHandleWithoutCookie(t *testing.T) {
	var foreign atomic.Bool
	var opened atomic.Int32
	st := startServer(t, func(s *Server) {
		s.connUser = func(netip.AddrPort, netip.AddrPort) (string, error) {
			if foreign.Load() {
				return "another", nil
			}
			return s.appUser, nil
		}
		s.HandleWithoutCookie("GET /open/{ticket}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			opened.Add(1)
			io.WriteString(w, r.PathValue("ticket"))
		}))
	})
	ticket := func() *http.Request {
		req := st.request(http.MethodGet, "/open/abc")
		req.Header.Del("Cookie")
		return req
	}

	foreign.Store(true)
	st.refused(ticket(), http.StatusForbidden)
	st.client.CloseIdleConnections()
	foreign.Store(false)

	req := ticket()
	req.Host = "evil.example"
	st.refused(req, http.StatusForbidden)
	req = ticket()
	req.Header.Set("Origin", "http://127.0.0.1:3000")
	st.refused(req, http.StatusForbidden)
	req = ticket()
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	st.refused(req, http.StatusForbidden)
	req = ticket()
	req.Method = http.MethodPut
	st.refused(req, http.StatusMethodNotAllowed)
	if n := opened.Load(); n != 0 {
		t.Fatalf("a refused request reached the ticket %d times", n)
	}

	resp, body := st.do(ticket())
	if resp.StatusCode != http.StatusOK || body != "abc" {
		t.Errorf("status %d, body %q", resp.StatusCode, body)
	}
	st.checkHeaders(resp)

	// Other addresses still need the cookie, whatever their spelling.
	for _, path := range []string{"/", "/open", "/open/", "/open/abc/feed", "/open/abc/../../feed", "/open/..%2ffeed/x"} {
		req := st.request(http.MethodGet, path)
		req.Header.Del("Cookie")
		st.refused(req, http.StatusUnauthorized)
	}
	if n := opened.Load(); n != 1 {
		t.Errorf("the ticket was reached %d times", n)
	}
}

// Requirement "Local address only".
func TestLocalAddressOnly(t *testing.T) {
	st := startServer(t, nil)
	port := strconv.Itoa(st.srv.port)
	if got := st.srv.listener.Addr().String(); got != "127.0.0.1:"+port {
		t.Fatalf("listening on %s", got)
	}
	if got := st.srv.Origin(); got != "http://127.0.0.1:"+port {
		t.Fatalf("origin %s", got)
	}
	addrs := []string{"::1", "127.0.0.2"}
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range interfaces {
		own, err := i.Addrs()
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range own {
			ip := a.(*net.IPNet).IP
			switch {
			case ip.IsLoopback():
			case ip.IsLinkLocalUnicast() && ip.To4() == nil:
				addrs = append(addrs, ip.String()+"%"+i.Name)
			default:
				addrs = append(addrs, ip.String())
			}
		}
	}
	for _, addr := range addrs {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(addr, port), serverTimeout)
		if err == nil {
			conn.Close()
			t.Errorf("%s accepts connections", addr)
			continue
		}
		// A system without IPv6 has no [::1].
		if !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, syscall.EADDRNOTAVAIL) {
			t.Errorf("%s: %v, want a refused connection", addr, err)
		}
	}
}

// Requirement "Cookie before the first page": the secret is in no log.
func TestSecretIsNotLogged(t *testing.T) {
	st := startServer(t, func(s *Server) {
		s.HandleWithoutCookie("GET /open/{ticket}", http.NotFoundHandler())
	})
	secret := st.srv.Cookie().Value
	st.do(st.request(http.MethodGet, "/"))
	st.do(st.request(http.MethodGet, "/open/ticket-1"))
	st.do(st.request(http.MethodPut, "/"+secret))
	for _, name := range []string{"Origin", "Sec-Fetch-Site", "Cookie"} {
		req := st.request(http.MethodGet, "/open/ticket-1/"+secret)
		req.Header.Set(name, secret)
		st.do(req)
	}
	req := st.request(http.MethodGet, "/")
	req.Host = secret
	st.do(req)
	exchange(t, st.dial(), "GET / HTTP/1.1\r\nHost: "+secret+"\r\nBad Header: "+secret+"\r\n\r\n")

	log := st.log.String()
	for _, reason := range []string{"host", "method", "origin", "cookie"} {
		if !strings.Contains(log, "reason="+reason) {
			t.Errorf("the log does not name the reason %s", reason)
		}
	}
	if strings.Contains(log, secret) || strings.Contains(log, "ticket-1") {
		t.Error("the log holds the secret or a ticket")
	}
}

func TestTimeouts(t *testing.T) {
	const short = 100 * time.Millisecond
	st := startServer(t, func(s *Server) {
		s.http.ReadHeaderTimeout = short
		s.http.IdleTimeout = short
	})
	ws := st.dialFeed()
	slow := st.dial()
	if _, err := io.WriteString(slow, "GET / HTTP/1.1\r\n"); err != nil {
		t.Fatal(err)
	}
	slow.SetReadDeadline(time.Now().Add(serverTimeout))
	if _, err := io.ReadAll(slow); err != nil {
		t.Errorf("a client that does not finish its request is not closed: %v", err)
	}
	// The WebSocket was open for longer than both limits.
	time.Sleep(short)
	st.echoes(ws)
}

func TestShutdown(t *testing.T) {
	const bound = 300 * time.Millisecond
	// shutdown ends the server and checks that it stays near the bound.
	shutdown := func(st *serverTest) {
		st.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), bound)
		defer cancel()
		start := time.Now()
		st.srv.Shutdown(ctx)
		if took := time.Since(start); took > bound+5*time.Second {
			st.Errorf("it took %v", took)
		}
		select {
		case err := <-st.served:
			if err != nil {
				st.Errorf("Serve: %v", err)
			}
		case <-time.After(serverTimeout):
			st.Error("Serve did not return")
		}
		if conn, err := net.Dial("tcp4", st.srv.host); err == nil {
			conn.Close()
			st.Error("the port still accepts connections")
		}
	}

	t.Run("request that does not end", func(t *testing.T) {
		st := startServer(t, nil)
		failed := make(chan error, 1)
		req := st.request(http.MethodGet, "/slow")
		go func() {
			resp, err := st.client.Do(req)
			if err == nil {
				resp.Body.Close()
			}
			failed <- err
		}()
		<-st.held
		shutdown(st)
		if err := <-failed; err == nil {
			t.Error("the connection was not closed")
		}
	})
	t.Run("open WebSocket", func(t *testing.T) {
		st := startServer(t, nil)
		ws := st.dialFeed()
		st.echoes(ws)
		shutdown(st)
		ctx, cancel := context.WithTimeout(t.Context(), serverTimeout)
		defer cancel()
		if _, _, err := ws.Read(ctx); err == nil || ctx.Err() != nil {
			t.Errorf("the WebSocket is still open: %v", err)
		}
	})
	t.Run("before Serve", func(t *testing.T) {
		srv, err := NewServer(http.NotFoundHandler(), slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		st := &serverTest{T: t, srv: srv, served: make(chan error, 1)}
		srv.Shutdown(t.Context())
		go func() { st.served <- srv.Serve() }()
		shutdown(st)
	})
}
