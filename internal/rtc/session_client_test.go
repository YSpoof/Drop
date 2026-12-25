package rtc

import (
	"context"
	"fmt"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"drop/internal/signaling"
	"drop/internal/transfer"
)

// fakeClock is the time of one session. It goes on only by advance and sleep.
type fakeClock struct {
	mu      sync.Mutex
	wall    time.Time
	elapsed time.Duration // without sleep, for the timers
	timers  []*fakeTimer
	settle  func() // returns when the session has handled what was posted
}

type fakeTimer struct {
	at    time.Duration
	f     func()
	limit time.Duration // of withTimeout, or 0
}

func (c *fakeClock) clock() clock {
	return clock{
		now: func() time.Time {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.wall
		},
		running: func() time.Duration {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.elapsed
		},
		afterFunc: func(d time.Duration, f func()) func() { return c.add(d, f, 0) },
		withTimeout: func(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(parent)
			stop := c.add(d, cancel, d)
			return ctx, func() {
				stop()
				cancel()
			}
		},
	}
}

func (c *fakeClock) add(d time.Duration, f func(), limit time.Duration) (stop func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{at: c.elapsed + d, f: f, limit: limit}
	c.timers = append(c.timers, t)
	return func() { c.remove(t) }
}

// remove reports whether the timer was still there.
func (c *fakeClock) remove(t *fakeTimer) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.Index(c.timers, t)
	if i >= 0 {
		c.timers = slices.Delete(c.timers, i, i+1)
	}
	return i >= 0
}

// limit returns the running withTimeout of this length, or nil.
func (c *fakeClock) limit(d time.Duration) *fakeTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.timers {
		if t.limit == d {
			return t
		}
	}
	return nil
}

// due returns the first timer that ends until end, or nil. It leaves out the
// time limits.
func (c *fakeClock) due(end time.Duration) *fakeTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	var first *fakeTimer
	for _, t := range c.timers {
		if t.limit == 0 && t.at <= end && (first == nil || t.at < first.at) {
			first = t
		}
	}
	return first
}

// advance lets time pass and runs what is due. A call with a time limit counts as
// one that is answered in time, however long the computer takes for it: only
// expire ends it.
func (c *fakeClock) advance(d time.Duration) {
	c.settle()
	c.mu.Lock()
	end := c.elapsed + d
	c.mu.Unlock()
	for {
		t := c.due(end)
		if t == nil {
			c.pass(end)
			return
		}
		if c.remove(t) {
			c.pass(t.at)
			t.f()
		}
		c.settle()
	}
}

func (c *fakeClock) pass(to time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wall = c.wall.Add(max(0, to-c.elapsed))
	c.elapsed = max(c.elapsed, to)
}

// sleep moves the wall clock alone, as the sleep of a computer or a change by
// its user does.
func (c *fakeClock) sleep(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wall = c.wall.Add(d)
}

// stop lets time pass in which the process is stopped. What was due runs with
// the next advance.
func (c *fakeClock) stop(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wall = c.wall.Add(d)
	c.elapsed += d
}

// testClient is one device with an engine, its download directory and the
// sessions it runs one after the other.
type testClient struct {
	t      *testing.T
	srv    *testServer
	device string
	dir    string
	engine *transfer.Engine

	*fakeClock // of the current session
	session    *Session
	blocked    atomic.Bool           // new links find no path
	onHello    func(context.Context) // runs in each Config.Hello
	onNewLink  func()                // runs before each WebRTC connection
	change     func(*Config)         // changes what run starts, unless nil

	mu     sync.Mutex
	name   string
	events []any            // of the current session, not taken yet
	all    []transfer.Event // of the engine and all sessions
}

func (srv *testServer) client(device string) *testClient {
	srv.t.Helper()
	c := &testClient{t: srv.t, srv: srv, device: device, name: device + "'s name", dir: srv.t.TempDir()}
	sink, err := transfer.NewFileSink(c.dir, time.Now())
	if err != nil {
		srv.t.Fatal(err)
	}
	c.engine = transfer.NewEngine(transfer.Config{
		DeviceID: device, Sink: sink, AutoDownload: true,
		OnEvent: func(e transfer.Event) {
			if call, ok := e.(func()); ok {
				call()
				return
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			switch e := e.(type) {
			case chan struct{}: // of expectNothing
				close(e)
				return
			case Server, Code, JoinFailed, LinkState, SessionEnded:
				c.events = append(c.events, e)
			}
			c.all = append(c.all, e)
		},
	})
	srv.t.Cleanup(func() {
		if c.session != nil {
			c.session.End()
			c.waitDone()
		}
		c.engine.Close()
		if err := sink.Close(); err != nil {
			srv.t.Error(err)
		}
	})
	return c
}

// run starts a session. An earlier one must have ended.
func (c *testClient) run(kept Kept) {
	c.fakeClock = &fakeClock{wall: time.Unix(1_800_000_000, 0)}
	cfg := Config{
		URL:    "ws://" + c.srv.addr,
		Engine: c.engine,
		Hello: func(ctx context.Context) signaling.Hello {
			if c.onHello != nil {
				c.onHello(ctx)
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			return signaling.Hello{Kind: signaling.KindCLI, Version: "1", DeviceID: c.device, Name: c.name}
		},
		clock: c.fakeClock.clock(),
		tune: func(s *webrtc.SettingEngine) {
			if c.onNewLink != nil {
				c.onNewLink()
			}
			// With all interfaces of a developer's computer, pion takes seconds.
			s.SetInterfaceFilter(func(name string) bool { return name == "lo" })
			if c.blocked.Load() {
				s.SetIPFilter(func(net.IP) bool { return false })
			}
		},
	}
	if c.change != nil {
		c.change(&cfg)
	}
	s := Restore(cfg, kept)
	c.session = s
	c.settle = func() { s.post(func() {}) }
}

// host starts a new host and returns its code.
func (c *testClient) host() (code string) {
	c.t.Helper()
	c.run(Kept{Role: signaling.RoleHost})
	c.expect(serverUp)
	return c.next().(Code).Code
}

func (c *testClient) join(code string) {
	c.run(Kept{Role: signaling.RoleGuest, Code: code})
}

// expire waits for a call with the time limit d, and lets time pass until the
// limit is over.
func (c *testClient) expire(d time.Duration) {
	c.t.Helper()
	var t *fakeTimer
	eventually(c.t, "call with a time limit", func() bool {
		t = c.limit(d)
		return t != nil
	})
	c.advance(max(0, t.at-c.elapsed))
	if !c.remove(t) {
		c.t.Fatalf("%s: the call was answered within %v", c.device, d)
	}
	t.f()
	c.settle()
}

// holdEngine keeps the loop of the engine in OnEvent until release is called.
func (c *testClient) holdEngine() (release func()) {
	held, released := make(chan struct{}), make(chan struct{})
	c.engine.Emit(func() {
		close(held)
		<-released
	})
	<-held
	return func() { close(released) }
}

// kept returns what a client would keep of the current session.
func (c *testClient) kept() (kept Kept) {
	c.do(func(s *Session) {
		kept = Kept{Role: signaling.RoleGuest, Code: s.code, Token: s.token, PeerID: s.lastPeer}
		if s.host {
			kept.Role = signaling.RoleHost
		}
	})
	return kept
}

// do runs f in the loop of the session.
func (c *testClient) do(f func(s *Session)) {
	c.session.post(func() { f(c.session) })
	c.settle()
}

// breakLink closes the link without a bye. Both sides see a lost link.
func (c *testClient) breakLink() {
	c.do(func(s *Session) { s.link.cancel() })
}

func (c *testClient) setName(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.name = name
}

// next takes the next event of the session.
func (c *testClient) next() (e any) {
	c.t.Helper()
	eventually(c.t, "next event of "+c.device, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if len(c.events) == 0 {
			return false
		}
		e, c.events = c.events[0], c.events[1:]
		return true
	})
	return e
}

// expect takes the next events and compares them.
func (c *testClient) expect(want ...any) {
	c.t.Helper()
	for i, w := range want {
		if got := c.next(); got != w {
			c.t.Fatalf("%s: event %d is %#v, want %#v", c.device, i, got, w)
		}
	}
}

// skipTo takes events until want.
func (c *testClient) skipTo(want any) {
	c.t.Helper()
	for c.next() != want {
	}
}

// expectNothing fails when there is an event that was not taken.
func (c *testClient) expectNothing() {
	c.t.Helper()
	c.settle()
	handedOut := make(chan struct{})
	c.engine.Emit(handedOut)
	<-handedOut
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.events) > 0 {
		c.t.Fatalf("%s: unexpected events %#v", c.device, c.events)
	}
}

// expectEnd takes the last event and waits until the session is gone.
func (c *testClient) expectEnd(want SessionEnded) {
	c.t.Helper()
	c.expect(want)
	c.waitDone()
	c.expectNothing()
}

func (c *testClient) waitDone() {
	c.t.Helper()
	select {
	case <-c.session.Done():
	case <-time.After(testTimeout / 2):
		c.t.Fatalf("the session of %s does not end", c.device)
	}
}

// Events that many tests expect.
var (
	serverUp   = Server{State: ServerConnected, ClientVersion: 7, Version: "test"}
	serverDown = Server{State: ServerDisconnected}
)

// peerState returns a state whose peer is c.
func (c *testClient) peerState(state LinkState) LinkState {
	state.DeviceID, state.PeerName = c.device, c.name
	return state
}

func (c *testClient) connecting() LinkState {
	return c.peerState(LinkState{State: LinkConnecting})
}

func (c *testClient) reconnecting() LinkState {
	return c.peerState(LinkState{State: LinkReconnecting})
}

func (c *testClient) connected(known string) LinkState {
	return c.peerState(LinkState{State: LinkConnected, Peer: known})
}

func (c *testClient) waiting(reason string) LinkState {
	return c.peerState(LinkState{State: LinkWaiting, Reason: reason})
}

// startSession connects a new host and a new guest.
func startSession(t *testing.T, srv *testServer) (host, guest *testClient) {
	t.Helper()
	host, guest = srv.client("host"), srv.client("guest")
	guest.join(host.host())
	host.expect(guest.connecting(), guest.connected(transfer.PeerNew))
	guest.expect(serverUp, host.connecting(), host.connected(transfer.PeerNew))
	// From now on a lost connection to the server is dialed at once.
	host.advance(redialPause)
	guest.advance(redialPause)
	return host, guest
}

var textCount atomic.Int64

// checkLink verifies that both engines receive from each other.
func checkLink(t *testing.T, a, b *testClient) {
	t.Helper()
	for _, side := range [][2]*testClient{{a, b}, {b, a}} {
		text := fmt.Sprintf("text %d", textCount.Add(1))
		if _, err := side[0].engine.AddText(text); err != nil {
			t.Fatal(err)
		}
		side[1].waitItem(func(e transfer.Event) bool {
			offer, ok := e.(transfer.OfferReceived)
			return ok && offer.Text == text
		})
	}
}

// waitItem waits for an event of the engine.
func (c *testClient) waitItem(match func(transfer.Event) bool) {
	c.t.Helper()
	eventually(c.t, "engine event of "+c.device, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return slices.ContainsFunc(c.all, match)
	})
}

// rawPeer is a scripted client: a signaling connection and links without an
// engine or a session.
type rawPeer struct {
	t        *testing.T
	client   *signaling.Client
	messages chan signaling.Message // without signal
	signals  chan Negotiation
	pumps    sync.WaitGroup
	ended    chan struct{}
}

func (srv *testServer) raw(device string) *rawPeer {
	srv.t.Helper()
	client, _, err := signaling.Dial(testContext(srv.t), "ws://"+srv.addr,
		signaling.Hello{Kind: signaling.KindCLI, DeviceID: device, Name: device + "'s name"})
	if err != nil {
		srv.t.Fatal(err)
	}
	p := &rawPeer{
		t: srv.t, client: client,
		messages: make(chan signaling.Message, 1000), signals: make(chan Negotiation, 1000), ended: make(chan struct{}),
	}
	p.pumps.Go(func() {
		for {
			m, err := client.Receive(context.Background())
			if err != nil {
				return
			}
			if signal, ok := m.(signaling.Signal); ok {
				n, err := Decode(signal.Data)
				if err != nil {
					p.t.Error(err)
					return
				}
				p.signals <- n
			} else {
				p.messages <- m
			}
		}
	})
	srv.t.Cleanup(func() {
		close(p.ended)
		p.close()
		p.pumps.Wait()
	})
	return p
}

func (p *rawPeer) close() { _ = p.client.Close() }

func (p *rawPeer) send(m signaling.Message) {
	p.t.Helper()
	if err := p.client.Send(testContext(p.t), m); err != nil {
		p.t.Fatal(err)
	}
}

// rawNext takes the next message, which must be of type T.
func rawNext[T signaling.Message](p *rawPeer) (message T) {
	p.t.Helper()
	select {
	case m := <-p.messages:
		message, ok := m.(T)
		if !ok {
			p.t.Fatalf("scripted peer received %#v", m)
		}
		return message
	case <-time.After(testTimeout / 2):
		p.t.Fatal("scripted peer received nothing")
	}
	return message
}

// newLink creates a link that negotiates through the server.
func (p *rawPeer) newLink(id string, guest bool) *Link {
	p.t.Helper()
	l := newTestLink(p.t, LinkConfig{
		ID: id, Guest: guest,
		Send: func(n Negotiation) {
			if data, err := Encode(n); err == nil {
				_ = p.client.Send(context.Background(), signaling.Signal{Data: data})
			}
		},
		tune: func(s *webrtc.SettingEngine) {
			s.SetInterfaceFilter(func(name string) bool { return name == "lo" })
		},
	})
	p.pumps.Go(func() {
		for {
			select {
			case n := <-p.signals:
				_ = l.Negotiate(n)
			case <-l.Done():
				return
			case <-p.ended:
				return
			}
		}
	})
	return l
}

// offer opens a link as the guest.
func (p *rawPeer) offer() *Link {
	p.t.Helper()
	l := p.newLink(NewLinkID(), true)
	waitOpen(p.t, l)
	return l
}

// answer waits for an offer and opens the link as the host.
func (p *rawPeer) answer() *Link {
	p.t.Helper()
	select {
	case n := <-p.signals:
		l := p.newLink(n.LinkID(), false)
		if err := l.Negotiate(n); err != nil {
			p.t.Fatal(err)
		}
		waitOpen(p.t, l)
		return l
	case <-time.After(testTimeout / 2):
		p.t.Fatal("scripted peer received no offer")
	}
	return nil
}

func sendControl(t *testing.T, l *Link, messages ...transfer.Message) {
	t.Helper()
	for _, m := range messages {
		data, err := transfer.Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.SendControl(data); err != nil {
			t.Fatal(err)
		}
	}
}

func peerHello(device string) transfer.Hello {
	return transfer.Hello{V: transfer.ProtocolVersion, DeviceID: device, SessionID: "00112233445566778899aabbccddeeff"}
}

// peer returns a state about a scripted peer.
func (c *testClient) peer(device, state, reason string) LinkState {
	return LinkState{State: state, DeviceID: device, PeerName: device + "'s name", Reason: reason}
}
