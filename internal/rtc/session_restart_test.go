package rtc

import (
	"context"
	"testing"
	"time"

	"drop/internal/signaling"
	"drop/internal/transfer"
)

// replace stops the server and starts one that knows no codes. The clients that
// are named wait for their next attempt to connect.
func (srv *testServer) replace(clients ...*testClient) {
	srv.t.Helper()
	srv.stop()
	for _, c := range clients {
		c.waitRedial()
	}
	srv.forget(1)
	srv.start()
}

// expectNewCode connects a host to a replaced server, which gives it another
// code than before.
func (c *testClient) expectNewCode(before string) (code string) {
	c.t.Helper()
	c.advance(redialPause)
	c.expect(serverUp)
	code = c.next().(Code).Code
	if code == before {
		c.t.Fatalf("the new code %s is the old one", code)
	}
	return code
}

// startBlocked pairs a new host with a new guest whose links find no path. It
// returns when the host has answered the offer.
func startBlocked(t *testing.T, srv *testServer) (host, guest *testClient, code string) {
	t.Helper()
	host, guest = srv.client("host"), srv.client("guest")
	guest.blocked.Store(true)
	code = host.host()
	guest.join(code)
	guest.expect(serverUp, host.connecting())
	host.expect(guest.connecting())
	eventually(t, "answer", func() bool { return len(srv.descriptions("host")) == 1 })
	return host, guest, code
}

// Requirement "Joining again": after invalid, a guest without a working link
// ends with lost, also when its first link was still to open. A replaced server
// knows neither the code nor the token, and the host waits with a new code.
func TestSessionServerReplacedBeforeTheFirstLink(t *testing.T) {
	srv := startServer(t)
	host, guest, code := startBlocked(t, srv)
	srv.replace(host, guest)
	host.expect(serverDown)
	guest.expect(serverDown)
	newCode := host.expectNewCode(code)
	guest.advance(redialPause)
	guest.expect(serverUp, JoinFailed{Reason: signaling.JoinInvalid})
	guest.expectEnd(SessionEnded{Outcome: OutcomeLost, Reason: signaling.JoinInvalid})
	joins := expectSent[signaling.Join](t, srv, "guest", 2)
	if joins[1].Code != code || joins[1].Token == "" {
		t.Errorf("second join %+v, want the old code and its token", joins[1])
	}

	host.advance(hostLinkLimit - redialPause)
	host.expect(guest.waiting(ReasonUnreachable))
	host.expectNothing()
	host.expectRunning()
	guest.blocked.Store(false)
	guest.join(newCode)
	guest.expect(serverUp, host.connecting(), host.connected(transfer.PeerNew))
	host.expect(guest.connecting(), guest.connected(transfer.PeerNew))
}

// Requirement "Time limit to open a link": the limit also runs while the server
// is away.
func TestSessionServerAwayBeforeTheFirstLink(t *testing.T) {
	srv := startServer(t)
	_, guest, _ := startBlocked(t, srv)
	srv.stop()
	guest.expect(serverDown)
	for range 5 {
		guest.waitRedial()
		guest.advance(redialPause)
	}
	guest.waitRedial()
	guest.expectNothing()
	guest.advance(redialPause)
	guest.expectEnd(SessionEnded{Outcome: OutcomeUnreachable})
}

// Requirement "Failed start of a session": the answer to the first join decides.
func TestSessionServerReplacedDuringTheFirstJoin(t *testing.T) {
	invalid := SessionEnded{Outcome: OutcomeJoinFailed, Reason: signaling.JoinInvalid}
	t.Run("before the guest connects", func(t *testing.T) {
		srv := startServer(t)
		host, guest := srv.client("host"), srv.client("guest")
		code := host.host()
		srv.replace(host)
		host.expect(serverDown)
		host.expectNewCode(code)
		guest.join(code)
		guest.expect(serverUp, JoinFailed{Reason: signaling.JoinInvalid})
		guest.expectEnd(invalid)
		host.expectNothing()
	})
	t.Run("before the answer", func(t *testing.T) {
		srv := startServer(t)
		host, guest := srv.client("host"), srv.client("guest")
		code := host.host()
		joining := make(chan struct{})
		guest.change = func(cfg *Config) {
			withTimeout, calls := cfg.clock.withTimeout, 0
			cfg.clock.withTimeout = func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
				// The first call is for the dial, and the second for the join.
				if calls++; calls == 2 {
					srv.freeze("guest")
					close(joining)
				}
				return withTimeout(ctx, d)
			}
		}
		guest.join(code)
		<-joining
		srv.replace(host)
		srv.cut("guest")
		guest.expect(serverUp)
		guest.expectEnd(SessionEnded{Outcome: OutcomeServerUnreachable})
		host.expect(serverDown)
		host.expectNewCode(code)
		host.expectNothing()
	})
	t.Run("while the host is away", func(t *testing.T) {
		srv := startServer(t)
		guest, _ := hostGoesAway(t, srv)
		srv.replace(guest)
		guest.advance(redialPause)
		guest.expect(serverDown, serverUp, JoinFailed{Reason: signaling.JoinInvalid})
		guest.expectEnd(invalid)
	})
}

// Requirement "Joining again": the server is replaced between two joins of a
// guest that has lost its link. The next join is still sent at its time.
func TestSessionServerReplacedBetweenTwoJoins(t *testing.T) {
	pauses := []time.Duration{firstJoinPause, joinPause, joinPause}
	for answered, pause := range pauses {
		t.Run(pause.String(), func(t *testing.T) {
			srv, guest := startHostless(t)
			for _, p := range pauses[:answered] {
				guest.expectJoinAfter(p)
				guest.expect(JoinFailed{Reason: signaling.JoinAway})
			}
			joins := len(sent[signaling.Join](srv, "guest"))
			srv.replace(guest)
			guest.advance(redialPause)
			guest.expect(serverDown, serverUp)
			if rest := pause - redialPause; rest > 0 {
				guest.advance(rest - time.Millisecond)
				guest.expectNothing()
				expectSent[signaling.Join](t, srv, "guest", joins)
				guest.advance(time.Millisecond)
			}
			guest.expect(JoinFailed{Reason: signaling.JoinInvalid})
			guest.expectEnd(SessionEnded{Outcome: OutcomeLost, Reason: signaling.JoinInvalid})
		})
	}
}
