package transfer

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"
)

const (
	// drainLimit is how long Serve waits for its last message to be sent.
	drainLimit = 2 * time.Second
	drainCheck = 10 * time.Millisecond
	// maxControlBuffer is how many bytes may wait on the control channel. A
	// peer that lets more come together does not read it, and the link ends.
	maxControlBuffer = 64 << 20
	// busyControlBuffer is where offers and credits, which can wait, stop to
	// be sent for a controlPause.
	busyControlBuffer = 1 << 20
	controlPause      = 20 * time.Millisecond
	// progressInterval is the shortest time between two Progress events of an
	// item.
	progressInterval = 100 * time.Millisecond
)

// Reasons why Serve returned. It can also return a *VersionError or the error
// of its context.
var (
	// ErrBye means that the user of the peer ended the session.
	ErrBye = errors.New("transfer: the peer ended the session")
	// ErrLinkLost means that the link ended without a bye.
	ErrLinkLost = errors.New("transfer: link lost")
	// ErrServing means that the engine already runs another link.
	ErrServing = errors.New("transfer: the engine already has a link")
	// ErrClosed means that the engine was closed, or ended by a panic.
	ErrClosed = errors.New("transfer: engine closed")
)

// VersionError means that the first message of the peer was not a hello of
// ProtocolVersion.
type VersionError struct {
	// Version is that of the peer, or 0 when it is not known.
	Version int
}

func (e *VersionError) Error() string {
	return fmt.Sprintf("transfer: the peer has protocol version %d, want %d", e.Version, ProtocolVersion)
}

// Config configures an Engine.
type Config struct {
	// DeviceID is the identifier that the client sends to the signaling
	// server.
	DeviceID string
	// Sink stores the received files. The engine does not close it.
	Sink Sink
	// AutoDownload makes the engine pull each file when it is offered.
	AutoDownload bool
	// OnEvent receives the events in order, one call at a time. It must return
	// quickly. It may call the commands of the engine, but not Close.
	OnEvent func(Event)
	// OnPanic is called when a goroutine of the engine panics, for example to
	// restore the terminal. Without it, the panic ends the process. A panic in
	// OnEvent, the Sink or a Source counts too.
	//
	// It gets the first panic only, on the goroutine that panicked, so that
	// debug.Stack still shows the place. That goroutine then stops, and the
	// engine ends by itself: no event follows the call, not even LinkEnded,
	// Serve returns ErrClosed, and commands do nothing. Close still has to be
	// called and waits as usual, but items can stay open in the Sink. OnPanic
	// may call the commands of the engine, but must not wait for Close.
	OnPanic func(value any)

	// watch changes the configuration of the watcher of each added folder, for
	// tests.
	watch func(*WatcherConfig)
}

// Engine holds the items of both directions and transfers them over one link
// at a time. It outlives its links. All methods are safe for concurrent use.
// The commands return at once and take effect in the order of their calls.
//
// One goroutine, the loop, owns every field below the mark. Commands and the
// results of the workers reach it as functions that it runs. It neither uses
// the disk nor waits for the network: this is the work of three workers, which
// get their jobs as functions too and run them in order.
type Engine struct {
	deviceID  string
	sessionID string
	sink      Sink
	onEvent   func(Event)
	watch     func(*WatcherConfig) // nil outside of tests

	calls    chan<- func() // commands; never waits for the loop
	results  chan func()   // from the workers
	sender   chan<- func() // jobs that read sources and send frames
	receiver chan<- func() // jobs that change the sink
	lookup   chan<- func() // jobs that look at offered and at added files

	workers    sync.WaitGroup
	goroutines sync.WaitGroup  // all of them, the workers included
	done       chan struct{}   // the loop has ended
	ctx        context.Context // ends when Close begins, or with a panic
	cancel     context.CancelFunc

	onPanic   func(any) // for guard; nil without Config.OnPanic
	panicOnce sync.Once
	panicked  chan struct{} // a goroutine has panicked, so the loop ends

	frame []byte // the buffer of the send worker

	// Owned by the loop.

	autoDownload bool
	closing      bool
	conn         *connection // nil without a link
	count        int         // of the items and refusals so far, for their order
	adding       map[string]bool
	changed      map[string]string // the AddedIDs of files that are added again, by the ID of the earlier item
	own          map[string]*ownItem
	folders      map[string]*ownFolder       // the watched ones, by AddedID
	settling     map[string]bool             // the AddedIDs that offersEnd waits for
	stored       map[string]StoredFile       // the received files, by path as a watcher spells it
	received     map[string]*receivedItem    // the hidden ones too
	alike        map[Content][]*receivedItem // the files among them, in the order in which they came
	peers        map[string]string           // the last session of each device
	stopped      map[string]bool             // items that are not pulled automatically
	refused      map[Content]int             // the same for contents: stopped, declined or failed, with their order
	finishing    map[Content]chan struct{}   // the final steps that run
	ending       map[Content]chan struct{}   // the last jobs of items in the receive worker
	controlTimer <-chan time.Time
	sending      bool // the send worker has a stream

	progressed    map[string]bool // items with progress to report
	progressTimer <-chan time.Time
}

// connection is the state that belongs to one link.
type connection struct {
	link    Link
	serving context.Context // that of the caller of Serve
	opened  func(Hello)
	ended   chan error // receives the reason once
	control <-chan []byte
	frames  <-chan []byte
	ctx     context.Context // ends with the link
	cancel  context.CancelFunc
	flooded bool // too much waits on the control channel

	greeted bool // the hello of the peer has arrived
	open    bool // and the events that opened emitted are out
	peer    Hello
	offers  []*ownItem      // still to offer; nil stands for offersEnd
	known   map[string]bool // identifiers that the peer offered
	// awaited has the AddedIDs that were settling when the link opened and still
	// are.
	awaited map[string]bool
	// offersEnded is set when the offersEnd of the peer has arrived.
	offersEnded bool

	// Sending.
	pulled     []*outStream // the open streams that wait for the send worker
	lastPulled uint32       // the highest stream number so far
	sent       int64        // content bytes
	credited   int64        // content bytes, by the last credit
	ranges     []sentRange  // what was sent and not credited, in order
	waiting    *outStream   // its next content bytes wait for the window
	wanted     int64        // the number of these bytes

	// Receiving.
	streams    map[uint32]*inStream // the open ones
	begun      map[*inStream]bool   // those with content and without an end
	lastStream uint32
	arrived    int64 // content bytes
	disposed   int64 // content bytes that were stored or dropped
	reported   int64 // disposed in the last credit
}

// NewEngine returns an engine without items and starts it. The caller ends it
// with Close.
func NewEngine(cfg Config) *Engine {
	e := &Engine{
		deviceID:     cfg.DeviceID,
		sessionID:    newID(),
		sink:         cfg.Sink,
		onEvent:      cfg.OnEvent,
		watch:        cfg.watch,
		results:      make(chan func()),
		done:         make(chan struct{}),
		panicked:     make(chan struct{}),
		autoDownload: cfg.AutoDownload,
		adding:       map[string]bool{},
		changed:      map[string]string{},
		own:          map[string]*ownItem{},
		folders:      map[string]*ownFolder{},
		settling:     map[string]bool{},
		stored:       map[string]StoredFile{},
		received:     map[string]*receivedItem{},
		alike:        map[Content][]*receivedItem{},
		peers:        map[string]string{},
		stopped:      map[string]bool{},
		refused:      map[Content]int{},
		finishing:    map[Content]chan struct{}{},
		ending:       map[Content]chan struct{}{},
		progressed:   map[string]bool{},
	}
	e.ctx, e.cancel = context.WithCancel(context.Background())
	if cfg.OnPanic != nil {
		e.onPanic = func(value any) { e.reportPanic(value, cfg.OnPanic) }
	}
	calls, queue := e.newQueue()
	e.calls = calls
	e.sender = e.startWorker()
	e.receiver = e.startWorker()
	e.lookup = e.startWorker()
	e.launch(func() {
		e.workers.Wait()
		close(e.results)
	})
	e.launch(func() { e.loop(queue) })
	return e
}

// Close ends the engine and its link, stops watching the added folders, and
// waits until the files in use are closed. A final step that has begun is completed. Commands do nothing
// afterwards.
func (e *Engine) Close() {
	e.do(func() {
		e.closing = true
		e.cancel()
		e.endLink(ErrClosed)
		e.closeFolders()
		e.sender <- nil
		e.lookup <- nil
		e.endReceiver()
	})
	e.goroutines.Wait()
}

// endReceiver ends the receive worker of a closing engine, after the results of
// the final steps: one that failed has to suspend or discard its item.
func (e *Engine) endReceiver() {
	if len(e.finishing) == 0 {
		e.receiver <- nil
	}
}

// Serve runs one link until it ends and closes it. The link must be open. When
// the hello of the peer has arrived, the loop calls opened, which may be nil.
// What opened hands to Emit comes before all other events of the link but
// LinkOpened.
// Serve returns nil after Bye, and otherwise the reason why the link ended:
// ErrBye, a *VersionError, ErrLinkLost, ErrClosed, ErrServing, or the error of
// ctx. Afterwards the engine is ready for the next link.
func (e *Engine) Serve(ctx context.Context, link Link, opened func(peer Hello)) error {
	defer link.Close()
	c := &connection{
		link:    link,
		serving: ctx,
		opened:  opened,
		ended:   make(chan error, 1),
		control: link.Control(),
		frames:  link.Frames(),
		known:   map[string]bool{},
		streams: map[uint32]*inStream{},
		begun:   map[*inStream]bool{},
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	defer c.cancel()
	e.do(func() { e.startLink(c) })
	var reason error
	select {
	case reason = <-c.ended:
	case <-e.done:
		return ErrClosed
	case <-ctx.Done():
		e.do(func() {
			if e.conn == c {
				e.endLink(ctx.Err())
			}
		})
		select {
		case reason = <-c.ended:
		case <-e.done:
			return ErrClosed
		}
	}
	if _, mismatch := errors.AsType[*VersionError](reason); mismatch || reason == nil {
		drain(ctx, link)
	}
	return reason
}

// Bye tells the peer that the user ended the session, and ends the link. It
// has the effect of EndSession too.
func (e *Engine) Bye() {
	e.do(func() {
		if e.conn == nil {
			return
		}
		if e.conn.greeted {
			e.tell(Bye{})
		}
		e.endLink(nil)
	})
}

// drain waits until the queued control messages are sent, for at most
// drainLimit.
func drain(ctx context.Context, link Link) {
	ctx, cancel := context.WithTimeout(ctx, drainLimit)
	defer cancel()
	ticker := time.NewTicker(drainCheck)
	defer ticker.Stop()
	for link.ControlBuffered() > 0 {
		select {
		case <-ticker.C:
		case <-link.Done():
			return
		case <-ctx.Done():
			return
		}
	}
}

// loop runs until the workers have ended, or until a panic.
func (e *Engine) loop(calls <-chan func()) {
	defer close(e.done)
	defer e.closeFolders() // None is left but after a panic.
	for {
		var control, frames <-chan []byte
		// Between greeted and open, the messages of the peer wait.
		if c := e.conn; c != nil && c.greeted == c.open {
			control, frames = c.control, c.frames
		}
		select {
		case call := <-calls:
			if !e.closing {
				call()
			}
		case result, ok := <-e.results:
			if !ok {
				return
			}
			result()
		case message, ok := <-control:
			// The control channel tells the end of the link, because a bye can
			// still wait in it when the link has ended.
			if ok {
				e.handle(message)
			} else {
				e.endLink(ErrLinkLost)
			}
		case frame, ok := <-frames:
			if ok {
				e.onFrame(frame)
			} else {
				e.conn.frames = nil
			}
		case <-e.controlTimer:
			e.controlTimer = nil
			e.sendOffers()
			e.sendCredit(e.conn)
		case <-e.progressTimer:
			e.progressTimer = nil
			e.reportProgress()
		case <-e.panicked:
			return
		}
	}
}

// do hands a command to the loop. It returns before the loop has run it, so an
// event function that waits for the caller of a command cannot block both.
func (e *Engine) do(command func()) {
	select {
	case e.calls <- command:
	case <-e.done:
	}
}

// newQueue returns a channel without a limit: what is sent on in arrives on out
// in the same order, and a sender never waits for the receiver.
func (e *Engine) newQueue() (in chan<- func(), out <-chan func()) {
	input, output := make(chan func()), make(chan func())
	e.launch(func() {
		var queue []func()
		for {
			var first func()
			var ready chan<- func()
			if len(queue) > 0 {
				first, ready = queue[0], output
			}
			select {
			case f := <-input:
				queue = append(queue, f)
			case ready <- first:
				queue[0] = nil
				queue = queue[1:]
			case <-e.done:
				return
			}
		}
	})
	return input, output
}

// startWorker starts a goroutine that runs jobs in order until it gets nil. A
// job gives its result to hand.
func (e *Engine) startWorker() chan<- func() {
	jobs, queue := e.newQueue()
	e.workers.Go(func() {
		defer guard(e.onPanic)
		for {
			select {
			case job := <-queue:
				if job == nil {
					return
				}
				job()
			case <-e.done: // after a panic
				return
			}
		}
	})
	return jobs
}

// hand makes the loop run the result of a job. It returns false when the loop
// has ended, which happens before the end of the workers only by a panic.
func (e *Engine) hand(result func()) bool {
	select {
	case e.results <- result:
		return true
	case <-e.done:
		return false
	}
}

func (e *Engine) startLink(c *connection) {
	if e.conn != nil {
		c.ended <- ErrServing
		return
	}
	e.conn = c
	e.tell(Hello{V: ProtocolVersion, DeviceID: e.deviceID, SessionID: e.sessionID})
}

// endLink forgets the link and leaves the items ready for the next one, which
// can belong to a later session.
func (e *Engine) endLink(reason error) {
	c := e.conn
	if c == nil {
		return
	}
	e.conn = nil
	c.cancel()
	c.pulled = nil
	if c.greeted {
		e.onEvent(LinkEnded{})
	}
	sessionOver := reason == nil || reason == ErrBye
	for _, item := range inOrder(e.own) {
		if item.stream != nil {
			e.closeOut(item)
			e.setOwnState(item, StateOffered, "")
		}
	}
	for _, item := range inOrder(e.received) {
		switch {
		case item.state == "":
			e.forget(item) // not shown yet
		case item.stream != nil && item.stream.finishing == nil:
			e.closeIn(item.stream, false)
			item.waiting = true
			if !sessionOver {
				e.setReceivedState(item, StateInterrupted, "")
			}
		}
	}
	if sessionOver {
		e.endSession()
	}
	c.ended <- reason
}

// tell queues a message for the peer, if there is a link.
func (e *Engine) tell(m Message) {
	c := e.conn
	if c == nil || c.flooded {
		return
	}
	if c.link.ControlBuffered() > maxControlBuffer {
		// The callers still use the link, so it ends after them.
		c.flooded = true
		e.do(func() {
			if e.conn == c {
				e.endLink(ErrLinkLost)
			}
		})
		return
	}
	// Names, texts and pulls have limits that keep every message short enough.
	if data, err := Encode(m); err == nil {
		// An error means that the link has ended, which the loop learns from
		// the control channel.
		_ = c.link.SendControl(data)
	}
}

// controlBusy reports whether messages that can wait have to. The loop then
// tries again after a pause.
func (e *Engine) controlBusy() bool {
	if e.conn.link.ControlBuffered() <= busyControlBuffer {
		return false
	}
	if e.controlTimer == nil {
		e.controlTimer = time.After(controlPause)
	}
	return true
}

// handle takes a control message of the peer.
func (e *Engine) handle(data []byte) {
	m, err := Decode(data)
	if !e.conn.open {
		hello, _ := m.(Hello)
		if hello.V != ProtocolVersion {
			e.endLink(&VersionError{Version: hello.V})
			return
		}
		e.openLink(hello)
		return
	}
	if err != nil {
		return
	}
	switch m := m.(type) {
	case FileOffer:
		e.onFileOffer(m)
	case TextOffer:
		e.onTextOffer(m)
	case OffersEnd:
		e.onOffersEnd()
	case Withdraw:
		e.onWithdraw(m)
	case Pull:
		e.onPull(m)
	case Credit:
		e.onCredit(m)
	case Ack:
		e.onAnswer(m.ID, StateDelivered)
	case Decline:
		e.onAnswer(m.ID, StateDeclined)
	case Stop:
		e.onStop(m)
	case Fail:
		if item := e.offered(m.ID); item != nil {
			e.onOwnFail(item, m)
		} else {
			e.onReceivedFail(m)
		}
	case Bye:
		e.endLink(ErrBye)
	}
}

// markProgress makes the loop report the progress of an item with the next
// tick. There are ticks only while something moves.
func (e *Engine) markProgress(id string) {
	e.progressed[id] = true
	if e.progressTimer == nil {
		e.progressTimer = time.After(progressInterval)
	}
}

func (e *Engine) reportProgress() {
	for id := range e.progressed {
		if item := e.own[id]; item != nil && item.stream != nil {
			e.onEvent(Progress{ID: id, Own: true, Bytes: item.stream.offset + item.stream.credited, Size: item.content.Size})
		}
		if item := e.received[id]; item != nil && item.stream != nil {
			e.onEvent(Progress{ID: id, Bytes: item.stream.offset + item.stream.stored, Size: item.content.Size})
		}
	}
	clear(e.progressed)
}

// nextOrder numbers the items and refusals in the order in which they came.
func (e *Engine) nextOrder() int {
	e.count++
	return e.count
}

// inOrder returns the items of a map in the order in which they came.
func inOrder[T interface{ position() int }](items map[string]T) []T {
	return slices.SortedFunc(maps.Values(items), func(a, b T) int {
		return cmp.Compare(a.position(), b.position())
	})
}

// newID returns a random identifier for an item, an added path or a session.
func newID() string {
	id := make([]byte, IDLength/2)
	rand.Read(id)
	return hex.EncodeToString(id)
}
