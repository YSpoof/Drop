package rtc

import (
	"testing"
	"time"

	"drop/internal/signaling"
	"drop/internal/transfer"
)

// startHostless returns a guest that has lost its link and whose host is away.
func startHostless(t *testing.T) (srv *testServer, guest *testClient) {
	t.Helper()
	srv = startServer(t)
	host, link, guest := startWithScriptedHost(t, srv)
	closeInTime(t, link)
	guest.expect(guest.peer("host", LinkReconnecting, ""), guest.peer("host", LinkConnecting, ""))
	host.close()
	guest.expect(guest.peer("host", LinkReconnecting, ""), JoinFailed{Reason: signaling.JoinAway})
	return srv, guest
}

func (c *testClient) counted() (counted time.Duration) {
	c.do(func(s *Session) { counted = s.guest.counted })
	return counted
}

func (c *testClient) expectRunning() {
	c.t.Helper()
	c.settle()
	select {
	case <-c.session.ending:
		c.t.Fatalf("the session of %s has ended", c.device)
	default:
	}
}

// Requirement "Reconnect time limit", scenario "Host never returns".
func TestSessionHostNeverReturns(t *testing.T) {
	_, guest := startHostless(t)
	guest.advance(10*time.Minute - time.Second)
	guest.expectRunning()
	guest.advance(time.Second)
	guest.expectLast(SessionEnded{Outcome: OutcomeLost})
}

// Requirement "Reconnect time limit", scenario "Phone locked".
func TestSessionPhoneLocked(t *testing.T) {
	_, guest := startHostless(t)
	guest.advance(time.Minute)
	guest.sleep(30 * time.Minute)
	guest.advance(8 * time.Minute)
	guest.expectRunning()
	guest.advance(time.Minute)
	guest.expectLast(SessionEnded{Outcome: OutcomeLost})
}

// Requirement "Counting the reconnect time", scenario "Laptop that slept".
func TestSessionLaptopThatSlept(t *testing.T) {
	srv, guest := startHostless(t)
	joins := len(sent[signaling.Join](srv, "guest"))
	guest.sleep(2 * time.Hour)
	guest.advance(countInterval)
	if got := guest.counted(); got != time.Minute {
		t.Errorf("counted %v after 2 hours of sleep", got)
	}
	guest.advance(10 * time.Second)
	waitSent[signaling.Join](t, srv, "guest", joins+1)
	guest.expectRunning()
}

// Requirement "Counting the reconnect time", scenario "Clock set back".
func TestSessionClockSetBack(t *testing.T) {
	_, guest := startHostless(t)
	for i, step := range []struct{ change, want time.Duration }{
		{0, 5 * time.Second}, {-time.Hour, 5 * time.Second}, {0, 10 * time.Second},
	} {
		guest.sleep(step.change)
		guest.advance(countInterval)
		if got := guest.counted(); got != step.want {
			t.Errorf("run %d: counted %v, want %v", i, got, step.want)
		}
	}
}

// Requirement "Restored session", scenario "Host away".
func TestSessionRestoredHostAway(t *testing.T) {
	restored := LinkState{State: LinkReconnecting, DeviceID: "host"}
	tests := []struct {
		reason  string
		prepare func(srv *testServer, host *rawPeer, code string)
	}{
		{signaling.JoinAway, func(_ *testServer, host *rawPeer, _ string) {
			host.close()
		}},
		{signaling.JoinBusy, func(srv *testServer, host *rawPeer, code string) {
			other := srv.raw("other")
			other.send(signaling.Join{Code: code})
			rawNext[signaling.Paired](other)
		}},
		{signaling.JoinRateLimited, func(srv *testServer, _ *rawPeer, _ string) {
			guesser := srv.raw("guesser")
			for range 5 {
				guesser.send(signaling.Join{Code: "none"})
				rawNext[signaling.JoinFailed](guesser)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.reason, func(t *testing.T) {
			srv := startServer(t)
			host := srv.raw("host")
			host.send(signaling.Host{})
			code := rawNext[signaling.Code](host).Code
			tt.prepare(srv, host, code)
			if tt.reason == signaling.JoinAway {
				eventually(t, "reservation", func() bool {
					probe := srv.raw("probe")
					defer probe.close()
					probe.send(signaling.Join{Code: code})
					m, ok := (<-probe.messages).(signaling.JoinFailed)
					return ok && m.Reason == signaling.JoinAway
				})
			}

			guest := srv.client("guest")
			guest.run(Kept{Role: signaling.RoleGuest, Code: code, Token: "old", PeerID: "host"})
			guest.expect(restored, serverUp)
			failed := guest.next().(JoinFailed)
			if failed.Reason != tt.reason {
				t.Fatalf("first answer %+v", failed)
			}
			pause := firstJoinPause
			if tt.reason == signaling.JoinRateLimited {
				pause = time.Duration(failed.RetryAfter) * time.Second
			}
			guest.advance(pause - time.Second)
			guest.expectNothing()
			expectSent[signaling.Join](t, srv, "guest", 1)
			guest.advance(time.Second)
			if failed := guest.next().(JoinFailed); failed.Reason != tt.reason {
				t.Errorf("second answer %+v", failed)
			}
			expectSent[signaling.Join](t, srv, "guest", 2)
		})
	}
}

// Requirement "Restored session", scenario "Code of a stranger".
func TestSessionRestoredCodeOfAStranger(t *testing.T) {
	srv := startServer(t)
	stranger := srv.raw("stranger")
	stranger.send(signaling.Host{})
	guest := srv.client("guest")
	guest.run(Kept{Role: signaling.RoleGuest, Code: rawNext[signaling.Code](stranger).Code, Token: "old", PeerID: "host"})
	guest.expect(LinkState{State: LinkReconnecting, DeviceID: "host"}, serverUp)
	guest.expectEnd(SessionEnded{Outcome: OutcomeLost, Reason: signaling.JoinInvalid})
	rawNext[signaling.Paired](stranger)
	if m := rawNext[signaling.PeerLeft](stranger); m.Reason != signaling.PeerLeftByLeave {
		t.Errorf("stranger received %+v", m)
	}
	if ids := srv.descriptions("guest"); len(ids) != 0 {
		t.Errorf("guest offered links %v", ids)
	}
}

// Requirement "Restored session", scenario "No free code".
func TestSessionRestoredNoFreeCode(t *testing.T) {
	srv := startServer(t)
	srv.takeAllCodes()
	host := srv.client("host")
	host.run(Kept{Role: signaling.RoleHost, Code: "0000", Token: "old", PeerID: "guest"})
	host.expect(LinkState{State: LinkReconnecting, DeviceID: "guest"}, serverUp)
	eventually(t, "pause", func() (waiting bool) {
		host.do(func(s *Session) { waiting = s.askTimer.running() })
		return waiting
	})
	host.advance(14 * time.Second)
	expectSent[signaling.Host](t, srv, "host", 1)
	host.advance(time.Second)
	waitSent[signaling.Host](t, srv, "host", 2)
	host.expectNothing()
	host.expectRunning()
}

// Requirement "Restored session", scenario "Slow link of a restored host".
func TestSessionSlowLinkOfARestoredHost(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	host.blocked.Store(true)
	host.run(Kept{Role: signaling.RoleHost, PeerID: "guest"})
	host.expect(LinkState{State: LinkReconnecting, DeviceID: "guest"}, serverUp)
	guest := srv.raw("guest")
	guest.send(signaling.Join{Code: host.next().(Code).Code})
	rawNext[signaling.Paired](guest)
	host.expect(host.peer("guest", LinkConnecting, ""))
	guest.newLink(NewLinkID(), true)
	eventually(t, "answer", func() bool { return len(srv.descriptions("host")) == 1 })

	hasLink := func() (has bool) {
		host.do(func(s *Session) { has = s.link != nil })
		return has
	}
	host.advance(34 * time.Second)
	if !hasLink() {
		t.Error("the link ended before the time limit")
	}
	host.advance(time.Second)
	if hasLink() {
		t.Error("the link is still there after the time limit")
	}
	host.expectNothing()
	expectSent[signaling.Leave](t, srv, "host", 0)
}

// Requirement "Attempt given up by the host", scenario "Restarted host".
func TestSessionRestartedHost(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	kept := host.kept()
	kept.PeerID = ""
	restarted := srv.client("host")
	restarted.blocked.Store(true)
	restarted.run(kept) // ends the first host program without a bye
	host.expectEnd(SessionEnded{Outcome: OutcomeReplaced})
	restarted.expect(serverUp, Code{Code: kept.Code}, guest.connecting())
	guest.skipTo(host.reconnecting())
	eventually(t, "offer to the restarted host", func() bool { return len(srv.descriptions("guest")) >= 2 })
	guest.advance(countInterval)
	counted := guest.counted()

	restarted.advance(35 * time.Second)
	restarted.expect(guest.waiting(ReasonUnreachable))
	waitSent[signaling.Leave](t, srv, "host", 1)
	guest.waitUnpaired()
	joins := len(sent[signaling.Join](srv, "guest"))
	restarted.blocked.Store(false)
	guest.advance(14 * time.Second)
	expectSent[signaling.Join](t, srv, "guest", joins)
	if got := guest.counted(); got <= counted {
		t.Errorf("reconnect time %v did not go on from %v", got, counted)
	}
	guest.advance(time.Second)
	guest.skipTo(host.connected(transfer.PeerRestarted))
	restarted.expect(guest.connecting(), guest.connected(transfer.PeerNew))
	guest.expectNothing()
}

// Requirement "Attempt given up by the host", scenario "Host ends the session
// while reconnecting".
func TestSessionHostEndsWhileReconnecting(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	guest.blocked.Store(true)
	host.breakLink()
	host.expect(guest.reconnecting(), guest.connecting())
	guest.expect(host.reconnecting(), host.connecting())
	host.session.End()
	host.expectEnd(SessionEnded{Outcome: OutcomeEnded})
	guest.expect(host.reconnecting())
	guest.advance(14 * time.Second)
	guest.expectNothing()
	expectSent[signaling.Join](t, srv, "guest", 1)
	guest.advance(time.Second)
	guest.expect(JoinFailed{Reason: signaling.JoinInvalid})
	guest.expectEnd(SessionEnded{Outcome: OutcomeEnded})
}

// Requirement "End of a guest without its user", scenario "Given up after a
// reload".
func TestSessionGivenUpAfterAReload(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	reloaded := srv.client("guest")
	reloaded.blocked.Store(true)
	reloaded.run(guest.kept())
	guest.expectEnd(SessionEnded{Outcome: OutcomeReplaced})
	host.expect(guest.reconnecting(), guest.connecting())
	reloaded.expect(LinkState{State: LinkReconnecting, DeviceID: "host"}, serverUp, host.connecting())
	eventually(t, "offer of the reloaded guest", func() bool { return len(srv.descriptions("guest")) >= 2 })

	reloaded.advance(10 * time.Minute)
	reloaded.expectEnd(SessionEnded{Outcome: OutcomeLost})
	expectSent[signaling.Leave](t, srv, "guest", 0)
	host.expect(guest.reconnecting())
	host.expectRunning()
	other := srv.client("other")
	other.join(host.kept().Code)
	host.expect(other.connecting(), other.connected(transfer.PeerNew))
}

// Requirement "Attempt given up by the host": a host that works with another
// device answers each pairing with leave.
func TestSessionJoinsAtMostEvery15Seconds(t *testing.T) {
	srv := startServer(t)
	host := srv.raw("host")
	host.send(signaling.Host{})
	guest := srv.client("guest")
	guest.run(Kept{Role: signaling.RoleGuest, Code: rawNext[signaling.Code](host).Code, Token: "old", PeerID: "host"})
	connecting, reconnecting := guest.peer("host", LinkConnecting, ""), guest.peer("host", LinkReconnecting, "")
	guest.expect(LinkState{State: LinkReconnecting, DeviceID: "host"}, serverUp)
	for joins := 1; joins <= 5; joins++ {
		rawNext[signaling.Paired](host)
		host.send(signaling.Leave{})
		guest.expect(connecting, reconnecting)
		eventually(t, "pause", func() (waiting bool) {
			guest.do(func(s *Session) { waiting = s.askTimer.running() })
			return waiting
		})
		guest.advance(joinPause - time.Second)
		expectSent[signaling.Join](t, srv, "guest", joins)
		guest.advance(time.Second)
	}
	guest.expect(connecting)
	guest.expectNothing()
}
