package rtc

import (
	"bytes"
	"context"
	"encoding/binary"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"drop/internal/signaling"
)

// testServer is a real signaling server on a fixed port. It can be stopped and
// started again, cut off without closing its sockets, and it records what the
// clients send.
type testServer struct {
	t       *testing.T
	addr    string
	ice     []signaling.ICEServer
	endWork func() // nil while stopped

	mu       sync.Mutex
	hub      *signaling.Hub
	conns    []*testConn
	silent   bool          // new connections get no answer
	reject   bool          // each hello is answered with unsupported
	gate     chan struct{} // unless nil, new connections are served after its close
	received []receivedMessage
}

type receivedMessage struct {
	device  string
	message signaling.Message
}

// startServer runs a server until the end of the test. Its clients use no STUN
// server unless ice is given.
func startServer(t *testing.T, ice ...signaling.ICEServer) *testServer {
	t.Helper()
	checkGoroutines(t)
	if len(ice) == 0 {
		// An empty list would make the hub use its default server.
		ice = []signaling.ICEServer{{URLs: []string{}}}
	}
	srv := &testServer{t: t, addr: "127.0.0.1:0", ice: ice}
	srv.forget(0)
	srv.start()
	t.Cleanup(func() {
		srv.stop()
		for _, c := range srv.conns {
			c.Conn.Close()
		}
		http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	})
	return srv
}

// forget replaces the hub with a new one, which knows no codes. The seed decides
// which code its first host gets.
func (srv *testServer) forget(seed byte) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.hub = signaling.NewHub(signaling.HubConfig{
		Version: "test", ClientVersion: 7, ICEServers: srv.ice, Rand: rand.NewChaCha8([32]byte{seed}),
	})
}

func (srv *testServer) start() {
	srv.t.Helper()
	listener, err := net.Listen("tcp", srv.addr)
	if err != nil {
		srv.t.Fatal(err)
	}
	srv.addr = listener.Addr().String()
	server := signaling.NewServer(srv.hub, signaling.ServerOptions{})
	web := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.mu.Lock()
		reject, gate := srv.reject, srv.gate
		srv.mu.Unlock()
		if gate != nil {
			<-gate
		}
		if !reject {
			server.ServeHTTP(w, r)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_, _, _ = ws.Read(r.Context())
		_ = ws.Write(r.Context(), websocket.MessageText, []byte(`{"type":"unsupported","v":3}`))
	})}
	ctx, cancel := context.WithCancel(context.Background())
	var running sync.WaitGroup
	running.Go(func() { server.Run(ctx) })
	running.Go(func() { _ = web.Serve(testListener{listener, srv}) })
	srv.endWork = func() {
		cancel()
		web.Close()
		running.Wait()
	}
}

// stop closes the port and all connections.
func (srv *testServer) stop() {
	if srv.endWork != nil {
		srv.endWork()
		srv.endWork = nil
	}
}

func (srv *testServer) set(field *bool, value bool) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	*field = value
}

// freeze cuts the current connections of a device off. Neither side notices.
func (srv *testServer) freeze(device string) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for _, c := range srv.conns {
		if c.device == device {
			c.frozen = true
		}
	}
}

// cut closes the current connections of a device.
func (srv *testServer) cut(device string) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for _, c := range srv.conns {
		if c.device == device {
			c.Conn.Close()
		}
	}
}

// cutOff closes the connections of a device, whose next attempt to connect gets
// no answer.
func (srv *testServer) cutOff(device string) {
	srv.t.Helper()
	srv.set(&srv.silent, true)
	n := srv.dials()
	srv.cut(device)
	eventually(srv.t, "new attempt to connect", func() bool { return srv.dials() > n })
	srv.set(&srv.silent, false)
}

// dials returns the number of connections that all clients have opened.
func (srv *testServer) dials() int {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return len(srv.conns)
}

// expireCodes lets the time pass after which reserved codes become free.
func (srv *testServer) expireCodes() {
	srv.hub.Sweep(time.Now().Add(signaling.ReservationTime + time.Minute))
}

// takeAllCodes makes other hosts hold every free code. The returned function
// frees one of them.
func (srv *testServer) takeAllCodes() (freeOne func()) {
	now := time.Now()
	var last *signaling.Conn
	for i := range 10_000 {
		addr := [16]byte{0x20, 1}
		binary.BigEndian.PutUint32(addr[4:], uint32(i))
		c, _ := srv.hub.Connect(netip.AddrFrom16(addr))
		srv.hub.Handle(c, signaling.Hello{V: 2, Kind: signaling.KindCLI, DeviceID: "filler"}, now)
		srv.hub.Handle(c, signaling.Host{}, now)
		<-c.Outgoing()
		if m, _ := signaling.Decode(<-c.Outgoing()); m == (signaling.HostFailed{Reason: signaling.HostUnavailable}) {
			break
		}
		last = c
	}
	return func() { srv.hub.Handle(last, signaling.Unhost{}, time.Now()) }
}

// sent returns the messages of type T that a device has sent, in order.
func sent[T signaling.Message](srv *testServer, device string) []T {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	var found []T
	for _, r := range srv.received {
		if m, ok := r.message.(T); ok && r.device == device {
			found = append(found, m)
		}
	}
	return found
}

// waitSent waits until a device has sent n messages of type T, and fails when it
// has sent more.
func waitSent[T signaling.Message](t *testing.T, srv *testServer, device string, n int) []T {
	t.Helper()
	eventually(t, "messages of "+device, func() bool { return len(sent[T](srv, device)) >= n })
	return expectSent[T](t, srv, device, n)
}

func expectSent[T signaling.Message](t *testing.T, srv *testServer, device string, n int) []T {
	t.Helper()
	got := sent[T](srv, device)
	if len(got) != n {
		t.Fatalf("%s sent %d messages %+v, want %d", device, len(got), got, n)
	}
	return got
}

// descriptions returns the link identifiers of the offers or answers that a
// device has sent.
func (srv *testServer) descriptions(device string) []string {
	var ids []string
	for _, m := range sent[signaling.Signal](srv, device) {
		if n, err := Decode(m.Data); err == nil {
			if d, ok := n.(Description); ok {
				ids = append(ids, d.Link)
			}
		}
	}
	return ids
}

// eventually waits for something that other goroutines do.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(testTimeout / 2); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

type testListener struct {
	net.Listener
	srv *testServer
}

func (l testListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.srv.mu.Lock()
	defer l.srv.mu.Unlock()
	c := &testConn{Conn: conn, srv: l.srv, closed: make(chan struct{}), frozen: l.srv.silent}
	l.srv.conns = append(l.srv.conns, c)
	return c, nil
}

// testConn is the server side of a connection. The mutex of the server guards
// its fields.
type testConn struct {
	net.Conn
	srv     *testServer
	closed  chan struct{} // the server has closed it
	closing sync.Once
	frozen  bool
	device  string // known after the hello
	stream  []byte // received and not parsed yet
	framed  bool   // the HTTP request is over
}

func (c *testConn) isFrozen() bool {
	c.srv.mu.Lock()
	defer c.srv.mu.Unlock()
	return c.frozen
}

func (c *testConn) Read(p []byte) (int, error) {
	for {
		n, err := c.Conn.Read(p)
		c.srv.mu.Lock()
		frozen := c.frozen
		if !frozen {
			c.record(p[:n])
		}
		c.srv.mu.Unlock()
		if !frozen {
			return n, err
		}
		if err != nil {
			// The server does not notice that the client has closed the socket.
			<-c.closed
			return 0, err
		}
	}
}

func (c *testConn) Write(p []byte) (int, error) {
	if c.isFrozen() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

// Close keeps the socket of a frozen connection open, as if the end could not
// reach the client. The deadline ends a waiting Read.
func (c *testConn) Close() error {
	c.closing.Do(func() { close(c.closed) })
	if c.isFrozen() {
		return c.Conn.SetReadDeadline(time.Now())
	}
	return c.Conn.Close()
}

// record parses the WebSocket frames of the client.
func (c *testConn) record(p []byte) {
	c.stream = append(c.stream, p...)
	if !c.framed {
		_, rest, found := bytes.Cut(c.stream, []byte("\r\n\r\n"))
		if !found {
			return
		}
		c.stream, c.framed = rest, true
	}
	for {
		s := c.stream
		if len(s) < 2 {
			return
		}
		header, size := 2, int(s[1]&0x7f)
		if size == 126 {
			if len(s) < 4 {
				return
			}
			header, size = 4, int(binary.BigEndian.Uint16(s[2:]))
		}
		if len(s) < header+4+size {
			return
		}
		mask := s[header : header+4]
		payload := bytes.Clone(s[header+4 : header+4+size])
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
		c.stream = s[header+4+size:]
		if s[0]&0x0f != 1 { // not a text message
			continue
		}
		m, err := signaling.Decode(payload)
		if err != nil {
			c.srv.t.Errorf("client sent %q: %v", payload, err)
			continue
		}
		if hello, ok := m.(signaling.Hello); ok {
			c.device = hello.DeviceID
		}
		c.srv.received = append(c.srv.received, receivedMessage{c.device, m})
	}
}
