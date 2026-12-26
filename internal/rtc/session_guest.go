package rtc

import (
	"cmp"
	"time"

	"drop/internal/signaling"
)

const (
	// guestLinkLimit is how long a guest waits for a link to open.
	guestLinkLimit = 30 * time.Second
	// linkRetryPause is the pause after a link that failed before it was open.
	linkRetryPause = time.Second

	// firstJoinPause is the pause between two joins before the first pairing. In
	// each later sequence of joins it is the pause before the first repeat, and
	// joinPause the one before each further repeat.
	firstJoinPause = 5 * time.Second
	joinPause      = 15 * time.Second

	// reconnectLimit is how long a guest tries to restore a lost link, and to
	// join a host that is away. Only the time in which the client ran counts:
	// each run of a timer adds the time since the one before, up to
	// maxCountStep.
	reconnectLimit = 10 * time.Minute
	countInterval  = 5 * time.Second
	maxCountStep   = time.Minute

	// maxRetryAfter bounds the pause that the server can ask for, in seconds.
	maxRetryAfter = 900
)

// guestState is what only the loop of a guest uses.
type guestState struct {
	stopped  bool // the code is gone, so the guest does not join
	hostLeft bool // the host left between two links; the next join tells why
	repeated bool // a join was repeated since the last pairing

	hostID string // device identifier of the kept peer or of the first pairing

	openLimit timer // from the first pairing to the first open link

	counting    bool // the reconnect time counts
	lastCounted time.Time
	counted     time.Duration
}

// neverPaired reports whether no join of the guest has succeeded yet.
func (s *Session) neverPaired() bool {
	return s.lastPeer == "" && !s.guest.openLimit.running()
}

// onHostPaired runs on a guest when its join has succeeded.
func (s *Session) onHostPaired(m signaling.Paired) {
	g := &s.guest
	if g.hostID == "" {
		g.hostID = cmp.Or(s.lastPeer, m.Peer.DeviceID)
	}
	if m.Peer.DeviceID != g.hostID {
		// The code belongs to a stranger now.
		s.send(signaling.Leave{})
		s.onCodeGone()
		return
	}
	s.pair, s.token = &m, m.Token
	g.hostLeft, g.repeated = false, false
	if s.neverPaired() {
		g.counting = false // It counted the time that the host was away.
		g.openLimit.start(guestLinkLimit, func() {
			s.finish(SessionEnded{Outcome: OutcomeUnreachable})
		})
	}
	if !s.isOpen() {
		s.dropLink()
		s.openLink()
	}
}

func (s *Session) onJoinFailed(m signaling.JoinFailed) {
	s.cfg.Engine.Emit(JoinFailed{Reason: m.Reason, RetryAfter: m.RetryAfter})
	g := &s.guest
	if s.neverPaired() {
		if m.Reason != signaling.JoinAway {
			s.finish(SessionEnded{Outcome: OutcomeJoinFailed, Reason: m.Reason, RetryAfter: m.RetryAfter})
			return
		}
		s.report(LinkState{State: LinkConnecting, Reason: ReasonAway})
		if !g.counting {
			s.startCounting()
		}
		s.askTimer.start(firstJoinPause, s.ask)
		return
	}
	switch m.Reason {
	case signaling.JoinInvalid:
		s.onCodeGone()
	case signaling.JoinRateLimited:
		g.repeated = true
		s.askTimer.start(time.Duration(min(max(m.RetryAfter, 1), maxRetryAfter))*time.Second, s.ask)
	default:
		pause := firstJoinPause
		if g.repeated {
			pause = joinPause
		}
		g.hostLeft, g.repeated = false, true
		s.askTimer.start(pause, s.ask)
	}
}

// onCodeGone runs when the code no longer leads to the host. The guest stops
// joining, and without a link its session ends.
func (s *Session) onCodeGone() {
	switch {
	case s.isOpen():
		s.guest.stopped = true
	case s.guest.hostLeft:
		s.finish(SessionEnded{Outcome: OutcomeEnded})
	default:
		s.finish(SessionEnded{Outcome: OutcomeLost, Reason: signaling.JoinInvalid})
	}
}

// onHostLeft runs when the pairing has ended on the side of the host.
func (s *Session) onHostLeft(reason string) {
	left := reason == signaling.PeerLeftByLeave
	if s.isOpen() {
		if left {
			s.finish(SessionEnded{Outcome: OutcomeEnded})
		} else {
			s.ask()
		}
		return
	}
	s.dropLink()
	s.linkLimit.stop()
	switch {
	case !left:
		s.reportFailed(ReasonUnreachable)
		s.ask()
	case s.lastPeer == "":
		s.finish(SessionEnded{Outcome: OutcomeUnreachable})
	default:
		// The host may only have given up this attempt. The pause also keeps
		// the guest from joining in a loop.
		s.guest.hostLeft = true
		s.reportFailed(ReasonLeft)
		s.askTimer.start(joinPause, s.ask)
	}
}

// openLink offers a new link to the paired host, unless there is one.
func (s *Session) openLink() {
	if s.link != nil {
		return
	}
	if s.pair == nil {
		s.reportFailed(ReasonUnreachable)
		return
	}
	s.reportConnecting()
	s.startLink(NewLinkID())
	s.linkLimit.start(guestLinkLimit, func() {
		s.dropLink()
		s.openLink()
	})
}

// startCounting starts the time limit after which the guest gives up.
func (s *Session) startCounting() {
	g := &s.guest
	g.counting, g.counted, g.lastCounted = true, 0, s.clock.now()
	s.tick.start(countInterval, s.onTick)
}

// count adds the time since the last count, and ends the session at the limit.
func (s *Session) count() {
	g := &s.guest
	now := s.clock.now()
	g.counted += min(max(now.Sub(g.lastCounted), 0), maxCountStep)
	g.lastCounted = now
	switch {
	case g.counted < reconnectLimit:
	case s.lastPeer != "":
		s.finish(SessionEnded{Outcome: OutcomeLost})
	default:
		s.finish(SessionEnded{Outcome: OutcomeJoinFailed, Reason: signaling.JoinAway})
	}
}
