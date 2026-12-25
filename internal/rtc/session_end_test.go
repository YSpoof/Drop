package rtc

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"drop/internal/signaling"
	"drop/internal/transfer"
)

// The user ends a session whose first contact is not over.
func TestSessionEndBeforeTheFirstContact(t *testing.T) {
	t.Run("hello", func(t *testing.T) {
		srv := startServer(t)
		host := srv.client("host")
		asked := make(chan struct{})
		host.onHello = func(ctx context.Context) {
			close(asked)
			<-ctx.Done()
		}
		host.run(Kept{Role: signaling.RoleHost})
		<-asked
		host.session.End()
		host.expectEnd(SessionEnded{Outcome: OutcomeEnded})
	})
	t.Run("dial", func(t *testing.T) {
		srv := startServer(t)
		srv.set(&srv.silent, true)
		host := srv.client("host")
		host.run(Kept{Role: signaling.RoleHost})
		eventually(t, "attempt to connect", func() bool { return srv.dials() == 1 })
		host.session.End()
		host.expectEnd(SessionEnded{Outcome: OutcomeEnded})
	})
}

func TestSessionEndTwice(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	host.session.End()
	host.session.End()
	host.expectEnd(SessionEnded{Outcome: OutcomeEnded})
	host.session.End()
	host.expectNothing()
	guest.expectEnd(SessionEnded{Outcome: OutcomeEnded})
	expectSent[signaling.Unhost](t, srv, "host", 1)
}

func TestSessionEndFromOnEvent(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	host.engine.Emit(host.session.End)
	host.expectEnd(SessionEnded{Outcome: OutcomeEnded})
	guest.expectEnd(SessionEnded{Outcome: OutcomeEnded})
}

// startEnding connects two clients and returns the one whose user ends the
// session first.
func startEnding(t *testing.T, srv *testServer, role string) (ending, other *testClient) {
	t.Helper()
	host, guest := startSession(t, srv)
	if role == signaling.RoleHost {
		return host, guest
	}
	return guest, host
}

// The server and the peer learn of the end at once, also when the link does not
// deliver the bye. The session waits at most 2 seconds for its link. Another End
// meanwhile changes nothing.
func TestSessionEndWithALinkThatDoesNotEnd(t *testing.T) {
	for _, role := range []string{signaling.RoleHost, signaling.RoleGuest} {
		t.Run(role, func(t *testing.T) {
			srv := startServer(t)
			ending, other := startEnding(t, srv, role)
			release := sync.OnceFunc(ending.holdEngine()) // It cannot send the bye.
			defer release()
			ending.session.End()
			waitSent[signaling.Leave](t, srv, role, 1)
			if role == signaling.RoleHost {
				waitSent[signaling.Unhost](t, srv, role, 1)
			}
			<-other.session.ending
			ending.session.End()

			ending.expire(byeLimit)
			release()
			ending.expectEnd(SessionEnded{Outcome: OutcomeEnded})
			other.expectEnd(SessionEnded{Outcome: OutcomeEnded})
			expectSent[signaling.Leave](t, srv, role, 1)
		})
	}
}

// The peer learns of the end from the server, while many offers and the bye
// still wait in its link.
func TestSessionEndBehindManyOffers(t *testing.T) {
	for _, role := range []string{signaling.RoleHost, signaling.RoleGuest} {
		t.Run(role, func(t *testing.T) {
			srv := startServer(t)
			ending, other := startEnding(t, srv, role)
			release := sync.OnceFunc(other.holdEngine())
			defer release()
			for i := range 1000 {
				if _, err := ending.engine.AddText(fmt.Sprint(i)); err != nil {
					t.Fatal(err)
				}
			}
			ending.session.End()
			<-other.session.ending
			release()
			other.expectEnd(SessionEnded{Outcome: OutcomeEnded})
			ending.expectEnd(SessionEnded{Outcome: OutcomeEnded})
			other.waitItem(func(e transfer.Event) bool {
				offer, ok := e.(transfer.OfferReceived)
				return ok && offer.Text == "0"
			})
		})
	}
}

// The user of the peer ends the session right after the link has opened there.
// The leave arrives before the hello on the link.
func TestSessionLeaveBeforeTheHello(t *testing.T) {
	tests := []struct {
		name  string
		after func(c *testClient, link *Link) // what follows the leave
		ended bool                            // the peer had the link open
	}{
		{"hello and bye", func(c *testClient, link *Link) {
			sendControl(c.t, link, peerHello("peer"), transfer.Bye{})
		}, true},
		{"nothing", func(c *testClient, _ *Link) { c.advance(byeLimit) }, false},
		{"end of the link", func(c *testClient, link *Link) { closeInTime(c.t, link) }, false},
	}
	for _, tt := range tests {
		// check runs when the peer has the hello of c.
		check := func(t *testing.T, c *testClient, peer *rawPeer, link *Link, otherwise any) {
			receive(t, link.Control())
			c.expect(c.peer("peer", LinkConnecting, ""))
			peer.send(signaling.Leave{})
			c.waitUnpaired()
			c.expectNothing()
			tt.after(c, link)
			if !tt.ended {
				c.expect(otherwise)
				return
			}
			connected := c.peer("peer", LinkConnected, "")
			connected.Peer = transfer.PeerNew
			c.expect(connected)
			c.expectEnd(SessionEnded{Outcome: OutcomeEnded})
		}
		t.Run("host, "+tt.name, func(t *testing.T) {
			srv := startServer(t)
			host := srv.client("host")
			code := host.host()
			peer := srv.raw("peer")
			peer.send(signaling.Join{Code: code})
			rawNext[signaling.Paired](peer)
			check(t, host, peer, peer.offer(), host.peer("peer", LinkWaiting, ReasonLeft))
		})
		t.Run("guest, "+tt.name, func(t *testing.T) {
			srv := startServer(t)
			peer := srv.raw("peer")
			peer.send(signaling.Host{})
			guest := srv.client("guest")
			guest.join(rawNext[signaling.Code](peer).Code)
			guest.expect(serverUp)
			check(t, guest, peer, peer.answer(), SessionEnded{Outcome: OutcomeUnreachable})
		})
	}
}

// A guest that joins again right after it left gets a new link, which the
// earlier leave does not end.
func TestSessionJoinAgainAfterLeaving(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	code := host.host()
	guest := srv.raw("guest")
	guest.send(signaling.Join{Code: code})
	rawNext[signaling.Paired](guest)
	receive(t, guest.offer().Control())
	guest.send(signaling.Leave{})
	host.waitUnpaired()
	guest = srv.raw("guest")
	guest.send(signaling.Join{Code: code})
	rawNext[signaling.Paired](guest)
	sendControl(t, guest.offer(), peerHello("guest"))
	connected := host.peer("guest", LinkConnected, "")
	connected.Peer = transfer.PeerNew
	host.expect(host.peer("guest", LinkConnecting, ""), connected)
	host.expectNothing()
	host.expectRunning()
}

// The last peer leaves before its hello on a new link has arrived, and another
// device joins while the host waits for that hello.
func TestSessionAnotherGuestAfterTheLastPeerLeft(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	code := host.host()
	guest := srv.raw("guest")
	guest.send(signaling.Join{Code: code})
	rawNext[signaling.Paired](guest)
	link := guest.offer()
	sendControl(t, link, peerHello("guest"))
	connected := host.peer("guest", LinkConnected, "")
	connected.Peer = transfer.PeerNew
	host.expect(host.peer("guest", LinkConnecting, ""), connected)
	closeInTime(t, link)
	receive(t, guest.offer().Control())
	guest.send(signaling.Leave{})
	host.waitUnpaired()
	host.expect(host.peer("guest", LinkReconnecting, ""), host.peer("guest", LinkConnecting, ""))
	host.expectNothing()

	other := srv.raw("other")
	other.send(signaling.Join{Code: code})
	rawNext[signaling.Paired](other)
	host.expectEnd(SessionEnded{Outcome: OutcomeEnded})
	// The server ignores unhost during a pairing.
	expectSent[signaling.Leave](t, srv, "host", 1)
	expectSent[signaling.Unhost](t, srv, "host", 1)
	if m := rawNext[signaling.PeerLeft](other); m.Reason != signaling.PeerLeftByLeave {
		t.Errorf("the other device received %+v", m)
	}
}

// The end of a session waits at most 2 seconds for the server too.
func TestSessionEndWithASilentServer(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	host.host()
	srv.freeze("host")
	host.session.End()
	<-host.session.ending
	eventually(t, "wait for the server", func() bool { return host.limit(byeLimit) != nil })
	host.session.End()
	host.expire(byeLimit)
	host.expectEnd(SessionEnded{Outcome: OutcomeEnded})
}

// linkFailed waits until the current link of a guest has failed and the pause
// before the next one runs.
func (c *testClient) linkFailed() {
	c.t.Helper()
	eventually(c.t, "failed link of "+c.device, func() (failed bool) {
		c.do(func(s *Session) { failed = s.link == nil && s.linkLimit.running() })
		return failed
	})
}

// An ICE server that pion refuses fails each link at once.
func TestSessionRefusedICEServer(t *testing.T) {
	srv := startServer(t, signaling.ICEServer{URLs: []string{"nonsense"}})
	host, guest := srv.client("host"), srv.client("guest")
	guest.join(host.host())
	guest.expect(serverUp, host.connecting())
	host.expect(guest.connecting())
	for range 3 {
		guest.linkFailed()
		guest.advance(linkRetryPause)
	}
	guest.expectNothing()
	guest.advance(guestLinkLimit)
	guest.expectEnd(SessionEnded{Outcome: OutcomeUnreachable})
	host.expect(guest.waiting(ReasonUnreachable))
	if ids := srv.descriptions("guest"); len(ids) != 0 {
		t.Errorf("guest offered links %v", ids)
	}
}

// A link that fails after its pairing has gone ends the attempt. The peer opens
// the channels and sends no hello.
func TestSessionLinkFailsWithoutAPairing(t *testing.T) {
	for _, tt := range []struct {
		name, keptPeer string
		want           LinkState
	}{
		{"last peer", "guest", LinkState{State: LinkReconnecting}},
		{"other device", "", LinkState{State: LinkWaiting, Reason: ReasonUnreachable}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t)
			host := srv.client("host")
			host.run(Kept{Role: signaling.RoleHost, PeerID: tt.keptPeer})
			if tt.keptPeer != "" {
				host.expect(LinkState{State: LinkReconnecting, DeviceID: tt.keptPeer})
			}
			host.expect(serverUp)
			guest := srv.raw("guest")
			guest.send(signaling.Join{Code: host.next().(Code).Code})
			rawNext[signaling.Paired](guest)
			host.expect(host.peer("guest", LinkConnecting, ""))
			link := guest.offer()
			if m, err := transfer.Decode(receive(t, link.Control())); err != nil {
				t.Fatalf("host sent %v, %v", m, err)
			}
			srv.cut("host")
			host.expect(serverDown)
			host.expectNothing()

			closeInTime(t, link)
			want := tt.want
			want.DeviceID, want.PeerName = "guest", "guest's name"
			host.expect(want)
			host.advance(hostLinkLimit)
			host.expect(serverUp)
			host.expectNothing()
		})
	}
}
