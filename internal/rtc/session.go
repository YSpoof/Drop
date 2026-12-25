package rtc

import (
	"context"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"drop/internal/signaling"
	"drop/internal/transfer"
)

const (
	// disconnectLimit is how long a link may stay disconnected.
	disconnectLimit = 5 * time.Second
	// byeLimit is how long the end of a session waits for the link to deliver
	// its last messages and for the server to take leave and unhost. After a
	// leave of the peer, it is also how long a link that is about to open may
	// take for the hello.
	byeLimit = 2 * time.Second
	// maxLinks bounds the WebRTC connections of a session, together with those
	// that are still closing. Without it, a peer that sends many offers could
	// use up the sockets of this computer.
	maxLinks = 4
)

// Config configures a session.
type Config struct {
	// URL is the signaling endpoint, such as "wss://drop.example/ws".
	URL string
	// Engine transfers the items over the links of the session, and its OnEvent
	// also gets the events of the session. It outlives the session, which does
	// not close it. Close it only after Done.
	Engine *transfer.Engine
	// Hello returns the values for the next connection to the signaling server.
	// It is called for each attempt, on a goroutine of its own, and may take a
	// moment, for example to ask for the public address. It must return when
	// ctx ends. DeviceID must be the one of the engine.
	Hello func(ctx context.Context) signaling.Hello
	// OnPanic is called when a goroutine of the session panics, for example to
	// restore the terminal. Without it, the panic ends the process.
	//
	// It gets the first panic only, on the goroutine that panicked, so that
	// debug.Stack still shows the place. That goroutine then stops, and the
	// session ends as if its user had called End, unless it was ending already.
	//
	// Once OnPanic is called, the session emits only SessionEnded. OnEvent of the
	// engine can also still get events that the session emitted before, and those
	// of the engine itself, such as the end of the link and of its transfers.
	// OnPanic may call End, but must not wait for Done, which can wait for the
	// return of OnPanic.
	//
	// Panics on goroutines that pion starts for itself cannot be caught, except
	// in the callbacks of this package. Those of the engine are not reported here.
	OnPanic func(value any)

	// Tests change the fields below.

	clock clock
	tune  func(*webrtc.SettingEngine)
	// onLink gets each new link, and onReceive each message of the server, on
	// the goroutine that works with it.
	onLink    func(*Link)
	onReceive func(signaling.Message)
}

// Kept is what a client keeps of a session to restore it in a later run.
type Kept struct {
	// Role is signaling.RoleHost or signaling.RoleGuest.
	Role string
	// Code and Token are those of the last signaling.Code of a host, or the
	// joined code and the token of the last signaling.Paired of a guest.
	Code  string
	Token string
	// PeerID is the device identifier of the peer of the last open link, or
	// empty when there was none.
	PeerID string
}

// Session pairs this client with a peer through the signaling server, and keeps
// a link to that peer on which the engine runs. It ends by itself or by End, and
// its last event is SessionEnded.
//
// One goroutine, the loop, owns every field below the mark. Everything that
// happens reaches it as a function that it runs: messages of the server, results
// of links, timers and End. The loop never waits for any of their goroutines, so
// these may wait for the loop.
type Session struct {
	cfg        Config
	clock      clock
	calls      chan func()
	ending     chan struct{} // the loop takes no more calls
	onPanic    func(any)     // for guard; nil without Config.OnPanic
	panicOnce  sync.Once
	panicked   chan struct{} // a goroutine has panicked, so the session ends
	done       chan struct{}
	goroutines sync.WaitGroup
	links      chan struct{} // holds a value for each WebRTC connection
	serving    chan struct{} // holds a value while the engine serves a link

	// Owned by the loop.

	host  bool
	code  string // of the host, or the one the guest joins
	token string // proves being the host of code, or its guest

	end    *SessionEnded // set when the session has to end
	byUser bool          // the user of this side ended it

	server      *serverConn // nil between two attempts to connect
	serverState string      // of the last Server event
	redial      timer
	iceServers  []signaling.ICEServer
	contacted   bool // the server has answered a host or a join
	unsupported bool // the server must not be contacted again

	pair     *signaling.Paired // nil while not paired
	asking   bool              // the answer to host or join is still to come
	askTimer timer             // runs while host or join has to wait

	link      *attempt  // nil without one; open or not
	linkLimit timer     // ends an attempt that does not open
	lastPeer  string    // device identifier of the last open link, or empty
	shown     LinkState // the last LinkState event

	tick timer // runs while there is a link or the reconnect time counts

	shownCode string // of the last Code event of a host

	guest guestState
}

// StartHost starts the session of a host, which gets a code from the server and
// waits for a guest.
func StartHost(cfg Config) *Session {
	return Restore(cfg, Kept{Role: signaling.RoleHost})
}

// StartGuest starts the session of a guest, which joins the host of code.
func StartGuest(cfg Config, code string) *Session {
	return Restore(cfg, Kept{Role: signaling.RoleGuest, Code: code})
}

// Restore starts a session that goes on where an earlier one stopped. With a
// kept peer it counts as one that has just lost its link to this peer.
func Restore(cfg Config, kept Kept) *Session {
	if cfg.clock.now == nil {
		cfg.clock = systemClock
	}
	s := &Session{
		cfg:      cfg,
		clock:    cfg.clock,
		calls:    make(chan func()),
		ending:   make(chan struct{}),
		panicked: make(chan struct{}),
		done:     make(chan struct{}),
		links:    make(chan struct{}, maxLinks),
		serving:  make(chan struct{}, 1),
		host:     kept.Role == signaling.RoleHost,
		code:     kept.Code,
		token:    kept.Token,
		lastPeer: kept.PeerID,
	}
	for _, t := range s.timers() {
		t.s = s
	}
	if cfg.OnPanic != nil {
		s.onPanic = s.reportPanic
	}
	go s.loop()
	return s
}

// End ends the session for the user of this side, tells the peer and the server,
// and returns before that is done. It may be called from OnEvent of the engine.
func (s *Session) End() {
	// The loop can be busy, and the caller must not wait for it.
	go func() {
		defer guard(s.onPanic)
		s.post(s.endByUser)
	}()
}

func (s *Session) endByUser() {
	s.byUser = true
	s.finish(SessionEnded{Outcome: OutcomeEnded})
}

// reportPanic ends the session and hands its first panic to the client.
func (s *Session) reportPanic(value any) {
	s.panicOnce.Do(func() {
		close(s.panicked)
		<-s.ending // No event of the loop follows the report.
		s.cfg.OnPanic(value)
	})
}

// Done is closed when the session has released everything it used and has given
// the event SessionEnded to the engine, which hands it out before it closes.
func (s *Session) Done() <-chan struct{} { return s.done }

func (s *Session) timers() []*timer {
	return []*timer{&s.redial, &s.askTimer, &s.linkLimit, &s.guest.openLimit, &s.tick}
}

// loop runs the session and then releases everything. A panic ends only the
// step in which it occurs.
func (s *Session) loop() {
	defer close(s.done)
	for _, step := range []func(){s.run, s.sayGoodbye, s.release, s.emitEnd} {
		func() {
			defer guard(s.onPanic)
			step()
		}()
	}
}

// run handles the calls until one of them calls finish, or until a panic.
func (s *Session) run() {
	defer close(s.ending) // The report of a panic waits for it.
	if s.lastPeer != "" {
		s.report(LinkState{State: LinkReconnecting, DeviceID: s.lastPeer})
		if !s.host {
			s.startCounting()
		}
	}
	s.connect()
	for s.end == nil {
		select {
		case call := <-s.calls:
			call()
		case <-s.panicked:
			return
		}
	}
}

// post makes the loop run call, and returns when the loop has taken it. After
// the end of the session it does nothing.
func (s *Session) post(call func()) {
	select {
	case s.calls <- call:
	case <-s.ending:
	}
}

// finish makes the loop end the session after the current call.
func (s *Session) finish(end SessionEnded) {
	s.end = &end
}

// sayGoodbye gives the last messages to the peer and to the server, and waits
// for a moment until they are out.
func (s *Session) sayGoodbye() {
	if s.end == nil { // after a panic
		s.endByUser()
	}
	for _, t := range s.timers() {
		t.stop()
	}
	var last []<-chan struct{} // closed when the last messages are out
	if s.isOpen() && s.end.Outcome == OutcomeEnded {
		if s.byUser {
			s.cfg.Engine.Bye()
		}
		// When the peer has left, its last messages may still wait in the link.
		last = append(last, s.link.gone)
	}
	// The server gets its messages before the wait for the link, which can be
	// stalled. The client may exit during that wait.
	if s.connected() && s.end.Outcome != OutcomeReplaced {
		s.takeLeave()
		s.server.out.close()
		last = append(last, s.server.written)
	}
	s.wait(last, byeLimit)
}

// release ends the link and the connection to the server, and waits until all
// goroutines are gone.
func (s *Session) release() {
	s.dropLink()
	if s.server != nil {
		s.server.cancel()
	}
	s.goroutines.Wait()
}

func (s *Session) emitEnd() {
	s.cfg.Engine.EndSession()
	s.cfg.Engine.Emit(*s.end)
}

// takeLeave queues the last messages for the server.
func (s *Session) takeLeave() {
	// To the host, leave means that the user of the guest ended the session.
	if s.pair != nil && (s.host || s.byUser) {
		s.send(signaling.Leave{})
	}
	if s.host {
		s.send(signaling.Unhost{})
	}
}

// wait waits until all of ended are closed, for at most limit.
func (s *Session) wait(ended []<-chan struct{}, limit time.Duration) {
	ctx, cancel := s.clock.withTimeout(context.Background(), limit)
	defer cancel()
	for _, e := range ended {
		select {
		case <-e:
		case <-ctx.Done():
			return
		}
	}
}

// report emits a LinkState event, unless it repeats the last one.
func (s *Session) report(state LinkState) {
	if state != s.shown {
		s.shown = state
		s.cfg.Engine.Emit(state)
	}
}

func (s *Session) reportServer(event Server) {
	if event.State == ServerConnected || event.State != s.serverState {
		s.serverState = event.State
		s.cfg.Engine.Emit(event)
	}
}
