package rtc

import (
	"time"

	"github.com/pion/webrtc/v4"

	"drop/internal/signaling"
	"drop/internal/transfer"
)

const (
	// hostLinkLimit is how long a host waits for a link to open. It is longer
	// than that of the guest, which so gives up first.
	hostLinkLimit = 35 * time.Second
	// hostPause is the pause between two requests for a code when none is free.
	hostPause = 15 * time.Second
)

func (s *Session) onCode(m signaling.Code) {
	s.code, s.token = m.Code, m.Token
	if m.Code != s.shownCode {
		s.shownCode = m.Code
		s.cfg.Engine.Emit(Code{Code: m.Code})
	}
}

func (s *Session) onHostFailed() {
	if s.code == "" {
		s.finish(SessionEnded{Outcome: OutcomeNoCode})
		return
	}
	s.askTimer.start(hostPause, s.ask)
}

// onGuestPaired runs on a host when a device has joined its code.
func (s *Session) onGuestPaired(m signaling.Paired) {
	device := m.Peer.DeviceID
	if s.isOpen() {
		if device == s.lastPeer {
			s.pair = &m
		} else {
			s.send(signaling.Leave{})
		}
		return
	}
	if s.link != nil && s.link.left && s.link.peer.Peer.DeviceID == s.lastPeer && device != s.lastPeer {
		// The last peer has ended the session, and only its hello was awaited.
		// The server ignores unhost until a leave ends the new pairing.
		s.pair = &m
		s.finish(SessionEnded{Outcome: OutcomeEnded})
		return
	}
	if s.link == nil || s.link.left || s.link.peer.Peer.DeviceID != device {
		s.dropLink()
		s.linkLimit.stop()
	}
	s.pair = &m
	s.reportConnecting()
	if device != s.lastPeer {
		s.linkLimit.start(hostLinkLimit, s.giveUpGuest)
	}
}

// takeOffer starts a link when the guest offers a new one.
func (s *Session) takeOffer(n Negotiation) {
	d, ok := n.(Description)
	if !ok || d.Description.Type != webrtc.SDPTypeOffer || s.link != nil && s.link.id == d.Link {
		return
	}
	if s.isOpen() {
		// The guest has noticed the loss first.
		s.report(s.link.state(LinkState{State: LinkReconnecting}))
	}
	s.startLink(d.Link)
	s.reportConnecting()
	if s.pair.Peer.DeviceID == s.lastPeer {
		s.linkLimit.start(hostLinkLimit, func() {
			s.dropLink()
			if s.pair == nil {
				s.reportFailed(ReasonUnreachable)
			}
		})
	}
}

// giveUpGuest runs when no link to a guest other than the last peer has opened
// in time. Leave makes the server accept the next join.
func (s *Session) giveUpGuest() {
	s.dropLink()
	if s.pair != nil {
		s.send(signaling.Leave{})
		s.pair = nil
	}
	s.reportFailed(ReasonUnreachable)
}

// onGuestLinkFailed runs when a link has ended before it was open. mismatch is
// nil unless the guest has another version.
func (s *Session) onGuestLinkFailed(a *attempt, mismatch *transfer.VersionError) {
	if mismatch != nil {
		s.report(a.state(LinkState{State: LinkWaiting, Reason: ReasonUpdateNeeded, PeerVersion: mismatch.Version}))
	}
	// While another guest than the last peer is paired, it may offer a new link
	// until the limit, which then also frees the code. A guest with another
	// version is not sent away before that: it is about to end its session, and
	// leave could overtake the reason for it.
	if s.pair != nil && a.peer.Peer.DeviceID != s.lastPeer {
		return
	}
	s.linkLimit.stop()
	if s.pair == nil {
		s.reportFailed(ReasonUnreachable)
	}
}

// onGuestLeft runs when the pairing has ended on the side of the guest.
func (s *Session) onGuestLeft(device, reason string) {
	left := reason == signaling.PeerLeftByLeave
	if left && device == s.lastPeer {
		s.finish(SessionEnded{Outcome: OutcomeEnded})
		return
	}
	if s.isOpen() {
		return
	}
	s.dropLink()
	s.linkLimit.stop()
	if left {
		s.reportFailed(ReasonLeft)
	} else {
		s.reportFailed(ReasonUnreachable)
	}
}
