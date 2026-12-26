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
	// SendFrame waits while more than highWater bytes are buffered, until
	// lowWater bytes are left.
	highWater = 4 << 20
	lowWater  = 1 << 20

	// controlQueue is the number of received control messages that wait for
	// the reader before the peer is slowed down.
	controlQueue = 64

	// maxPeerCandidates and maxUnexpectedChannels bound what a peer can make
	// this side store. Candidates over the limit are ignored. More unexpected
	// channels end the link, because a correct guest opens exactly two channels
	// and a correct host none.
	maxPeerCandidates     = 100
	maxUnexpectedChannels = 8
)

// receiveBuffer is the size of the SCTP receive buffer of pion, or 0 for the
// default of pion, 1 MiB. Only a measurement in the tests changes it.
var receiveBuffer uint32

// Reasons why a link ended, as returned by Link.Err.
var (
	// ErrClosed means that Close was called on this side.
	ErrClosed = errors.New("rtc: link closed")
	// ErrLost means that the connection failed, that the peer closed it, or
	// that the peer broke a limit.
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
	// and must not block for long, because Close may wait for it.
	Send func(Negotiation)

	// onPanic is what guard needs, or nil.
	onPanic func(value any)
	// tune changes the settings of pion in tests.
	tune func(*webrtc.SettingEngine)
}

// Link is one WebRTC connection to the peer. It implements transfer.Link, whose
// methods for sending work after Open has returned without an error.
//
// Ownership: peerMu guards what the peer sent for the negotiation, and sendMu
// what this side sends. pion calls run under peerMu, and Close waits for the
// callbacks of pion, so no callback may take peerMu and no pion call may run
// under sendMu. The goroutine of watch owns the disconnect timer and closes the
// connection. One goroutine for each channel reads its messages and is the only
// one that closes the Go channel they go to.
type Link struct {
	id    string
	guest bool
	send  func(Negotiation)
	// onPanic ends the link and reports the panic. It is nil when the owner of
	// the link wants no report.
	onPanic func(value any)
	pc      *webrtc.PeerConnection
	// stopNet ends the lookups of names, for which closing pc would wait.
	stopNet context.CancelFunc

	ctrl channel
	data channel
	// low receives a value when the buffered data falls to lowWater.
	low chan struct{}
	// stateChanged receives a value after each change of the connection state.
	stateChanged chan struct{}

	peerMu             sync.Mutex
	remoteSet          bool
	peerCandidates     []Candidate // Received before the remote description.
	peerCandidateCount int

	sendMu          sync.Mutex // Also held during each call of send.
	localSent       bool
	localCandidates []Candidate // Found before the local description was sent.

	unexpectedChannels int // Used only by onDataChannel.

	closeOnce sync.Once
	closing   chan struct{} // Close was called.
	endOnce   sync.Once
	err       error         // Written once before done is closed.
	done      chan struct{} // The link has ended.
	released  chan struct{} // The connection and all goroutines are gone.
	readers   sync.WaitGroup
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
	netCtx, stopNet := context.WithCancel(context.Background())
	network, err := newLinkNet(netCtx)
	if err != nil {
		stopNet()
		return nil, fmt.Errorf("rtc: read network interfaces: %w", err)
	}
	var settings webrtc.SettingEngine
	settings.SetNet(network)
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetSCTPMaxMessageSize(transfer.MaxFrameSize)
	settings.SetSCTPMaxReceiveBufferSize(receiveBuffer)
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
		stopNet()
		return nil, fmt.Errorf("rtc: create connection: %w", err)
	}

	l := &Link{
		id:           cfg.ID,
		guest:        cfg.Guest,
		send:         cfg.Send,
		pc:           pc,
		stopNet:      stopNet,
		ctrl:         channel{label: controlLabel, opened: make(chan struct{}), incoming: make(chan []byte, controlQueue)},
		data:         channel{label: dataLabel, opened: make(chan struct{}), incoming: make(chan []byte)},
		low:          make(chan struct{}, 1),
		stateChanged: make(chan struct{}, 1),
		closing:      make(chan struct{}),
		done:         make(chan struct{}),
		released:     make(chan struct{}),
	}
	if cfg.onPanic != nil {
		l.onPanic = func(value any) {
			l.end(fmt.Errorf("%w: panic: %v", ErrLost, value))
			cfg.onPanic(value)
		}
	}
	pc.OnICECandidate(l.onLocalCandidate)
	pc.OnDataChannel(l.onDataChannel)
	pc.OnConnectionStateChange(func(webrtc.PeerConnectionState) {
		defer guard(l.onPanic)
		notify(l.stateChanged)
	})
	// Control messages that have arrived outlive the end of the link, so that
	// the reader finds a bye behind them. Frames do not: a transfer resumes.
	l.readers.Go(func() { l.read(&l.ctrl, l.closing) })
	l.readers.Go(func() { l.read(&l.data, l.done) })
	go l.watch(cfg.DisconnectLimit)

	handedOver := false
	defer func() {
		if !handedOver { // after an error or a panic
			l.Close()
		}
	}()
	if cfg.Guest {
		if err := l.offer(); err != nil {
			return nil, fmt.Errorf("rtc: create offer: %w", err)
		}
	}
	handedOver = true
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
// a second description, a candidate that cannot be used, and candidates over the
// limit. After an error the link cannot open anymore.
func (l *Link) Negotiate(n Negotiation) error {
	if n.LinkID() != l.id {
		return nil
	}
	l.peerMu.Lock()
	defer l.peerMu.Unlock()

	switch n := n.(type) {
	case Description:
		return l.applyDescription(n.Description)
	case Candidate:
		if l.peerCandidateCount == maxPeerCandidates {
			return nil
		}
		l.peerCandidateCount++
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
	return l.write(&l.ctrl, message, true)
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
	return l.write(&l.data, frame, false)
}

// write sends one message. A failure ends the link, because a reliable channel
// with a missing message is of no use.
func (l *Link) write(c *channel, message []byte, isText bool) error {
	if _, err := c.raw.WriteDataChannel(message, isText); err != nil {
		l.end(fmt.Errorf("%w: write to channel %s: %w", ErrLost, c.label, err))
		return l.err
	}
	return nil
}

// FrameSize returns the largest frame that the peer accepts.
func (l *Link) FrameSize() int {
	return transfer.FrameSize(l.pc.SCTP().GetCapabilities().MaxMessageSize)
}

// Control yields the incoming control messages. When the link ends by itself,
// the messages that arrived before can still be read, and the channel is closed
// after the last one. Close drops them.
func (l *Link) Control() <-chan []byte { return l.ctrl.incoming }

// Frames yields the incoming frames. While nobody takes them, the peer is
// slowed down.
func (l *Link) Frames() <-chan []byte { return l.data.incoming }

// Done is closed when the link has ended. Err then returns the reason.
func (l *Link) Done() <-chan struct{} { return l.done }

// Close ends the link and waits until the connection and its goroutines are
// gone. It is safe to call more than once, and always returns nil.
func (l *Link) Close() error {
	l.closeOnce.Do(func() { close(l.closing) })
	l.end(ErrClosed)
	<-l.released
	return nil
}

// lose ends the link as if the connection had failed. The control messages that
// have arrived can still be read.
func (l *Link) lose() {
	l.end(fmt.Errorf("%w: given up by this side", ErrLost))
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

// watch closes the connection after the link has ended for any reason.
func (l *Link) watch(disconnectLimit time.Duration) {
	defer close(l.released)
	defer guard(l.onPanic)
	l.watchState(disconnectLimit)
	l.stopNet()
	// pion releases everything also when it fails. The error only says that a
	// step came too late, such as the reset of a channel after the connection.
	_ = l.pc.GracefulClose()
	l.readers.Wait()
}

// watchState ends the link when the connection is lost, and returns when the
// link has ended.
func (l *Link) watchState(disconnectLimit time.Duration) {
	defer guard(l.onPanic)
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
}

// read passes on the messages of one channel until the channel closes. It waits
// for the reader of the messages, which fills the receive buffer of pion and so
// slows down the peer. It stops waiting when giveUp is closed.
func (l *Link) read(c *channel, giveUp <-chan struct{}) {
	defer guard(l.onPanic)
	defer close(c.incoming)
	select {
	case <-c.opened:
	case <-l.done:
		// Both can be true. An open channel may hold messages.
		select {
		case <-c.opened:
		default:
			return
		}
	}
	buf := make([]byte, transfer.MaxFrameSize)
	for {
		// After the connection has closed, pion first returns the messages that
		// arrived before.
		n, _, err := c.raw.ReadDataChannel(buf)
		if err != nil {
			l.end(fmt.Errorf("%w: channel %s: %w", ErrLost, c.label, err))
			return
		}
		select {
		case c.incoming <- bytes.Clone(buf[:n]):
		case <-giveUp:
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
	offer, err := l.pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	return l.describe(offer)
}

// onDataChannel takes the two channels of the guest and closes any other. pion
// waits for it before it accepts the next channel.
func (l *Link) onDataChannel(dc *webrtc.DataChannel) {
	defer guard(l.onPanic)
	var c *channel
	switch dc.Label() {
	case controlLabel:
		c = &l.ctrl
	case dataLabel:
		c = &l.data
	}
	reliable := dc.Ordered() && dc.MaxRetransmits() == nil && dc.MaxPacketLifeTime() == nil
	if !l.guest && c != nil && c.dc == nil && reliable {
		l.bind(c, dc)
		return
	}

	l.unexpectedChannels++
	if l.unexpectedChannels > maxUnexpectedChannels {
		l.end(fmt.Errorf("%w: too many unexpected channels", ErrLost))
	}
	// pion keeps a channel that was not detached until the connection closes.
	dc.OnOpen(func() {
		defer guard(l.onPanic)
		if raw, err := dc.Detach(); err == nil {
			_ = raw.Close()
		}
	})
}

// bind makes dc the data channel behind c.
func (l *Link) bind(c *channel, dc *webrtc.DataChannel) {
	c.dc = dc
	if c == &l.data {
		dc.SetBufferedAmountLowThreshold(lowWater)
		dc.OnBufferedAmountLow(func() {
			defer guard(l.onPanic)
			notify(l.low)
		})
	}
	dc.OnOpen(func() {
		defer guard(l.onPanic)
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
// that came before it. The host then answers. The caller holds peerMu.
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
// were found in the meantime.
func (l *Link) describe(local webrtc.SessionDescription) error {
	// This starts the search for candidates.
	if err := l.pc.SetLocalDescription(local); err != nil {
		return err
	}
	l.sendMu.Lock()
	defer l.sendMu.Unlock()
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
	defer guard(l.onPanic)
	if found == nil || l.Err() != nil {
		return
	}
	c := Candidate{Link: l.id, Candidate: found.ToJSON()}
	l.sendMu.Lock()
	defer l.sendMu.Unlock()
	if l.localSent {
		l.send(c)
	} else {
		l.localCandidates = append(l.localCandidates, c)
	}
}

// guard is deferred first in each goroutine of this package and in each callback
// of pion. It hands a panic to onPanic, and the goroutine ends. Without onPanic
// the panic goes on and ends the process.
func guard(onPanic func(value any)) {
	if onPanic == nil {
		return
	}
	if value := recover(); value != nil {
		onPanic(value)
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
