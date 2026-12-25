package signaling

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// testClient is a Client whose failures end the test.
type testClient struct {
	*testing.T
	*Client
}

func (st *serverTest) client(name string) *testClient {
	st.Helper()
	return st.clientWith(name, &Client{pingInterval: PingInterval, pongTimeout: PongTimeout})
}

// clientWith connects a Client that has only its durations set.
func (st *serverTest) clientWith(name string, c *Client) *testClient {
	st.Helper()
	// Cancelled on return: the context must not outlive the handshake.
	ctx, cancel := context.WithTimeout(st.Context(), testTimeout)
	defer cancel()
	hello := validHello()
	hello.Name = name
	welcome, err := c.dial(ctx, st.url, hello)
	if err != nil {
		st.Fatalf("dial: %v", err)
	}
	if welcome.Version != "abc" {
		st.Errorf("welcome = %+v", welcome)
	}
	st.Cleanup(func() { c.Close() })
	return &testClient{T: st.T, Client: c}
}

func (c *testClient) send(m Message) {
	c.Helper()
	ctx, cancel := context.WithTimeout(c.Context(), testTimeout)
	defer cancel()
	if err := c.Send(ctx, m); err != nil {
		c.Fatal(err)
	}
}

func (c *testClient) read() (Message, error) {
	ctx, cancel := context.WithTimeout(c.Context(), testTimeout)
	defer cancel()
	return c.Receive(ctx)
}

func (c *testClient) close() {
	c.Helper()
	if err := c.Close(); err != nil {
		c.Errorf("close: %v", err)
	}
}

// Covers "Successful join", "Relay", "Guest leaves" and "Host connection
// drops" from end to end.
func TestClientsPairAndSignal(t *testing.T) {
	st := startServer(t, ServerOptions{}, nil)
	host, guest := st.client("host"), st.client("guest")
	host.send(Host{})
	code := next[Code](t, host)

	pair := func() {
		t.Helper()
		guest.send(Join{Code: code.Code})
		if got := next[Paired](t, host); got.Role != RoleHost || got.Peer.Name != "guest" {
			t.Errorf("host received %+v", got)
		}
		if got := next[Paired](t, guest); got.Role != RoleGuest || got.Peer.Name != "host" {
			t.Errorf("guest received %+v", got)
		}
	}
	pair()

	relay := func(from, to *testClient) {
		t.Helper()
		const count = 20
		data := func(i int) string { return fmt.Sprintf(`{"type":"candidate", "candidate":{"a":%d}}`, i) }
		for i := range count {
			from.send(Signal{Data: jsontext.Value(data(i))})
		}
		for i := range count {
			if got := next[Signal](t, to); string(got.Data) != data(i) {
				t.Fatalf("signal %d carries %s, want %s", i, got.Data, data(i))
			}
		}
	}
	relay(guest, host)
	relay(host, guest)

	guest.send(Leave{})
	if got := next[PeerLeft](t, host); got.Reason != PeerLeftByLeave {
		t.Errorf("host received %+v", got)
	}

	pair()
	host.close()
	if got := next[PeerLeft](t, guest); got.Reason != PeerLeftByDisconnect {
		t.Errorf("guest received %+v", got)
	}
}

// The hello has an invalid device identifier, which the server rejects like
// another protocol version.
func TestDialUnsupported(t *testing.T) {
	st := startServer(t, ServerOptions{}, nil)
	hello := validHello()
	hello.DeviceID = "not valid"
	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	c, _, err := Dial(ctx, st.url, hello)
	if !errors.Is(err, ErrUnsupported) || c != nil {
		t.Errorf("Dial = %v, %v, want ErrUnsupported", c, err)
	}
}

func TestDialEndsWithContext(t *testing.T) {
	// This server upgrades the connection and never answers the hello.
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ws, err := websocket.Accept(w, r, nil); err == nil {
			<-ws.CloseRead(context.Background()).Done()
		}
	}))
	defer web.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, _, err := Dial(ctx, web.URL, validHello()); err == nil {
		t.Error("Dial succeeded without a welcome")
	}
}

// The pings keep a client connected that sends nothing else, and Receive does
// not return the answers.
func TestClientPings(t *testing.T) {
	const idle = 500 * time.Millisecond
	st := startServer(t, ServerOptions{}, func(s *Server) { s.idleTimeout = idle })
	c := st.clientWith("quiet", &Client{pingInterval: idle / 10, pongTimeout: idle})
	received := make(chan error, 1)
	go func() {
		m, err := c.read()
		if err == nil {
			err = fmt.Errorf("received %#v", m)
		}
		received <- err
	}()
	select {
	case err := <-received:
		t.Fatalf("Receive returned within three idle periods: %v", err)
	case <-time.After(3 * idle):
	}
	c.close()
	<-received
}

// stalledServer returns the URL of a server that completes the handshake, then
// keeps the socket open and neither reads nor writes.
func stalledServer(t *testing.T) string {
	release := make(chan struct{})
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_, _, _ = ws.Read(context.Background())
		_ = ws.Write(context.Background(), websocket.MessageText,
			[]byte(`{"type":"welcome","version":"x","clientVersion":1,"iceServers":[]}`))
		<-release
	}))
	t.Cleanup(func() {
		close(release)
		web.Close()
	})
	return web.URL
}

func TestClientAlive(t *testing.T) {
	st := startServer(t, ServerOptions{}, nil)
	c := st.client("connected")
	go c.Receive(context.Background())
	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	if err := c.Alive(ctx); err != nil {
		t.Errorf("Alive with a server that answers: %v", err)
	}
}

func TestClientAliveStalledServer(t *testing.T) {
	url := stalledServer(t)
	dialCtx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	c, _, err := Dial(dialCtx, url, validHello())
	if err != nil {
		t.Fatal(err)
	}
	defer c.ws.CloseNow() // Close would wait for the server
	go c.Receive(context.Background())

	const limit = 200 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	began := time.Now()
	if err := c.Alive(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Alive with a stalled server: %v, want the deadline", err)
	}
	if took := time.Since(began); took > limit+2*time.Second {
		t.Errorf("Alive took %v with a limit of %v", took, limit)
	}
}

func TestClientDetectsSilentServer(t *testing.T) {
	const interval, timeout = 100 * time.Millisecond, 200 * time.Millisecond
	url := stalledServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	c := &Client{pingInterval: interval, pongTimeout: timeout}
	if _, err := c.dial(ctx, url, validHello()); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	began := time.Now()
	if _, err := c.Receive(ctx); !errors.Is(err, ErrServerSilent) {
		t.Errorf("pending Receive: %v, want ErrServerSilent", err)
	}
	// The second is slack for a busy machine.
	if took := time.Since(began); took > interval+timeout+time.Second {
		t.Errorf("a silent server was noticed after %v, want %v", took, interval+timeout)
	}
	if _, err := c.Receive(ctx); !errors.Is(err, ErrServerSilent) {
		t.Errorf("later Receive: %v, want ErrServerSilent", err)
	}
}

// A caller that is busy between two calls of Receive does not make a server
// that answers look silent.
func TestClientWithoutReceiveStaysConnected(t *testing.T) {
	st := startServer(t, ServerOptions{}, nil)
	c := st.clientWith("busy", &Client{pingInterval: 20 * time.Millisecond, pongTimeout: 50 * time.Millisecond})
	time.Sleep(300 * time.Millisecond)
	c.send(Host{})
	next[Code](t, c)
}

func TestClientReceiveSkipsUnknownFrames(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := context.Background()
		_, _, _ = ws.Read(ctx)
		for _, frame := range []string{
			`{"type":"welcome","version":"x","clientVersion":1,"iceServers":[]}`,
			`{"type":"somethingNew"}`, `not json`, `{"type":"pong"}`,
			`{"type":"peerLeft","reason":"left"}`,
		} {
			_ = ws.Write(ctx, websocket.MessageText, []byte(frame))
		}
		ws.Close(websocket.StatusGoingAway, "")
	}))
	defer web.Close()
	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	c, _, err := Dial(ctx, web.URL, validHello())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if m, err := c.Receive(ctx); err != nil || m != (PeerLeft{Reason: PeerLeftByLeave}) {
		t.Errorf("Receive = %#v, %v, want peerLeft", m, err)
	}
	if _, err := c.Receive(ctx); websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Errorf("Receive after the server closed: %v, want its close error", err)
	}
	c.Close()
	if _, err := c.Receive(ctx); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Receive after Close: %v, want net.ErrClosed", err)
	}
}
