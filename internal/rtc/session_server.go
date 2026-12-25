package rtc

import (
	"context"
	"errors"
	"sync"
	"time"

	"drop/internal/signaling"
)

const (
	// dialLimit is how long an attempt to connect to the server may take,
	// without the time that Config.Hello needs.
	dialLimit = 10 * time.Second
	// redialPause is the pause after a failed attempt, and after a connection
	// that ended sooner than this after its attempt had begun.
	redialPause = 5 * time.Second
	// aliveLimit is how long the server may take to answer the check after a
	// lost link.
	aliveLimit = signaling.PongTimeout
	// sendLimit is how long the sending of one message may take.
	sendLimit = 10 * time.Second
)

// serverConn is one attempt to connect to the signaling server, and the
// connection that comes out of it.
type serverConn struct {
	ctx     context.Context
	cancel  context.CancelFunc // ends the attempt or the connection
	out     *queue[signaling.Message]
	written chan struct{} // the writer has ended, after it sent all of a closed out
	dialed  time.Time     // when the attempt began, after Config.Hello; set before client

	client *signaling.Client // nil until the server has accepted the hello; owned by the loop
}

// connect starts an attempt to connect to the server.
func (s *Session) connect() {
	c := &serverConn{out: newQueue[signaling.Message](), written: make(chan struct{})}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	s.server = c
	s.goroutines.Go(func() {
		defer guard(s.onPanic)
		defer c.cancel()
		client, welcome, err := s.dial(c)
		if err == nil {
			s.post(func() { s.onWelcome(c, client, welcome) })
			s.runClient(c, client)
		}
		s.post(func() { s.onServerGone(c, err) })
	})
}

func (s *Session) dial(c *serverConn) (*signaling.Client, signaling.Welcome, error) {
	hello := s.cfg.Hello(c.ctx)
	c.dialed = s.clock.now()
	ctx, cancel := s.clock.withTimeout(c.ctx, dialLimit)
	defer cancel()
	return signaling.Dial(ctx, s.cfg.URL, hello)
}

// runClient hands the messages of the server to the loop until the connection
// ends, and closes it.
func (s *Session) runClient(c *serverConn, client *signaling.Client) {
	var writer sync.WaitGroup
	writer.Go(func() { s.write(c, client) })
	defer writer.Wait()
	defer client.Close()
	defer c.cancel()
	for {
		m, err := client.Receive(c.ctx)
		if err != nil {
			return
		}
		if s.cfg.onReceive != nil {
			s.cfg.onReceive(m)
		}
		s.post(func() { s.onMessage(c, m) })
	}
}

// write sends the queued messages until the queue or the connection is closed.
func (s *Session) write(c *serverConn, client *signaling.Client) {
	defer guard(s.onPanic)
	defer close(c.written)
	for {
		m, ok := c.out.pop(c.ctx)
		if !ok {
			break
		}
		ctx, cancel := s.clock.withTimeout(c.ctx, sendLimit)
		err := client.Send(ctx, m)
		cancel()
		if err != nil {
			c.cancel()
			return
		}
	}
	// The server answers a check only after it has handled the messages before
	// it. Without this, closing the connection could drop them.
	_ = client.Alive(c.ctx)
}

// connected reports whether messages can be sent to the server.
func (s *Session) connected() bool { return s.server != nil && s.server.client != nil }

// send queues a message for the server. Without a connection it does nothing.
func (s *Session) send(m signaling.Message) {
	if s.connected() {
		s.server.out.push(m)
	}
}

func (s *Session) onWelcome(c *serverConn, client *signaling.Client, welcome signaling.Welcome) {
	if s.server != c {
		return
	}
	c.client = client
	s.iceServers = welcome.ICEServers
	s.reportServer(Server{State: ServerConnected, ClientVersion: welcome.ClientVersion, Version: welcome.Version})
	s.ask()
}

// onServerGone runs when an attempt to connect has failed, with its error, and
// when a connection has ended.
func (s *Session) onServerGone(c *serverConn, dialErr error) {
	if s.server != c {
		return // given up before
	}
	if errors.Is(dialErr, signaling.ErrUnsupported) {
		s.unsupported = true
		if !s.isOpen() {
			s.finish(SessionEnded{Outcome: OutcomeServerUnsupported})
			return
		}
	}
	if !s.contacted && s.lastPeer == "" {
		s.finish(SessionEnded{Outcome: OutcomeServerUnreachable})
		return
	}
	s.forgetServer()
	switch {
	case s.unsupported:
	case c.client != nil && s.clock.now().Sub(c.dialed) >= redialPause:
		s.connect()
	default:
		// A server that drops each connection must not be dialed without a
		// pause either.
		s.redial.start(redialPause, s.connect)
	}
}

// forgetServer drops the connection to the server and the pairing with it. A
// link that is about to open can still do so.
func (s *Session) forgetServer() {
	s.server.cancel()
	s.server = nil
	s.pair, s.asking = nil, false
	s.reportServer(Server{State: ServerDisconnected})
	if s.link == nil {
		s.reportFailed(ReasonUnreachable)
	}
}

// checkServer connects again when the server does not answer. After a change of
// the network, a dead connection still looks open.
func (s *Session) checkServer() {
	if !s.connected() {
		return
	}
	c := s.server
	client := c.client
	ctx, cancel := s.clock.withTimeout(c.ctx, aliveLimit)
	s.goroutines.Go(func() {
		defer guard(s.onPanic)
		defer cancel()
		if client.Alive(ctx) == nil {
			return
		}
		s.post(func() {
			if s.server == c {
				s.forgetServer()
				s.connect()
			}
		})
	})
}

// ask sends host or join when the session needs a code or a pairing, unless the
// answer is still to come or askTimer runs.
func (s *Session) ask() {
	if !s.connected() || s.pair != nil || s.asking || s.askTimer.running() || s.guest.stopped {
		return
	}
	s.asking = true
	if s.host {
		s.send(signaling.Host{Code: s.code, Token: s.token})
	} else {
		s.send(signaling.Join{Code: s.code, Token: s.token})
	}
}

func (s *Session) onMessage(c *serverConn, m signaling.Message) {
	if s.server != c {
		return // of a connection that was given up, also replaced
	}
	// A message for the other role is ignored.
	switch m := m.(type) {
	case signaling.Code:
		if s.host {
			s.onAnswer()
			s.onCode(m)
		}
	case signaling.HostFailed:
		if s.host {
			s.onAnswer()
			s.onHostFailed()
		}
	case signaling.JoinFailed:
		if !s.host {
			s.onAnswer()
			s.onJoinFailed(m)
		}
	case signaling.Paired:
		switch {
		case s.host && m.Role == signaling.RoleHost:
			s.onGuestPaired(m)
		case !s.host && m.Role == signaling.RoleGuest:
			s.onAnswer()
			s.onHostPaired(m)
		}
	case signaling.Signal:
		s.onSignal(m)
	case signaling.PeerLeft:
		if s.pair != nil { // Otherwise it crossed a leave of this side.
			s.onPeerLeft(m.Reason)
		}
	case signaling.Replaced:
		s.finish(SessionEnded{Outcome: OutcomeReplaced})
	}
}

// onAnswer runs when the server has answered host or join.
func (s *Session) onAnswer() {
	s.asking = false
	s.contacted = true
}

// queue is a list without a limit between goroutines, of which one takes the
// items. A sender never waits.
type queue[T any] struct {
	mu      sync.Mutex
	items   []T
	closed  bool
	changed chan struct{} // receives a value after each change
}

func newQueue[T any]() *queue[T] {
	return &queue[T]{changed: make(chan struct{}, 1)}
}

func (q *queue[T]) push(item T) {
	q.mu.Lock()
	q.items = append(q.items, item)
	q.mu.Unlock()
	notify(q.changed)
}

// close makes pop return false after the last item.
func (q *queue[T]) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	notify(q.changed)
}

// pop waits for the next item. It returns false when ctx ends, or when the
// queue is closed and empty.
func (q *queue[T]) pop(ctx context.Context) (item T, ok bool) {
	for {
		q.mu.Lock()
		closed := q.closed
		if len(q.items) > 0 {
			item, q.items = q.items[0], q.items[1:]
			q.mu.Unlock()
			return item, true
		}
		q.mu.Unlock()
		if closed {
			return item, false
		}
		select {
		case <-q.changed:
		case <-ctx.Done():
			return item, false
		}
	}
}
