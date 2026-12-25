package signaling

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json/jsontext"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// testTimeout bounds every wait for something that must happen.
const testTimeout = 20 * time.Second

var loopback = netip.MustParseAddr("127.0.0.1")

// serverTest is a running Server on a real socket.
type serverTest struct {
	*testing.T
	srv *Server
	url string
}

// startServer runs a server until the test ends. edit changes it before the
// first request and may be nil.
func startServer(t *testing.T, opts ServerOptions, edit func(*Server)) *serverTest {
	t.Helper()
	srv := NewServer(NewHub(HubConfig{Version: "abc", ClientVersion: 7}), opts)
	if edit != nil {
		edit(srv)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		srv.Run(ctx)
	}()
	web := httptest.NewServer(srv)
	t.Cleanup(func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(testTimeout):
			t.Error("Run did not return after its context ended")
		}
		web.Close()
	})
	return &serverTest{T: t, srv: srv, url: web.URL}
}

// connsOf returns how many connections the hub counts for an address.
func (st *serverTest) connsOf(addr netip.Addr) int {
	st.srv.hub.mu.Lock()
	defer st.srv.hub.mu.Unlock()
	return st.srv.hub.conns[limiterKey(addr)]
}

// rawConn is a WebSocket connection without the behavior of Client.
type rawConn struct {
	*testing.T
	ws *websocket.Conn
}

// tryDial opens a raw connection and returns the HTTP status of the answer.
func (st *serverTest) tryDial(header http.Header, host string) (*rawConn, int) {
	st.Helper()
	ctx, cancel := context.WithTimeout(st.Context(), testTimeout)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, st.url, &websocket.DialOptions{HTTPHeader: header, Host: host})
	if resp == nil {
		st.Fatalf("dial: %v", err)
	}
	if err != nil {
		return nil, resp.StatusCode
	}
	st.Cleanup(func() { ws.CloseNow() })
	return &rawConn{T: st.T, ws: ws}, resp.StatusCode
}

func (st *serverTest) raw() *rawConn {
	st.Helper()
	c, status := st.tryDial(nil, "")
	if c == nil {
		st.Fatalf("connection refused with status %d", status)
	}
	return c
}

func (c *rawConn) send(typ websocket.MessageType, data string) {
	c.Helper()
	ctx, cancel := context.WithTimeout(c.Context(), testTimeout)
	defer cancel()
	if err := c.ws.Write(ctx, typ, []byte(data)); err != nil {
		c.Fatalf("send: %v", err)
	}
}

func (c *rawConn) sendMessage(m Message) {
	c.Helper()
	data, err := Encode(m)
	if err != nil {
		c.Fatal(err)
	}
	c.send(websocket.MessageText, string(data))
}

func (c *rawConn) read() (Message, error) {
	ctx, cancel := context.WithTimeout(c.Context(), testTimeout)
	defer cancel()
	_, data, err := c.ws.Read(ctx)
	if err != nil {
		return nil, err
	}
	return Decode(data)
}

// expectClosed reads until the connection ends and fails if the server leaves
// it open.
func (c *rawConn) expectClosed() {
	c.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		_, err := c.read()
		if time.Now().After(deadline) {
			c.Fatalf("the server did not close the connection (last error: %v)", err)
		}
		if err != nil {
			return
		}
	}
}

// receiver is a rawConn or a Client in a test.
type receiver interface {
	read() (Message, error)
}

// next returns the next message, which must be an M.
func next[M Message](t *testing.T, r receiver) M {
	t.Helper()
	m, err := r.read()
	if err != nil {
		t.Fatalf("read: %v, want %T", err, *new(M))
	}
	got, ok := m.(M)
	if !ok {
		t.Fatalf("received %#v, want %T", m, got)
	}
	return got
}

// waitFor polls until cond is true.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(testTimeout); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

// Covers "Supported client", "Client of another protocol version" and
// "v1 client" of the requirement "Version handshake".
func TestServerHandshake(t *testing.T) {
	st := startServer(t, ServerOptions{}, nil)

	t.Run("supported client", func(t *testing.T) {
		c := st.raw()
		c.send(websocket.MessageText, `{"type":"hello","v":2,"kind":"cli","version":"1","deviceId":"d1","name":"Laptop"}`)
		got := next[Welcome](t, c)
		if got.Version != "abc" || got.ClientVersion != 7 ||
			len(got.ICEServers) != 1 || got.ICEServers[0].URLs[0] != DefaultSTUNURL {
			t.Errorf("welcome = %+v", got)
		}
	})

	rejected := map[string]string{
		"another version":   `{"type":"hello","v":3,"kind":"cli","version":"1","deviceId":"d1","name":"Laptop"}`,
		"v1 announce":       `{"type":"announce","peerId":"p1"}`,
		"undecodable first": `not json`,
	}
	for name, first := range rejected {
		t.Run(name, func(t *testing.T) {
			c := st.raw()
			c.send(websocket.MessageText, first)
			if got := next[Unsupported](t, c); got.V != ProtocolVersion {
				t.Errorf("unsupported v = %d, want %d", got.V, ProtocolVersion)
			}
			c.expectClosed()
		})
	}
}

// Covers "Silent connection" of the requirement "Version handshake".
func TestServerClosesSilentConnection(t *testing.T) {
	st := startServer(t, ServerOptions{}, func(s *Server) { s.helloTimeout = 50 * time.Millisecond })
	st.raw().expectClosed()
	waitFor(t, "connection still counted", func() bool { return st.connsOf(loopback) == 0 })
}

// Covers "Unknown message type" and "Invalid JSON" of the requirement
// "Message format", and "Ping" of "Liveness". Binary frames count as text.
func TestServerPing(t *testing.T) {
	c := startServer(t, ServerOptions{}, nil).raw()
	c.sendMessage(validHello())
	next[Welcome](t, c)
	c.send(websocket.MessageText, `{"type":"somethingNew"}`)
	c.send(websocket.MessageText, `{"type":`)
	c.send(websocket.MessageText, `{"type":"ping"}`)
	next[Pong](t, c)
	c.send(websocket.MessageBinary, `{"type":"ping"}`)
	next[Pong](t, c)
}

// Covers "Dead connection" of the requirement "Liveness".
func TestServerClosesDeadConnection(t *testing.T) {
	st := startServer(t, ServerOptions{}, func(s *Server) { s.idleTimeout = 500 * time.Millisecond })
	host := st.raw()
	// Both are sent at once, so that a slow machine cannot idle in between.
	host.sendMessage(validHello())
	host.sendMessage(Host{})
	next[Welcome](t, host)
	code := next[Code](t, host)
	host.expectClosed()
	waitFor(t, "connection still counted", func() bool { return st.connsOf(loopback) == 0 })

	// The guest uses a server with the normal timeout on the same hub.
	patient := startServer(t, ServerOptions{}, func(s *Server) { s.hub = st.srv.hub })
	guest := patient.raw()
	guest.sendMessage(validHello())
	next[Welcome](t, guest)
	guest.sendMessage(Join{Code: code.Code})
	if got := next[JoinFailed](t, guest); got.Reason != JoinAway {
		t.Errorf("join of a dead host failed with %q, want %q", got.Reason, JoinAway)
	}
}

// Covers "Oversized message" of the requirement "Resource limits".
func TestServerMessageSize(t *testing.T) {
	st := startServer(t, ServerOptions{}, nil)
	message := func(size int) string {
		const head, tail = `{"type":"ping","pad":"`, `"}`
		return head + strings.Repeat("x", size-len(head)-len(tail)) + tail
	}
	c := st.raw()
	c.sendMessage(validHello())
	next[Welcome](t, c)
	c.send(websocket.MessageText, message(MaxMessageSize))
	next[Pong](t, c)

	// The server may close while the client is still writing.
	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	_ = c.ws.Write(ctx, websocket.MessageText, []byte(message(100<<10)))
	c.expectClosed()
}

// Covers "Too many connections" of the requirement "Resource limits".
func TestServerConnectionLimit(t *testing.T) {
	st := startServer(t, ServerOptions{}, nil)
	var last *rawConn
	for range MaxConnsPerAddr {
		last = st.raw()
	}
	if _, status := st.tryDial(nil, ""); status != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", status)
	}
	last.ws.CloseNow()
	waitFor(t, "closed connection still counted", func() bool {
		return st.connsOf(loopback) < MaxConnsPerAddr
	})
	st.raw()
}

// Covers "Slow reader" of the requirement "Resource limits".
func TestServerClosesSlowReader(t *testing.T) {
	st := startServer(t, ServerOptions{}, func(s *Server) { s.writeTimeout = time.Second })
	host := st.client("host")
	host.send(Host{})
	code := next[Code](t, host)
	slow := st.raw()
	slow.sendMessage(validHello())
	next[Welcome](t, slow)
	slow.sendMessage(Join{Code: code.Code})
	next[Paired](t, slow)
	next[Paired](t, host)

	// From here on slow reads nothing. The signals are large because the
	// socket buffers have to fill up before the queue does.
	ended := make(chan PeerLeft, 1)
	go func() {
		defer close(ended)
		if m, err := host.read(); err == nil {
			if left, ok := m.(PeerLeft); ok {
				ended <- left
			}
		}
	}()
	signal := Signal{Data: jsontext.Value(`"` + strings.Repeat("x", 15<<10) + `"`)}
	for deadline := time.Now().Add(3 * testTimeout); ; {
		select {
		case left, ok := <-ended:
			if !ok || left.Reason != PeerLeftByDisconnect {
				t.Fatalf("host received %+v (%v), want peerLeft disconnected", left, ok)
			}
			waitFor(t, "slow connection still open", func() bool { return st.connsOf(loopback) == 1 })
			return
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the server kept a peer that does not read")
		}
		host.send(signal)
	}
}

// Covers the requirement "Origin check".
func TestServerOrigin(t *testing.T) {
	st := startServer(t, ServerOptions{AllowedOrigins: []string{"https://extra.example"}}, nil)
	tests := []struct {
		name   string
		origin []string
		status int
	}{
		{"native client", nil, http.StatusSwitchingProtocols},
		{"same origin", []string{"https://drop.example"}, http.StatusSwitchingProtocols},
		{"configured origin", []string{"https://extra.example"}, http.StatusSwitchingProtocols},
		{"foreign origin", []string{"https://other.example"}, http.StatusForbidden},
		{"configured host with another scheme", []string{"http://extra.example"}, http.StatusForbidden},
		{"opaque origin", []string{"null"}, http.StatusForbidden},
		{"empty origin", []string{""}, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := http.Header{}
			if tt.origin != nil {
				header["Origin"] = tt.origin
			}
			if _, status := st.tryDial(header, "drop.example"); status != tt.status {
				t.Errorf("status = %d, want %d", status, tt.status)
			}
		})
	}
}

// Covers the requirement "Client address behind a proxy": a connection is
// refused once the address it counts for has no connection left.
func TestServerClientAddress(t *testing.T) {
	const header = "CF-Connecting-IP"
	tests := []struct {
		name       string
		configured string
		sent       http.Header
		counted    string
	}{
		{"header configured", header, http.Header{"Cf-Connecting-Ip": {"198.51.100.4"}}, "198.51.100.4"},
		{"header with IPv6", header, http.Header{"Cf-Connecting-Ip": {"2001:db8::1"}}, "2001:db8::1"},
		{"no header configured", "", http.Header{"X-Forwarded-For": {"198.51.100.4"}}, "127.0.0.1"},
		{"header missing", header, nil, "127.0.0.1"},
		{"header without an address", header, http.Header{"Cf-Connecting-Ip": {"unknown"}}, "127.0.0.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := startServer(t, ServerOptions{ClientIPHeader: tt.configured}, nil)
			if _, status := st.tryDial(tt.sent, ""); status != http.StatusSwitchingProtocols {
				t.Fatalf("status with free connections = %d, want 101", status)
			}
			for {
				if _, ok := st.srv.hub.Connect(netip.MustParseAddr(tt.counted)); !ok {
					break
				}
			}
			if _, status := st.tryDial(tt.sent, ""); status != http.StatusTooManyRequests {
				t.Errorf("status with no connection left for %s = %d, want 429", tt.counted, status)
			}
		})
	}
}

func TestServerSweeps(t *testing.T) {
	st := startServer(t, ServerOptions{}, func(s *Server) {
		s.sweepInterval = 10 * time.Millisecond
		s.hub.limiter.Fail(loopback, time.Now().Add(-time.Hour))
	})
	waitFor(t, "old limiter entry not removed", func() bool {
		st.srv.hub.mu.Lock()
		defer st.srv.hub.mu.Unlock()
		return st.srv.hub.limiter.Len() == 0
	})
}

// Run closes the connections when its context ends, and no connection leaves a
// goroutine behind, whichever side ended it.
func TestServerLeaksNoGoroutines(t *testing.T) {
	before := runtime.NumGoroutine()
	t.Run("connections", func(t *testing.T) {
		st := startServer(t, ServerOptions{}, nil)
		st.client("closed by the client").close()
		st.raw().ws.CloseNow()
		rejected := st.raw()
		rejected.send(websocket.MessageText, `{"type":"announce"}`)
		rejected.expectClosed()
		waitFor(t, "ended connections still counted", func() bool { return st.connsOf(loopback) == 0 })
		// These are open when the server stops.
		st.client("open")
		st.raw()
	})
	waitFor(t, "goroutines left behind", func() bool { return runtime.NumGoroutine() <= before })
}

// stallingPeer is a WebSocket client on a plain TCP connection that can stop in
// the middle of a frame. It keeps the TCP connection open until the test ends.
type stallingPeer struct {
	*testing.T
	conn net.Conn
	in   *bufio.Reader
}

func (st *serverTest) stallingPeer() *stallingPeer {
	st.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(st.url, "http://"))
	if err != nil {
		st.Fatal(err)
	}
	st.Cleanup(func() { conn.Close() })
	p := &stallingPeer{T: st.T, conn: conn, in: bufio.NewReader(conn)}
	_, err = io.WriteString(conn, "GET /ws HTTP/1.1\r\nHost: drop.example\r\n"+
		"Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\n"+
		"Sec-WebSocket-Key: AAAAAAAAAAAAAAAAAAAAAA==\r\n\r\n")
	if err != nil {
		st.Fatal(err)
	}
	resp, err := http.ReadResponse(p.in, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		st.Fatalf("upgrade: %v, %v", resp, err)
	}
	return p
}

// frame sends a text frame header that announces size bytes, then only payload.
func (p *stallingPeer) frame(size int, payload string) {
	frame := []byte{0x81, 0x80 | 127}
	frame = binary.BigEndian.AppendUint64(frame, uint64(size))
	frame = append(frame, 0, 0, 0, 0) // a mask that changes nothing
	// The server may have closed the connection already.
	_, _ = p.conn.Write(append(frame, payload...))
}

// readFrame reads one short frame. It returns "" when the connection ended.
func (p *stallingPeer) readFrame() string {
	p.Helper()
	_ = p.conn.SetReadDeadline(time.Now().Add(testTimeout))
	header := make([]byte, 2)
	if _, err := io.ReadFull(p.in, header); err != nil {
		return ""
	}
	payload := make([]byte, header[1])
	if _, err := io.ReadFull(p.in, payload); err != nil {
		p.Fatalf("frame ended early: %v", err)
	}
	return string(payload)
}

// Every connection ends in a bounded time, whatever its peer does.
func TestServerDropsStallingPeer(t *testing.T) {
	const huge = 1 << 40
	hello, err := Encode(validHello())
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		stall func(p *stallingPeer)
	}{
		{"rejected client starts a huge frame", func(p *stallingPeer) {
			p.frame(2, "{}")
			if got := p.readFrame(); !strings.Contains(got, "unsupported") {
				p.Errorf("received %q, want unsupported", got)
			}
			p.readFrame() // the end of the connection, or a close frame
			p.frame(huge, "")
		}},
		{"rejected client starts a huge frame at once", func(p *stallingPeer) {
			p.frame(2, "{}")
			p.frame(huge, "")
		}},
		{"oversized frame stalls after the limit", func(p *stallingPeer) {
			p.frame(len(hello), string(hello))
			p.frame(huge, strings.Repeat("x", MaxMessageSize+1000))
		}},
		{"oversized frame stalls after its header", func(p *stallingPeer) {
			p.frame(len(hello), string(hello))
			p.frame(huge, "")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := startServer(t, ServerOptions{}, func(s *Server) { s.idleTimeout = 500 * time.Millisecond })
			before := runtime.NumGoroutine()
			tt.stall(st.stallingPeer())
			waitFor(t, "connection still counted", func() bool { return st.connsOf(loopback) == 0 })
			waitFor(t, "goroutines left behind", func() bool { return runtime.NumGoroutine() <= before })
		})
	}
}

func TestServerRefusesAfterRun(t *testing.T) {
	srv := NewServer(NewHub(HubConfig{}), ServerOptions{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	srv.Run(ctx)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ws", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rec.Code)
	}
}
