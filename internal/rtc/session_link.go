package rtc

import (
	"context"
	"errors"
	"sync"

	"drop/internal/signaling"
	"drop/internal/transfer"
)

// attempt is one link of a session, from its creation to its end.
type attempt struct {
	id       string
	peer     signaling.Paired // the pairing it began with
	cancel   context.CancelFunc
	incoming *queue[Negotiation]
	gone     chan struct{} // the link is closed

	// Owned by the loop.

	greeting bool // the peer may have the hello of this side
	open     bool // the hello of the peer has arrived
	left     bool // the peer sent a leave between the two

	lose  func() // ends the link as lost; nil until it exists
	alive moment // when the client certainly ran
}

func (s *Session) isOpen() bool { return s.link != nil && s.link.open }

// startLink replaces the current link, if there is one, with a new one to the
// paired device.
func (s *Session) startLink(id string) {
	s.dropLink()
	ctx, cancel := context.WithCancel(context.Background())
	a := &attempt{id: id, peer: *s.pair, cancel: cancel, incoming: newQueue[Negotiation](), gone: make(chan struct{})}
	a.alive = s.clock.moment()
	servers := s.iceServers
	s.link = a
	if !s.tick.running() {
		s.tick.start(countInterval, s.onTick)
	}
	s.goroutines.Go(func() {
		defer guard(s.onPanic)
		defer close(a.gone)
		defer cancel()
		err := s.runLink(ctx, a, servers)
		s.post(func() { s.onLinkEnd(a, err) })
	})
}

// dropLink closes the current link without a bye.
func (s *Session) dropLink() {
	if s.link != nil {
		s.link.cancel()
		s.link = nil
	}
}

// onTick runs every countInterval while there is a link or the reconnect time
// counts.
func (s *Session) onTick() {
	if s.guest.counting {
		s.count()
	}
	if s.link != nil {
		s.checkSuspension(s.link)
	}
	if s.link != nil || s.guest.counting {
		s.tick.start(countInterval, s.onTick)
	}
}

// checkSuspension gives up a link after a suspension of this client. Its peer
// has done so before, and the connection would notice it much later.
func (s *Session) checkSuspension(a *attempt) {
	now := s.clock.moment()
	last := a.alive
	a.alive = now
	if !suspended(last, now) || a.lose == nil {
		return
	}
	a.lose()
	if !a.open { // Otherwise onLost does it.
		s.checkServer()
	}
}

// acquire takes a place in slots. It fails when ctx has ended.
func acquire(ctx context.Context, slots chan struct{}) error {
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil { // Both can be true.
		<-slots
		return err
	}
	return nil
}

// runLink opens a link, runs the engine on it, and returns why it ended.
func (s *Session) runLink(ctx context.Context, a *attempt, servers []signaling.ICEServer) error {
	if err := acquire(ctx, s.links); err != nil {
		return err // replaced before it began
	}
	defer func() { <-s.links }()
	link, err := NewLink(LinkConfig{
		ID:              a.id,
		Guest:           !s.host,
		ICEServers:      servers,
		DisconnectLimit: disconnectLimit,
		Send:            func(n Negotiation) { s.post(func() { s.sendNegotiation(a, n) }) },
		onPanic:         s.onPanic,
		tune:            s.cfg.tune,
	})
	if err != nil {
		return err
	}
	if s.cfg.onLink != nil {
		s.cfg.onLink(link)
	}
	ctx, cancel := context.WithCancel(ctx)
	var negotiating sync.WaitGroup
	defer negotiating.Wait()
	defer link.Close()
	defer cancel()
	s.post(func() { a.lose = link.lose })
	negotiating.Go(func() {
		defer guard(s.onPanic)
		for {
			n, ok := a.incoming.pop(ctx)
			if !ok {
				return
			}
			if link.Negotiate(n) != nil {
				cancel() // The link cannot open anymore.
				return
			}
		}
	})

	if err := link.Open(ctx); err != nil {
		return err
	}
	// The engine can still be busy with the end of an earlier link.
	if err := acquire(ctx, s.serving); err != nil {
		return err
	}
	defer func() { <-s.serving }()
	s.post(func() { a.greeting = true })
	return s.cfg.Engine.Serve(ctx, link, func(peer transfer.Hello) {
		known := s.cfg.Engine.Recognize(peer)
		// The engine reports nothing of the link before what onOpen emits. The
		// loop of the session never waits for that of the engine.
		reported := make(chan struct{})
		s.post(func() {
			s.onOpen(a, known)
			close(reported)
		})
		select {
		case <-reported:
		case <-s.ending:
		}
	})
}

func (s *Session) sendNegotiation(a *attempt, n Negotiation) {
	if s.link != a || s.pair == nil {
		return
	}
	if data, err := Encode(n); err == nil {
		s.send(signaling.Signal{Data: data})
	}
}

func (s *Session) onSignal(m signaling.Signal) {
	n, err := Decode(m.Data)
	if err != nil || s.pair == nil {
		return
	}
	if s.host {
		s.takeOffer(n)
	}
	if s.link != nil && s.link.id == n.LinkID() {
		s.link.incoming.push(n)
	}
}

func (s *Session) onOpen(a *attempt, known string) {
	if s.link != a {
		return
	}
	a.open = true
	s.lastPeer = a.peer.Peer.DeviceID
	s.linkLimit.stop()
	s.guest.openLimit.stop()
	s.guest.counting = false
	s.report(a.state(LinkState{State: LinkConnected, Peer: known}))
	if a.left {
		s.finish(SessionEnded{Outcome: OutcomeEnded})
	}
}

// onPeerLeft runs when the pairing has ended on the side of the peer.
func (s *Session) onPeerLeft(reason string) {
	device := s.pair.Peer.DeviceID
	s.pair = nil
	if a := s.link; reason == signaling.PeerLeftByLeave && a != nil && a.greeting && !a.open {
		// The peer may have had an open link and ended the session. Its hello is
		// then still on the way, because the leave does not wait for the link.
		a.left = true
		s.linkLimit.start(byeLimit, func() { s.onUnpaired(device, reason) })
		return
	}
	s.onUnpaired(device, reason)
}

// onUnpaired handles the end of the pairing with device by the role.
func (s *Session) onUnpaired(device, reason string) {
	if s.host {
		s.onGuestLeft(device, reason)
	} else {
		s.onHostLeft(reason)
	}
}

// state fills in the description of the peer.
func (a *attempt) state(state LinkState) LinkState {
	state.DeviceID, state.PeerName, state.LAN = a.peer.Peer.DeviceID, a.peer.Peer.Name, a.peer.LAN
	return state
}

// onLinkEnd runs when a link has ended by itself, with the reason.
func (s *Session) onLinkEnd(a *attempt, err error) {
	if s.link != a {
		return // dropped before
	}
	s.link = nil
	mismatch, _ := errors.AsType[*transfer.VersionError](err)
	switch {
	case errors.Is(err, transfer.ErrBye):
		s.finish(SessionEnded{Outcome: OutcomeEnded})
	case errors.Is(err, transfer.ErrClosed):
		// The client has closed the engine and thus wants no more of it.
		s.byUser = true
		s.finish(SessionEnded{Outcome: OutcomeEnded})
	case a.open:
		s.onLost(a)
	case a.left && mismatch == nil:
		s.onUnpaired(a.peer.Peer.DeviceID, signaling.PeerLeftByLeave)
	case s.host:
		s.onGuestLinkFailed(a, mismatch)
	case mismatch != nil:
		s.finish(SessionEnded{Outcome: OutcomeUpdateNeeded, PeerVersion: mismatch.Version})
	default:
		s.linkLimit.start(linkRetryPause, s.openLink)
	}
}

// onLost runs when an open link was lost.
func (s *Session) onLost(a *attempt) {
	if s.unsupported {
		s.finish(SessionEnded{Outcome: OutcomeServerUnsupported})
		return
	}
	s.report(a.state(LinkState{State: LinkReconnecting}))
	s.checkServer()
	if s.host {
		return // The guest offers the next link.
	}
	s.guest.stopped, s.guest.hostLeft = false, false
	s.startCounting()
	s.openLink()
	s.ask()
}

// reportConnecting reports the pairing with a device to which no link is open.
func (s *Session) reportConnecting() {
	peer := s.pair.Peer
	s.report(LinkState{State: LinkConnecting, DeviceID: peer.DeviceID, PeerName: peer.Name, LAN: s.pair.LAN})
}

// reportFailed reports that an attempt has ended together with its pairing. With
// the peer of the last open link the session goes on reconnecting. For any other
// device a host waits for the next join, and a guest has a time limit.
func (s *Session) reportFailed(reason string) {
	state := s.shown
	if state.State != LinkConnecting || state.DeviceID == "" {
		return
	}
	switch {
	case state.DeviceID == s.lastPeer:
		state.State = LinkReconnecting
	case s.host:
		state.State, state.Reason = LinkWaiting, reason
	}
	s.report(state)
}
