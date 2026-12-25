package rtc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"drop/internal/transfer"
)

const (
	testTimeout = 2 * time.Minute
	// openTimeout is the time after which a guest gives up a link. Links usually
	// open in less than 0.1 seconds, but the race detector makes the checks of
	// pion so slow that they can take several seconds.
	openTimeout = 30 * time.Second
)

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	t.Cleanup(cancel)
	return ctx
}

// checkGoroutines fails the test when goroutines are left after all cleanups
// that were registered later.
func checkGoroutines(t *testing.T) {
	t.Helper()
	before := runtime.NumGoroutine()
	t.Cleanup(func() {
		deadline := time.Now().Add(10 * time.Second)
		for runtime.NumGoroutine() > before {
			if time.Now().After(deadline) {
				stacks := make([]byte, 1<<20)
				stacks = stacks[:runtime.Stack(stacks, true)]
				t.Errorf("%d goroutines before, %d after:\n%s", before, runtime.NumGoroutine(), stacks)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

// outbox records what one link sends.
type outbox struct {
	mu       sync.Mutex
	messages []Negotiation
	added    chan struct{} // Capacity 1.
}

func newOutbox() *outbox { return &outbox{added: make(chan struct{}, 1)} }

func (o *outbox) send(n Negotiation) {
	o.mu.Lock()
	o.messages = append(o.messages, n)
	o.mu.Unlock()
	notify(o.added)
}

func (o *outbox) all() []Negotiation {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.messages)
}

// checkOrder verifies that the description came first and only once.
func (o *outbox) checkOrder(t *testing.T, side string) {
	t.Helper()
	for i, n := range o.all() {
		if _, ok := n.(Description); ok != (i == 0) {
			t.Errorf("%s: message %d is a %T", side, i, n)
		}
	}
}

// relay passes the messages of an outbox to the peer in their wire form until
// stop is closed.
func relay(t *testing.T, from *outbox, to *Link, stop <-chan struct{}, edit func(webrtc.SDPType, string) string) {
	next := 0
	for {
		for _, n := range from.all()[next:] {
			next++
			if d, ok := n.(Description); ok && edit != nil {
				d.Description.SDP = edit(d.Description.Type, d.Description.SDP)
				n = d
			}
			deliver(t, n, to)
		}
		select {
		case <-from.added:
		case <-stop:
			return
		}
	}
}

func deliver(t *testing.T, n Negotiation, to *Link) {
	t.Helper()
	data, err := Encode(n)
	if err != nil {
		t.Error(err)
		return
	}
	decoded, err := Decode(data)
	if err != nil {
		t.Errorf("%v in %s", err, data)
		return
	}
	if err := to.Negotiate(decoded); err != nil && to.Err() == nil {
		t.Error(err)
	}
}

// newTestLink creates a link that is closed at the end of the test.
func newTestLink(t *testing.T, cfg LinkConfig) *Link {
	t.Helper()
	if cfg.DisconnectLimit == 0 {
		cfg.DisconnectLimit = 5 * time.Second
	}
	l, err := NewLink(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeInTime(t, l) })
	return l
}

func closeInTime(t *testing.T, l *Link) {
	t.Helper()
	closed := make(chan error, 1)
	go func() { closed <- l.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Errorf("Close: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("Close hangs")
	}
}

// connect opens a guest and a host link that negotiate with each other.
func connect(t *testing.T, guestCfg, hostCfg LinkConfig) (guest, host *Link) {
	t.Helper()
	return connectEdited(t, guestCfg, hostCfg, nil)
}

// connectEdited is connect with the SDP of each side changed on its way to the
// other side.
func connectEdited(t *testing.T, guestCfg, hostCfg LinkConfig, edit func(webrtc.SDPType, string) string) (guest, host *Link) {
	t.Helper()
	checkGoroutines(t)
	fromGuest, fromHost := newOutbox(), newOutbox()
	stop := make(chan struct{})
	var relays sync.WaitGroup
	t.Cleanup(func() {
		close(stop)
		relays.Wait()
		fromGuest.checkOrder(t, "guest")
		fromHost.checkOrder(t, "host")
	})

	id := NewLinkID()
	hostCfg.ID, hostCfg.Send = id, fromHost.send
	guestCfg.ID, guestCfg.Send, guestCfg.Guest = id, fromGuest.send, true
	host = newTestLink(t, hostCfg)
	guest = newTestLink(t, guestCfg)
	relays.Go(func() { relay(t, fromGuest, host, stop, edit) })
	relays.Go(func() { relay(t, fromHost, guest, stop, edit) })
	waitOpen(t, guest, host)
	return guest, host
}

func waitOpen(t *testing.T, links ...*Link) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), openTimeout)
	defer cancel()
	for _, l := range links {
		if err := l.Open(ctx); err != nil {
			t.Fatalf("Open: %v", err)
		}
	}
}

func waitEnd(t *testing.T, l *Link, want error, limit time.Duration) {
	t.Helper()
	select {
	case <-l.Done():
	case <-time.After(limit):
		t.Fatalf("link did not end within %v", limit)
	}
	if !errors.Is(l.Err(), want) {
		t.Errorf("link ended with %v, want %v", l.Err(), want)
	}
}

func receive(t *testing.T, from <-chan []byte) []byte {
	t.Helper()
	select {
	case m, ok := <-from:
		if !ok {
			t.Fatal("link ended while a message was expected")
		}
		return m
	case <-time.After(testTimeout):
		t.Fatal("no message arrived")
	}
	return nil
}

// waitAcknowledged waits until the peer has all control messages of l.
func waitAcknowledged(t *testing.T, l *Link) {
	t.Helper()
	for deadline := time.Now().Add(testTimeout); l.ControlBuffered() > 0; {
		if time.Now().After(deadline) {
			t.Fatalf("ControlBuffered stays at %d", l.ControlBuffered())
		}
		time.Sleep(time.Millisecond)
	}
}

// waitBlocked waits until SendFrame of l waits for the buffer: only its waiting
// loop takes values from low.
func waitBlocked(t *testing.T, l *Link) {
	t.Helper()
	notify(l.low)
	for deadline := time.Now().Add(testTimeout); len(l.low) > 0; {
		if time.Now().After(deadline) {
			t.Fatal("SendFrame does not wait")
		}
		time.Sleep(time.Millisecond)
	}
}

// testFrame returns a frame that starts with its number.
func testFrame(number, size int) []byte {
	frame := bytes.Repeat([]byte{byte(number)}, size)
	binary.BigEndian.PutUint32(frame, uint32(number))
	return frame
}

func TestLinkChannels(t *testing.T) {
	guest, host := connect(t, LinkConfig{}, LinkConfig{})
	for side, l := range map[string]*Link{"guest": guest, "host": host} {
		for label, c := range map[string]*channel{"ctrl": &l.ctrl, "data": &l.data} {
			dc := c.dc
			if dc.Label() != label || !dc.Ordered() || dc.MaxRetransmits() != nil || dc.MaxPacketLifeTime() != nil {
				t.Errorf("%s: channel %q instead of %q, ordered %v, limits %v %v", side,
					dc.Label(), label, dc.Ordered(), dc.MaxRetransmits(), dc.MaxPacketLifeTime())
			}
		}
		if l.FrameSize() != 262144 {
			t.Errorf("%s: FrameSize = %d", side, l.FrameSize())
		}
		if err := l.Err(); err != nil {
			t.Errorf("%s: Err = %v on an open link", side, err)
		}
	}
}

func TestLinkClosesUnknownChannels(t *testing.T) {
	guest, host := connect(t, LinkConfig{}, LinkConfig{})
	for _, label := range []string{"extra", "data"} {
		dc, err := guest.pc.CreateDataChannel(label, nil)
		if err != nil {
			t.Fatal(err)
		}
		closed := make(chan error, 1)
		dc.OnOpen(func() {
			raw, err := dc.Detach()
			if err == nil {
				_, err = raw.Read(make([]byte, 16))
			}
			closed <- err
		})
		select {
		case err := <-closed:
			if err == nil {
				t.Errorf("channel %q delivered a message", label)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("second channel %q stays open", label)
		}
	}

	if err := guest.SendControl([]byte("c")); err != nil {
		t.Fatal(err)
	}
	if err := guest.SendFrame(testContext(t), []byte("d")); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, host.Control()); string(got) != "c" {
		t.Errorf("control message %q", got)
	}
	if got := receive(t, host.Frames()); string(got) != "d" {
		t.Errorf("frame %q", got)
	}
}

func TestLinkMessagesInOrder(t *testing.T) {
	const controls = 2000
	sizes := []int{4, 1000, 65535, 65536, 262144, 5, 262144}
	guest, host := connect(t, LinkConfig{}, LinkConfig{})
	ctx := testContext(t)

	var senders sync.WaitGroup
	defer senders.Wait()
	for _, l := range []*Link{guest, host} {
		senders.Go(func() {
			for i := range controls {
				if err := l.SendControl(fmt.Appendf(nil, `{"n":%d}`, i)); err != nil {
					t.Error(err)
					return
				}
			}
		})
		senders.Go(func() {
			for i, size := range sizes {
				if err := l.SendFrame(ctx, testFrame(i, size)); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	for side, l := range map[string]*Link{"guest": guest, "host": host} {
		for i := range controls {
			if got, want := string(receive(t, l.Control())), fmt.Sprintf(`{"n":%d}`, i); got != want {
				t.Fatalf("%s: control message %q, want %q", side, got, want)
			}
		}
		for i, size := range sizes {
			if got := receive(t, l.Frames()); !bytes.Equal(got, testFrame(i, size)) {
				t.Fatalf("%s: frame %d of %d bytes differs, got %d bytes", side, i, size, len(got))
			}
		}
	}
	waitAcknowledged(t, guest)
	waitAcknowledged(t, host)
}

func TestSendFrameWaitsForSlowReader(t *testing.T) {
	const frames = 64
	guest, host := connect(t, LinkConfig{}, LinkConfig{})
	ctx := testContext(t)

	var sent atomic.Int64
	// The buffered amount after each frame. It belongs to the sender until the
	// sender has ended.
	var buffered [frames]uint64
	var sender sync.WaitGroup
	defer sender.Wait()
	sender.Go(func() {
		for i := range frames {
			if err := guest.SendFrame(ctx, testFrame(i, transfer.MaxFrameSize)); err != nil {
				t.Error(err)
				return
			}
			buffered[i] = guest.data.dc.BufferedAmount()
			sent.Add(1)
		}
	})

	waitBlocked(t, guest)
	blocked := sent.Load() // The number of the frame that waits.
	if blocked == frames {
		t.Fatal("all frames were sent without a reader")
	}
	// Waking up above the lower mark does not resume it.
	waitBlocked(t, guest)
	if now := guest.data.dc.BufferedAmount(); now <= lowWater {
		t.Fatalf("only %d bytes are buffered without a reader", now)
	}
	if n := sent.Load(); n != blocked {
		t.Fatalf("frame %d was sent without a reader", blocked)
	}

	for i := range frames {
		if got := receive(t, host.Frames()); !bytes.Equal(got, testFrame(i, transfer.MaxFrameSize)) {
			t.Fatalf("frame %d differs", i)
		}
	}
	sender.Wait()
	if after := buffered[blocked]; after > lowWater+transfer.MaxFrameSize {
		t.Errorf("the waiting frame was sent with %d bytes buffered, want at most %d and the frame",
			after-transfer.MaxFrameSize, lowWater)
	}
	if peak := slices.Max(buffered[:]); peak <= highWater || peak > highWater+transfer.MaxFrameSize {
		t.Errorf("at most %d bytes were buffered, want more than %d by at most one frame", peak, highWater)
	}
}

func TestSendFrameStopsWaiting(t *testing.T) {
	guest, _ := connect(t, LinkConfig{}, LinkConfig{})
	// fill sends until SendFrame fails, and reports its error.
	fill := func(ctx context.Context) <-chan error {
		result := make(chan error, 1)
		go func() {
			for {
				if err := guest.SendFrame(ctx, testFrame(0, transfer.MaxFrameSize)); err != nil {
					result <- err
					return
				}
			}
		}()
		return result
	}
	check := func(result <-chan error, want error) {
		t.Helper()
		select {
		case err := <-result:
			if !errors.Is(err, want) {
				t.Errorf("SendFrame = %v, want %v", err, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("SendFrame still waits")
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := fill(ctx)
	waitBlocked(t, guest)
	cancel()
	check(result, context.Canceled)

	result = fill(context.Background())
	waitBlocked(t, guest)
	closeInTime(t, guest)
	check(result, ErrClosed)
}

func TestLinkTransfersBothWays(t *testing.T) {
	guest, host := connect(t, LinkConfig{}, LinkConfig{})
	ctx := testContext(t)

	var all sync.WaitGroup
	transferOneWay := func(name string, from, to *Link, size int) {
		sentHash := make(chan []byte, 1)
		start := time.Now()
		all.Go(func() {
			random := rand.NewChaCha8([32]byte{byte(size >> 20)})
			sum := sha256.New()
			frame := make([]byte, from.FrameSize())
			for left := size; left > 0; left -= len(frame) {
				random.Read(frame)
				sum.Write(frame)
				if err := from.SendFrame(ctx, frame); err != nil {
					t.Errorf("%s: %v", name, err)
					break
				}
			}
			sentHash <- sum.Sum(nil)
		})
		all.Go(func() {
			got, err := receiveBytes(ctx, to, size)
			if err != nil {
				t.Errorf("%s: %v", name, err)
				return
			}
			t.Logf("%s: %.1f MiB/s", name, float64(size>>20)/time.Since(start).Seconds())
			if !bytes.Equal(got.Sum(nil), <-sentHash) {
				t.Errorf("%s: hashes differ", name)
			}
		})
	}
	transferOneWay("64 MiB guest to host", guest, host, 64<<20)
	transferOneWay("16 MiB host to guest", host, guest, 16<<20)
	all.Wait()
}

// receiveBytes hashes the frames of a link until size bytes have arrived.
func receiveBytes(ctx context.Context, l *Link, size int) (hash.Hash, error) {
	sum := sha256.New()
	for received := 0; received < size; {
		select {
		case frame, ok := <-l.Frames():
			if !ok {
				return nil, fmt.Errorf("link ended after %d bytes: %w", received, l.Err())
			}
			sum.Write(frame)
			received += len(frame)
		case <-ctx.Done():
			return nil, fmt.Errorf("%d bytes arrived: %w", received, ctx.Err())
		}
	}
	return sum, nil
}

// TestEarlyCandidates delivers all candidates of one side before its
// description, and none of the other side. The link opens only when the early
// candidates are applied.
func TestEarlyCandidates(t *testing.T) {
	for _, early := range []string{"guest", "host"} {
		t.Run(early, func(t *testing.T) {
			checkGoroutines(t)
			id := NewLinkID()
			fromGuest, fromHost := newOutbox(), newOutbox()
			host := newTestLink(t, LinkConfig{ID: id, Send: fromHost.send})
			guest := newTestLink(t, LinkConfig{ID: id, Send: fromGuest.send, Guest: true})

			pass := func(from *Link, box *outbox, to *Link, reversed bool) {
				if !reversed {
					deliver(t, box.all()[0], to)
					return
				}
				select {
				case <-webrtc.GatheringCompletePromise(from.pc):
				case <-time.After(testTimeout):
					t.Fatal("search for candidates does not end")
				}
				messages := box.all()
				if len(messages) < 2 {
					t.Fatal("no candidate was found")
				}
				for _, n := range messages[1:] {
					deliver(t, n, to)
				}
				deliver(t, messages[0], to)
			}
			pass(guest, fromGuest, host, early == "guest")
			pass(host, fromHost, guest, early == "host")
			waitOpen(t, guest, host)
			fromGuest.checkOrder(t, "guest")
			fromHost.checkOrder(t, "host")
		})
	}
}

func TestCandidateFoundBeforeDescription(t *testing.T) {
	checkGoroutines(t)
	id := NewLinkID()
	fromGuest, fromHost := newOutbox(), newOutbox()
	host := newTestLink(t, LinkConfig{ID: id, Send: fromHost.send})
	newTestLink(t, LinkConfig{ID: id, Send: fromGuest.send, Guest: true})

	host.onLocalCandidate(&webrtc.ICECandidate{
		Foundation: "1", Priority: 1, Address: "192.0.2.7", Port: 9, Component: 1,
		Protocol: webrtc.ICEProtocolUDP, Typ: webrtc.ICECandidateTypeHost,
	})
	if sent := fromHost.all(); len(sent) != 0 {
		t.Fatalf("host sent %v before its answer", sent)
	}
	deliver(t, fromGuest.all()[0], host)
	sent := fromHost.all()
	if len(sent) < 2 {
		t.Fatalf("host sent %d messages, want the answer and the candidate", len(sent))
	}
	if d, ok := sent[0].(Description); !ok || d.Description.Type != webrtc.SDPTypeAnswer || d.Link != id {
		t.Errorf("first message is %v, want the answer", sent[0])
	}
	if c, ok := sent[1].(Candidate); !ok || !strings.Contains(c.Candidate.Candidate, "192.0.2.7") {
		t.Errorf("second message is %v, want the early candidate", sent[1])
	}
}

func TestForeignMessagesAreIgnored(t *testing.T) {
	checkGoroutines(t)
	fromGuest, fromHost := newOutbox(), newOutbox()
	host := newTestLink(t, LinkConfig{ID: "00000000000000aa", Send: fromHost.send})
	guest := newTestLink(t, LinkConfig{ID: "00000000000000bb", Send: fromGuest.send, Guest: true})
	offer := fromGuest.all()[0].(Description)

	deliver(t, offer, host)
	deliver(t, Candidate{Link: guest.id, Candidate: webrtc.ICECandidateInit{Candidate: "candidate:1"}}, host)
	if sent := fromHost.all(); len(sent) != 0 || host.remoteSet || len(host.peerCandidates) != 0 {
		t.Fatalf("host used messages of another link and sent %v", sent)
	}

	// The same offer is used once under the right identifier.
	offer.Link = host.id
	deliver(t, offer, host)
	deliver(t, offer, host)
	answers := 0
	for _, n := range fromHost.all() {
		if _, ok := n.(Description); ok {
			answers++
		}
	}
	if answers != 1 {
		t.Errorf("host sent %d answers", answers)
	}
}

func TestCloseEndsBothSides(t *testing.T) {
	guest, host := connect(t, LinkConfig{}, LinkConfig{})
	closeInTime(t, guest)
	waitEnd(t, guest, ErrClosed, time.Second)
	waitEnd(t, host, ErrLost, 5*time.Second)
	for side, l := range map[string]*Link{"guest": guest, "host": host} {
		closeInTime(t, l) // Again on the guest.
		if _, ok := <-l.Control(); ok {
			t.Errorf("%s: Control is not closed", side)
		}
		if _, ok := <-l.Frames(); ok {
			t.Errorf("%s: Frames is not closed", side)
		}
		if err := l.SendControl([]byte("x")); !errors.Is(err, l.Err()) {
			t.Errorf("%s: SendControl = %v on an ended link", side, err)
		}
		if err := l.SendFrame(context.Background(), []byte("x")); !errors.Is(err, l.Err()) {
			t.Errorf("%s: SendFrame = %v on an ended link", side, err)
		}
	}
}

// sendAndClose sends more control messages than the queue holds, waits until
// the peer has them, and closes the link.
func sendAndClose(t *testing.T, from, to *Link, messages int) {
	t.Helper()
	for i := range messages {
		if err := from.SendControl(fmt.Appendf(nil, "%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	waitAcknowledged(t, from)
	closeInTime(t, from)
	waitEnd(t, to, ErrLost, 5*time.Second)
}

func TestControlOutlivesRemoteClose(t *testing.T) {
	const messages = 8 * controlQueue
	guest, host := connect(t, LinkConfig{}, LinkConfig{})
	sendAndClose(t, guest, host, messages)
	for i := range messages {
		if got := string(receive(t, host.Control())); got != fmt.Sprint(i) {
			t.Fatalf("control message %q, want %d", got, i)
		}
	}
	if m, ok := <-host.Control(); ok {
		t.Errorf("Control yields %q after the last message", m)
	}
}

func TestCloseDropsUnreadControl(t *testing.T) {
	guest, host := connect(t, LinkConfig{}, LinkConfig{})
	sendAndClose(t, guest, host, 8*controlQueue)
	closeInTime(t, host)
	left := 0
	for range host.Control() {
		left++
	}
	if left > controlQueue {
		t.Errorf("%d control messages after Close", left)
	}
}

// TestCloseDuringNegotiation closes a link shortly after its answer, while it
// finds candidates and applies those of the peer.
func TestCloseDuringNegotiation(t *testing.T) {
	checkGoroutines(t)
	id := NewLinkID()
	fromGuest := newOutbox()
	newTestLink(t, LinkConfig{ID: id, Send: fromGuest.send, Guest: true})
	offer := fromGuest.all()[0]
	// pion needs a while to read a long candidate, which leaves Close time to
	// come in between.
	slow := testCandidate(id, 9)
	slow.Candidate.Candidate += strings.Repeat(" name value", 1400)

	for i := range 300 {
		answered := make(chan struct{}, 1)
		host, err := NewLink(LinkConfig{ID: id, Send: func(Negotiation) { notify(answered) }, DisconnectLimit: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		var negotiation sync.WaitGroup
		negotiation.Go(func() {
			if err := host.Negotiate(offer); err != nil {
				t.Error(err)
			}
			for range maxPeerCandidates {
				_ = host.Negotiate(slow)
			}
		})
		<-answered
		time.Sleep(rand.N(time.Millisecond))
		closeInTime(t, host)
		if t.Failed() {
			t.Fatalf("in round %d", i)
		}
		negotiation.Wait()
	}
}

// testCandidate returns a candidate with an address that nobody answers.
func testCandidate(link string, port int) Candidate {
	return Candidate{Link: link, Candidate: webrtc.ICECandidateInit{
		Candidate: fmt.Sprintf("candidate:1 1 udp 1 127.0.0.1 %d typ host", port),
	}}
}

func TestCloseBeforeOpen(t *testing.T) {
	checkGoroutines(t)
	guest := newTestLink(t, LinkConfig{ID: NewLinkID(), Guest: true, Send: func(Negotiation) {}})
	if err := guest.SendControl([]byte("x")); !errors.Is(err, errNotOpen) {
		t.Errorf("SendControl = %v before the link is open", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := guest.Open(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Open = %v with an ended context", err)
	}
	closeInTime(t, guest)
	if err := guest.Open(context.Background()); !errors.Is(err, ErrClosed) {
		t.Errorf("Open = %v after Close", err)
	}
	if _, ok := <-guest.Control(); ok {
		t.Error("Control is not closed")
	}
	if _, ok := <-guest.Frames(); ok {
		t.Error("Frames is not closed")
	}
}

func TestClosedChannelEndsLink(t *testing.T) {
	guest, host := connect(t, LinkConfig{}, LinkConfig{})
	if err := guest.data.raw.Close(); err != nil {
		t.Fatal(err)
	}
	waitEnd(t, host, ErrLost, 5*time.Second)
	waitEnd(t, guest, ErrLost, 5*time.Second)
}
