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

	"github.com/pion/logging"
	"github.com/pion/transport/v5/vnet"
	"github.com/pion/webrtc/v4"
)

const testTimeout = 2 * time.Minute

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
func relay(t *testing.T, from *outbox, to *Link, stop <-chan struct{}) {
	next := 0
	for {
		for _, n := range from.all()[next:] {
			next++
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
	relays.Go(func() { relay(t, fromGuest, host, stop) })
	relays.Go(func() { relay(t, fromHost, guest, stop) })
	waitOpen(t, guest, host)
	return guest, host
}

func waitOpen(t *testing.T, links ...*Link) {
	t.Helper()
	for _, l := range links {
		if err := l.Open(testContext(t)); err != nil {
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
	deadline := time.Now().Add(10 * time.Second)
	for guest.ControlBuffered() > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("ControlBuffered stays at %d", guest.ControlBuffered())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSendFrameWaitsForSlowReader(t *testing.T) {
	const frames = 64
	guest, host := connect(t, LinkConfig{}, LinkConfig{})
	ctx := testContext(t)

	var sent atomic.Int64
	var peak uint64 // Belongs to the sender until it has ended.
	var sender sync.WaitGroup
	defer sender.Wait()
	sender.Go(func() {
		for i := range frames {
			if err := guest.SendFrame(ctx, testFrame(i, maxFrameSize)); err != nil {
				t.Error(err)
				return
			}
			peak = max(peak, guest.data.dc.BufferedAmount())
			sent.Add(1)
		}
	})

	// The sender is blocked when it makes no progress for a while.
	for last := int64(-1); last != sent.Load(); {
		last = sent.Load()
		time.Sleep(time.Second)
	}
	if n := sent.Load(); n == 0 || n == frames {
		t.Fatalf("%d of %d frames were sent without a reader", n, frames)
	}

	for i := range frames {
		if got := receive(t, host.Frames()); !bytes.Equal(got, testFrame(i, maxFrameSize)) {
			t.Fatalf("frame %d differs", i)
		}
	}
	sender.Wait()
	if limit := uint64(highWater + maxFrameSize); peak <= highWater || peak > limit {
		t.Errorf("at most %d bytes were buffered, want more than %d and at most %d", peak, highWater, limit)
	}
}

func TestSendFrameStopsWaiting(t *testing.T) {
	guest, _ := connect(t, LinkConfig{}, LinkConfig{})
	fill := func(ctx context.Context) error {
		for {
			if err := guest.SendFrame(ctx, testFrame(0, maxFrameSize)); err != nil {
				return err
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := fill(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("SendFrame = %v after its context ended", err)
	}

	result := make(chan error, 1)
	go func() { result <- fill(context.Background()) }()
	time.Sleep(200 * time.Millisecond)
	closeInTime(t, guest)
	select {
	case err := <-result:
		if !errors.Is(err, ErrClosed) {
			t.Errorf("SendFrame = %v after Close", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SendFrame still waits after Close")
	}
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
	if err := guest.SendControl([]byte("bye")); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); guest.ControlBuffered() > 0; {
		if time.Now().After(deadline) {
			t.Fatal("the last message is not acknowledged")
		}
		time.Sleep(time.Millisecond)
	}
	closeInTime(t, guest)
	waitEnd(t, guest, ErrClosed, time.Second)
	waitEnd(t, host, ErrLost, 5*time.Second)

	// A message that arrived before the end is still there.
	if got := receive(t, host.Control()); string(got) != "bye" {
		t.Errorf("last control message %q", got)
	}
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

// cable is a virtual network between two links that can be cut.
type cable struct {
	cut         atomic.Bool
	guest, host *vnet.Net
}

func newCable(t *testing.T) *cable {
	t.Helper()
	router, err := vnet.NewRouter(&vnet.RouterConfig{
		CIDR:          "192.0.2.0/24",
		LoggerFactory: logging.NewDefaultLoggerFactory(),
	})
	if err != nil {
		t.Fatal(err)
	}
	c := &cable{}
	router.AddChunkFilter(func(vnet.Chunk) bool { return !c.cut.Load() })
	for i, side := range []**vnet.Net{&c.guest, &c.host} {
		*side, err = vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{fmt.Sprintf("192.0.2.%d", i+1)}})
		if err != nil {
			t.Fatal(err)
		}
		if err := router.AddNet(*side); err != nil {
			t.Fatal(err)
		}
	}
	if err := router.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := router.Stop(); err != nil {
			t.Error(err)
		}
	})
	return c
}

// connectOver opens two links on the virtual network. A side without traffic is
// disconnected after 500 ms, and failed after another failAfter.
func (c *cable) connectOver(t *testing.T, limit, failAfter time.Duration) (guest, host *Link) {
	t.Helper()
	config := func(network *vnet.Net) LinkConfig {
		return LinkConfig{DisconnectLimit: limit, tune: func(s *webrtc.SettingEngine) {
			s.SetNet(network)
			s.SetIncludeLoopbackCandidate(false)
			s.SetICETimeouts(500*time.Millisecond, failAfter, 100*time.Millisecond)
		}}
	}
	return connect(t, config(c.guest), config(c.host))
}

func waitState(t *testing.T, l *Link, want webrtc.PeerConnectionState) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for l.pc.ConnectionState() != want {
		if time.Now().After(deadline) {
			t.Fatalf("connection is %v, want %v", l.pc.ConnectionState(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestShortCutIsSurvived(t *testing.T) {
	const size = 16 << 20
	checkGoroutines(t)
	c := newCable(t)
	guest, host := c.connectOver(t, 5*time.Second, time.Minute)
	ctx := testContext(t)

	frame := testFrame(1, maxFrameSize)
	want := sha256.New()
	for range size / len(frame) {
		want.Write(frame)
	}
	var sender sync.WaitGroup
	defer sender.Wait()
	sender.Go(func() {
		for range size / len(frame) {
			if err := guest.SendFrame(ctx, frame); err != nil {
				t.Error(err)
				return
			}
		}
	})
	// The cut comes while the transfer runs: the host has not read anything, so
	// most of the content is still to be sent.
	c.cut.Store(true)
	waitState(t, guest, webrtc.PeerConnectionStateDisconnected)
	waitState(t, host, webrtc.PeerConnectionStateDisconnected)
	time.Sleep(time.Second)
	c.cut.Store(false)

	got, err := receiveBytes(ctx, host, size)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Sum(nil), want.Sum(nil)) {
		t.Error("content differs after the cut")
	}
	waitState(t, guest, webrtc.PeerConnectionStateConnected)
	waitState(t, host, webrtc.PeerConnectionStateConnected)
	// The time spent in the earlier cut does not count anymore.
	time.Sleep(5 * time.Second)
	if guest.Err() != nil || host.Err() != nil {
		t.Errorf("links ended after a short cut: %v, %v", guest.Err(), host.Err())
	}
}

func TestLongCutEndsBothSides(t *testing.T) {
	tests := []struct {
		name             string
		limit, failAfter time.Duration
		state            webrtc.PeerConnectionState
	}{
		{"disconnected", time.Second, time.Minute, webrtc.PeerConnectionStateDisconnected},
		{"failed", time.Minute, time.Second, webrtc.PeerConnectionStateFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkGoroutines(t)
			c := newCable(t)
			guest, host := c.connectOver(t, tt.limit, tt.failAfter)
			c.cut.Store(true)
			start := time.Now()
			waitEnd(t, guest, ErrLost, 10*time.Second)
			waitEnd(t, host, ErrLost, 10*time.Second)
			if d := time.Since(start); d < time.Second {
				t.Errorf("links ended after %v", d)
			}
			for _, l := range []*Link{guest, host} {
				if !strings.Contains(l.Err().Error(), tt.state.String()) {
					t.Errorf("link ended with %q, want the state %v", l.Err(), tt.state)
				}
			}
		})
	}
}
