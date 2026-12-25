package rtc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/pion/datachannel"
	"github.com/pion/webrtc/v4"

	"drop/internal/signaling"
	"drop/internal/transfer"
)

// Labels of the two data channels.
const (
	controlLabel = "ctrl"
	dataLabel    = "data"
)

const (
	// maxFrameSize is the largest message this side sends and accepts.
	maxFrameSize = 256 << 10
	// unknownFrameSize is used while the limit of the peer is not known.
	unknownFrameSize = 64 << 10

	// SendFrame waits while more than highWater bytes are buffered, until
	// lowWater bytes are left.
	highWater = 4 << 20
	lowWater  = 1 << 20

	// controlQueue is the number of received control messages that wait for
	// the reader. They stay readable after the link has ended.
	controlQueue = 64
)

// Reasons why a link ended, as returned by Link.Err.
var (
	// ErrClosed means that Close was called on this side.
	ErrClosed = errors.New("rtc: link closed")
	// ErrLost means that the connection failed or that the peer closed it.
	ErrLost = errors.New("rtc: link lost")
)

var errNotOpen = errors.New("rtc: link is not open yet")

var _ transfer.Link = (*Link)(nil)

// LinkConfig holds the parameters of NewLink.
type LinkConfig struct {
	// ID identifies the link in negotiation messages. The guest draws it with
	// NewLinkID, and the host takes it from the offer.
	ID string
	// Guest is true on the side that creates the channels and the offer.
	Guest bool
	// ICEServers are the servers of the last signaling.Welcome.
	ICEServers []signaling.ICEServer
	// DisconnectLimit is how long the connection may stay disconnected before
	// the link counts as lost.
	DisconnectLimit time.Duration
	// Send hands out a message for the peer. Calls come one at a time and in
	// the order in which the peer must receive the messages, the first ones
	// from within NewLink or Negotiate. Send must not call methods of the link
	// and must not block for long, because Close waits for it.
	Send func(Negotiation)

	// tune changes the settings of pion in tests.
	tune func(*webrtc.SettingEngine)
}

// Link is one WebRTC connection to the peer. It implements transfer.Link, whose
// methods for sending work after Open has returned without an error.
//
// Ownership: mu guards the negotiation. The goroutine of watch owns the
// disconnect timer and closes the connection. One goroutine for each channel
// reads its messages and is the only one that closes the Go channel they go to.
type Link struct {
	id    string
	guest bool
	send  func(Negotiation)
	pc    *webrtc.PeerConnection

	ctrl channel
	data channel
	// low receives a value when the buffered data falls to lowWater.
	low chan struct{}
	// stateChanged receives a value after each change of the connection state.
	stateChanged chan struct{}

	mu              sync.Mutex
	localSent       bool
	localCandidates []Candidate // Found before the local description was sent.
	remoteSet       bool
	peerCandidates  []Candidate // Received before the remote description.

	endOnce  sync.Once
	err      error         // Written once before done is closed.
	done     chan struct{} // The link has ended.
	closeErr error         // Written once before released is closed.
	released chan struct{} // The connection and all goroutines are gone.
	readers  sync.WaitGroup
}

// channel is one data channel of a link. dc and raw do not change after opened
// is closed, and only the pion callbacks use them before.
type channel struct {
	label    string
	dc       *webrtc.DataChannel
	raw      datachannel.ReadWriteCloser
	opened   chan struct{}
	incoming chan []byte
}

// NewLink creates one side of a connection. On the guest it sends the offer
// before it returns. The host waits for the offer in Negotiate. The caller must
// call Close, also when the link ends by itself or does not open.
func NewLink(cfg LinkConfig) (*Link, error) {
	var settings webrtc.SettingEngine
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetSCTPMaxMessageSize(maxFrameSize)
	// With detached channels the link reads messages itself. It then also gets
	// those that arrived right before the peer closed the connection.
	settings.DetachDataChannels()
	if cfg.tune != nil {
		cfg.tune(&settings)
	}

	servers := make([]webrtc.ICEServer, len(cfg.ICEServers))
	for i, s := range cfg.ICEServers {
		servers[i] = webrtc.ICEServer{URLs: s.URLs, Username: s.Username, Credential: s.Credential}
	}
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(settings)).
		NewPeerConnection(webrtc.Configuration{ICEServers: servers})
	if err != nil {
		return nil, fmt.Errorf("rtc: create connection: %w", err)
	}

	l := &Link{
		id:           cfg.ID,
		guest:        cfg.Guest,
		send:         cfg.Send,
		pc:           pc,
		ctrl:         channel{label: controlLabel, opened: make(chan struct{}), incoming: make(chan []byte, controlQueue)},
		data:         channel{label: dataLabel, opened: make(chan struct{}), incoming: make(chan []byte)},
		low:          make(chan struct{}, 1),
		stateChanged: make(chan struct{}, 1),
		done:         make(chan struct{}),
		released:     make(chan struct{}),
	}
	pc.OnICECandidate(l.onLocalCandidate)
	pc.OnDataChannel(l.onDataChannel)
	pc.OnConnectionStateChange(func(webrtc.PeerConnectionState) { notify(l.stateChanged) })
	l.readers.Go(func() { l.read(&l.ctrl) })
	l.readers.Go(func() { l.read(&l.data) })
	go l.watch(cfg.DisconnectLimit)

	if cfg.Guest {
		if err := l.offer(); err != nil {
			l.Close()
			return nil, fmt.Errorf("rtc: create offer: %w", err)
		}
	}
	return l, nil
}

// Open waits until both channels are open. When ctx ends first, the link goes
// on and the caller decides whether to close it.
func (l *Link) Open(ctx context.Context) error {
	for _, c := range []*channel{&l.ctrl, &l.data} {
		select {
		case <-c.opened:
		case <-l.done:
			return l.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// Negotiate takes a message from the peer. It ignores messages of other links,
// a second description, and a candidate that cannot be used. After an error the
// link cannot open anymore.
func (l *Link) Negotiate(n Negotiation) error {
	if n.LinkID() != l.id {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	switch n := n.(type) {
	case Description:
		return l.applyDescription(n.Description)
	case Candidate:
		if l.remoteSet {
			_ = l.pc.AddICECandidate(n.Candidate)
		} else {
			l.peerCandidates = append(l.peerCandidates, n)
		}
	}
	return nil
}

// Err returns nil while the link lives, and then an error that wraps ErrClosed
// or ErrLost.
func (l *Link) Err() error {
	select {
	case <-l.done:
		return l.err
	default:
		return nil
	}
}

// SendControl queues one text message. It never waits.
func (l *Link) SendControl(message []byte) error {
	if err := l.usable(&l.ctrl); err != nil {
		return err
	}
	if _, err := l.ctrl.raw.WriteDataChannel(message, true); err != nil {
		return fmt.Errorf("rtc: send control message: %w", err)
	}
	return nil
}

// ControlBuffered returns the bytes of control messages that the peer has not
// acknowledged yet.
func (l *Link) ControlBuffered() int {
	if l.usable(&l.ctrl) != nil {
		return 0
	}
	return int(l.ctrl.dc.BufferedAmount())
}

// SendFrame sends one binary message. It waits while more than 4 MiB are
// buffered, until 1 MiB is left. Only one goroutine may call it at a time.
func (l *Link) SendFrame(ctx context.Context, frame []byte) error {
	if err := l.usable(&l.data); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.data.dc.BufferedAmount() > highWater {
		for l.data.dc.BufferedAmount() > lowWater {
			select {
			case <-l.low:
			case <-l.done:
				return l.err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	if _, err := l.data.raw.WriteDataChannel(frame, false); err != nil {
		return fmt.Errorf("rtc: send frame: %w", err)
	}
	return nil
}

// FrameSize returns the largest frame that both sides accept.
func (l *Link) FrameSize() int {
	peerLimit := l.pc.SCTP().GetCapabilities().MaxMessageSize
	if peerLimit == 0 {
		return unknownFrameSize
	}
	return int(min(peerLimit, maxFrameSize))
}

// Control yields the incoming control messages. Those that arrived before the
// link ended can still be read afterwards.
func (l *Link) Control() <-chan []byte { return l.ctrl.incoming }

// Frames yields the incoming frames. While nobody takes them, the peer is
// slowed down.
func (l *Link) Frames() <-chan []byte { return l.data.incoming }

// Done is closed when the link has ended. Err then returns the reason.
func (l *Link) Done() <-chan struct{} { return l.done }

// Close ends the link and waits until the connection and its goroutines are
// gone. It is safe to call more than once.
func (l *Link) Close() error {
	l.end(ErrClosed)
	<-l.released
	return l.closeErr
}

// end records why the link ended. Only the first call counts.
func (l *Link) end(reason error) {
	l.endOnce.Do(func() {
		l.err = reason
		close(l.done)
	})
}

// usable reports why a channel cannot be used for sending.
func (l *Link) usable(c *channel) error {
	if err := l.Err(); err != nil {
		return err
	}
	select {
	case <-c.opened:
		return nil
	default:
		return errNotOpen
	}
}

// watch ends the link when the connection is lost, and closes the connection
// after the link has ended for any reason.
func (l *Link) watch(disconnectLimit time.Duration) {
	var expired <-chan time.Time
	for l.Err() == nil {
		select {
		case <-l.done:
		case <-expired:
			l.end(fmt.Errorf("%w: disconnected for more than %v", ErrLost, disconnectLimit))
		case <-l.stateChanged:
			// pion reports each change on a new goroutine, in no fixed order,
			// so only the current state counts.
			switch state := l.pc.ConnectionState(); state {
			case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
				l.end(fmt.Errorf("%w: connection %v", ErrLost, state))
			case webrtc.PeerConnectionStateDisconnected:
				if expired == nil {
					expired = time.After(disconnectLimit)
				}
			default:
				expired = nil
			}
		}
	}
	l.closeErr = l.pc.GracefulClose()
	l.readers.Wait()
	close(l.released)
}

// read passes on the messages of one channel until the channel closes. It waits
// for the reader of the messages, which fills the receive buffer of pion and so
// slows down the peer.
func (l *Link) read(c *channel) {
	defer close(c.incoming)
	select {
	case <-c.opened:
	case <-l.done:
		return
	}
	buf := make([]byte, maxFrameSize)
	for {
		n, _, err := c.raw.ReadDataChannel(buf)
		if err != nil {
			l.end(fmt.Errorf("%w: channel %s: %w", ErrLost, c.label, err))
			return
		}
		message := bytes.Clone(buf[:n])
		// The first attempt keeps messages that arrived before the end, such as
		// a bye, as far as the queue has room.
		select {
		case c.incoming <- message:
			continue
		default:
		}
		select {
		case c.incoming <- message:
		case <-l.done:
			return
		}
	}
}

// offer creates the channels and sends the offer.
func (l *Link) offer() error {
	for _, c := range []*channel{&l.ctrl, &l.data} {
		// Without options a channel is ordered and reliable.
		dc, err := l.pc.CreateDataChannel(c.label, nil)
		if err != nil {
			return err
		}
		l.bind(c, dc)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	offer, err := l.pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	return l.describe(offer)
}

// onDataChannel takes the channels of the guest and closes any other. pion
// waits for it before it accepts the next channel.
func (l *Link) onDataChannel(dc *webrtc.DataChannel) {
	var c *channel
	switch dc.Label() {
	case controlLabel:
		c = &l.ctrl
	case dataLabel:
		c = &l.data
	}
	if l.guest || c == nil || c.dc != nil {
		_ = dc.Close()
		return
	}
	l.bind(c, dc)
}

// bind makes dc the data channel behind c.
func (l *Link) bind(c *channel, dc *webrtc.DataChannel) {
	c.dc = dc
	if c == &l.data {
		dc.SetBufferedAmountLowThreshold(lowWater)
		dc.OnBufferedAmountLow(func() { notify(l.low) })
	}
	dc.OnOpen(func() {
		raw, err := dc.Detach()
		if err != nil {
			l.end(fmt.Errorf("%w: open channel %s: %w", ErrLost, c.label, err))
			return
		}
		c.raw = raw
		close(c.opened)
	})
}

// applyDescription applies the offer or answer of the peer and the candidates
// that came before it. The host then answers. The caller holds mu.
func (l *Link) applyDescription(remote webrtc.SessionDescription) error {
	expected := webrtc.SDPTypeOffer
	if l.guest {
		expected = webrtc.SDPTypeAnswer
	}
	if l.remoteSet || remote.Type != expected {
		return nil
	}
	if err := l.pc.SetRemoteDescription(remote); err != nil {
		return fmt.Errorf("rtc: apply %v: %w", remote.Type, err)
	}
	l.remoteSet = true
	for _, c := range l.peerCandidates {
		_ = l.pc.AddICECandidate(c.Candidate)
	}
	l.peerCandidates = nil
	if l.guest {
		return nil
	}

	answer, err := l.pc.CreateAnswer(nil)
	if err != nil {
		return fmt.Errorf("rtc: create answer: %w", err)
	}
	if err := l.describe(answer); err != nil {
		return fmt.Errorf("rtc: create answer: %w", err)
	}
	return nil
}

// describe applies and sends the local description, and then the candidates that
// were found in the meantime. The caller holds mu.
func (l *Link) describe(local webrtc.SessionDescription) error {
	// This starts the search for candidates.
	if err := l.pc.SetLocalDescription(local); err != nil {
		return err
	}
	l.send(Description{Link: l.id, Description: local})
	l.localSent = true
	for _, c := range l.localCandidates {
		l.send(c)
	}
	l.localCandidates = nil
	return nil
}

// onLocalCandidate sends a candidate of this side, or keeps it until the local
// description was sent. pion passes nil after the last candidate.
func (l *Link) onLocalCandidate(found *webrtc.ICECandidate) {
	if found == nil || l.Err() != nil {
		return
	}
	c := Candidate{Link: l.id, Candidate: found.ToJSON()}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.localSent {
		l.send(c)
	} else {
		l.localCandidates = append(l.localCandidates, c)
	}
}

// notify leaves a value in a channel of capacity 1. A value that is already
// there is enough to wake the reader.
func notify(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}
