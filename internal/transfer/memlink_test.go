package transfer

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

var errMemLinkEnded = errors.New("memory link has ended")

// memLink is one end of an in-memory link. ctrl and data carry what this end
// sends, so a test controls the delay and the order of both on their own.
type memLink struct {
	ctrl, data *memPipe
	peer       *memLink
	frameSize  int
	// SendFrame waits while more than high bytes are buffered, until low are
	// left.
	high, low int
	backlog   int // counts as buffered control messages
	done      chan struct{}
	end       func()
}

// newMemLinks returns the two ends of a link with a delay in each direction.
func newMemLinks(delay time.Duration) (a, b *memLink) {
	done := make(chan struct{})
	end := sync.OnceFunc(func() { close(done) })
	newEnd := func() *memLink {
		return &memLink{
			ctrl: newMemPipe(delay, done), data: newMemPipe(delay, done),
			frameSize: DefaultFrameSize, high: 4 << 20, low: 1 << 20,
			done: done, end: end,
		}
	}
	a, b = newEnd(), newEnd()
	a.peer, b.peer = b, a
	return a, b
}

func (l *memLink) SendControl(message []byte) error { return l.ctrl.send(message) }
func (l *memLink) ControlBuffered() int             { return l.backlog + l.ctrl.buffered() }
func (l *memLink) FrameSize() int                   { return l.frameSize }
func (l *memLink) Control() <-chan []byte           { return l.peer.ctrl.out }
func (l *memLink) Frames() <-chan []byte            { return l.peer.data.out }
func (l *memLink) Done() <-chan struct{}            { return l.done }

func (l *memLink) SendFrame(ctx context.Context, frame []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.data.buffered() > l.high {
		for l.data.buffered() > l.low {
			select {
			case <-l.data.taken:
			case <-l.done:
				return errMemLinkEnded
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return l.data.send(frame)
}

// Close ends both ends at once. What the peer has not taken yet is lost, so it
// also stands for the sudden loss of a link.
func (l *memLink) Close() error {
	l.end()
	return nil
}

// memPipe carries the messages of one channel in one direction.
type memPipe struct {
	out   chan []byte
	done  <-chan struct{}
	wake  chan struct{} // the queue or held has changed
	taken chan struct{} // the peer took a message

	mu    sync.Mutex // guards the fields below
	delay time.Duration
	held  bool
	queue []memPacket
	bytes int
}

type memPacket struct {
	data []byte
	due  time.Time
}

func newMemPipe(delay time.Duration, done <-chan struct{}) *memPipe {
	p := &memPipe{
		out: make(chan []byte), done: done, delay: delay,
		wake: make(chan struct{}, 1), taken: make(chan struct{}, 1),
	}
	go p.run()
	return p
}

func (p *memPipe) send(data []byte) error {
	select {
	case <-p.done:
		return errMemLinkEnded
	default:
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = append(p.queue, memPacket{bytes.Clone(data), time.Now().Add(p.delay)})
	p.bytes += len(data)
	signal(p.wake)
	return nil
}

func (p *memPipe) buffered() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bytes
}

// hold keeps back what is not delivered yet, until release.
func (p *memPipe) hold()    { p.setHeld(true) }
func (p *memPipe) release() { p.setHeld(false) }

// setDelay changes the delay of the messages that follow.
func (p *memPipe) setDelay(delay time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.delay = delay
}

func (p *memPipe) setHeld(held bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.held = held
	signal(p.wake)
}

func (p *memPipe) run() {
	defer close(p.out)
	for {
		packet, ok := p.head()
		var due <-chan time.Time
		var out chan<- []byte
		switch wait := time.Until(packet.due); {
		case !ok:
		case wait > 0:
			due = time.After(wait)
		default:
			out = p.out
		}
		select {
		case out <- packet.data:
			p.pop()
		case <-due:
		case <-p.wake:
		case <-p.done:
			return
		}
	}
}

func (p *memPipe) head() (memPacket, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.held || len(p.queue) == 0 {
		return memPacket{}, false
	}
	return p.queue[0], true
}

func (p *memPipe) pop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.bytes -= len(p.queue[0].data)
	p.queue[0] = memPacket{}
	p.queue = p.queue[1:]
	signal(p.taken)
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func TestMemLinkBothWays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const delay = 25 * time.Millisecond
		a, b := newMemLinks(delay)
		defer a.Close()
		start := time.Now()
		for _, l := range []*memLink{a, b} {
			if err := l.SendControl([]byte("message")); err != nil {
				t.Fatal(err)
			}
			if err := l.SendFrame(t.Context(), []byte("frame")); err != nil {
				t.Fatal(err)
			}
		}
		for _, l := range []*memLink{a, b} {
			if got := string(<-l.Control()); got != "message" {
				t.Errorf("control message %q", got)
			}
			if got := string(<-l.Frames()); got != "frame" {
				t.Errorf("frame %q", got)
			}
		}
		if took := time.Since(start); took != delay {
			t.Errorf("delivered after %v, want %v", took, delay)
		}
	})
}

// Frames arrive after a control message that was sent later.
func TestMemLinkFramesAfterLaterControl(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := newMemLinks(0)
		defer a.Close()
		a.data.hold()
		if err := a.SendFrame(t.Context(), []byte("first")); err != nil {
			t.Fatal(err)
		}
		if err := a.SendControl([]byte("second")); err != nil {
			t.Fatal(err)
		}
		if got := string(<-b.Control()); got != "second" {
			t.Errorf("control message %q", got)
		}
		synctest.Wait()
		select {
		case frame := <-b.Frames():
			t.Errorf("frame %q was not held back", frame)
		default:
		}
		a.data.release()
		if got := string(<-b.Frames()); got != "first" {
			t.Errorf("frame %q", got)
		}
	})
}

func TestMemLinkFullBuffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := newMemLinks(0)
		defer a.Close()
		a.high, a.low = 10, 5
		sent := make(chan error, 5)
		ctx, cancel := context.WithCancel(t.Context())
		send := func() { sent <- a.SendFrame(ctx, make([]byte, 6)) }
		send()
		send()
		go send()
		synctest.Wait()
		if len(sent) != 2 {
			t.Fatalf("%d frames sent with a full buffer, want 2", len(sent))
		}
		<-b.Frames()
		synctest.Wait()
		if len(sent) != 2 {
			t.Fatal("SendFrame returned before the buffer fell to the low mark")
		}
		<-b.Frames()
		synctest.Wait()
		if len(sent) != 3 {
			t.Fatal("SendFrame still waits with an empty buffer")
		}
		send()
		go send()
		synctest.Wait()
		cancel()
		for range 4 {
			<-sent
		}
		if err := <-sent; !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled SendFrame returned %v", err)
		}
	})
}

func TestMemLinkSuddenLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := newMemLinks(time.Second)
		if err := a.SendControl([]byte("lost")); err != nil {
			t.Fatal(err)
		}
		b.Close()
		for _, l := range []*memLink{a, b} {
			<-l.Done()
			if message, open := <-l.Control(); open {
				t.Errorf("received %q after the loss", message)
			}
			if _, open := <-l.Frames(); open {
				t.Error("received a frame after the loss")
			}
			if l.SendControl(nil) == nil || l.SendFrame(t.Context(), nil) == nil {
				t.Error("sent on a lost link")
			}
		}
	})
}
