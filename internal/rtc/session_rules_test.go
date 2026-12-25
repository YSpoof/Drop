package rtc

import (
	"context"
	"fmt"
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"drop/internal/signaling"
	"drop/internal/transfer"
)

// A server that answers and then drops each connection is not dialed at the
// speed of the network.
func TestSessionServerThatDropsEachConnection(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	host.host()
	for dials := 1; dials <= 3; dials++ {
		srv.cut("host")
		host.expect(serverDown)
		host.waitRedial()
		host.advance(redialPause - time.Second)
		if n := srv.dials(); n != dials {
			t.Fatalf("%d connections before the pause was over, want %d", n, dials)
		}
		host.advance(time.Second)
		host.expect(serverUp)
	}
	// One that has lasted is replaced at once.
	host.advance(redialPause)
	srv.cut("host")
	host.expect(serverDown, serverUp)
}

// The pause that the server asks for stays between 1 and 900 seconds. The link
// works meanwhile, so no reconnect time counts.
func TestSessionRetryAfterIsBounded(t *testing.T) {
	srv := startServer(t)
	_, guest := startSession(t, srv)
	srv.cutOff("host")
	guest.expect(JoinFailed{Reason: signaling.JoinAway})
	for _, tt := range []struct {
		retryAfter int
		want       time.Duration
	}{
		{-5, time.Second}, {0, time.Second}, {60, time.Minute}, {901, 15 * time.Minute}, {math.MaxInt, 15 * time.Minute},
	} {
		joins := len(sent[signaling.Join](srv, "guest"))
		failed := signaling.JoinFailed{Reason: signaling.JoinRateLimited, RetryAfter: tt.retryAfter}
		guest.do(func(s *Session) { s.onMessage(s.server, failed) })
		guest.expect(JoinFailed{Reason: signaling.JoinRateLimited, RetryAfter: tt.retryAfter})
		guest.advance(tt.want - time.Millisecond)
		expectSent[signaling.Join](t, srv, "guest", joins)
		guest.advance(time.Millisecond)
		guest.expect(JoinFailed{Reason: signaling.JoinAway}) // the answer to the next join
		expectSent[signaling.Join](t, srv, "guest", joins+1)
	}
}

// Messages for the other role change nothing.
func TestSessionMessagesOfTheOtherRole(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	stranger := signaling.Peer{DeviceID: "stranger", Name: "stranger"}
	for _, tt := range []struct {
		client   *testClient
		messages []signaling.Message
	}{
		{guest, []signaling.Message{
			signaling.Code{Code: "none", Token: "none"}, signaling.HostFailed{Reason: signaling.HostUnavailable},
			signaling.Paired{Role: signaling.RoleHost, Peer: stranger},
		}},
		{host, []signaling.Message{
			signaling.JoinFailed{Reason: signaling.JoinInvalid},
			signaling.Paired{Role: signaling.RoleGuest, Peer: stranger, Token: "none"},
		}},
	} {
		before := tt.client.kept()
		for _, m := range tt.messages {
			tt.client.do(func(s *Session) { s.onMessage(s.server, m) })
		}
		if after := tt.client.kept(); after != before {
			t.Errorf("%s keeps %+v, before %+v", tt.client.device, after, before)
		}
		tt.client.do(func(s *Session) {
			if s.pair == nil || s.askTimer.running() {
				t.Errorf("%s: pair %v, waiting %v", tt.client.device, s.pair, s.askTimer.running())
			}
		})
		tt.client.expectNothing()
		tt.client.expectRunning()
	}
	host.breakLink() // Both still know their peer.
	host.expect(guest.reconnecting(), guest.connecting(), guest.connected(transfer.PeerReturned))
}

// The link is lost, the devices are paired again, this device loses the server,
// and the peer never returns.
func TestSessionPeerGoneAfterANewPairing(t *testing.T) {
	for _, offered := range []bool{false, true} {
		t.Run(fmt.Sprintf("host, link offered %v", offered), func(t *testing.T) {
			srv := startServer(t)
			host := srv.client("host")
			code := host.host()
			guest := srv.raw("guest")
			guest.send(signaling.Join{Code: code})
			rawNext[signaling.Paired](guest)
			link := guest.offer()
			sendControl(t, link, peerHello("guest"))
			connecting, connected := host.peer("guest", LinkConnecting, ""), host.peer("guest", LinkConnected, "")
			reconnecting := host.peer("guest", LinkReconnecting, "")
			connected.Peer = transfer.PeerNew
			host.expect(connecting, connected)
			host.blocked.Store(true)
			closeInTime(t, link)
			host.expect(reconnecting)
			guest.close()
			guest = srv.raw("guest")
			guest.send(signaling.Join{Code: code})
			host.expect(connecting)
			if offered {
				answers := len(srv.descriptions("host"))
				guest.newLink(NewLinkID(), true)
				eventually(t, "answer", func() bool { return len(srv.descriptions("host")) > answers })
			}

			srv.cut("host")
			guest.close()
			host.expect(serverDown)
			if !offered {
				host.expect(reconnecting)
			}
			host.waitRedial()
			host.advance(redialPause)
			host.expect(serverUp)
			if offered {
				// The link may still open until its time limit.
				host.expectNothing()
				host.advance(hostLinkLimit)
				host.expect(reconnecting)
			}
			host.advance(time.Hour)
			host.expectNothing()
			host.expectRunning()
		})
	}
	t.Run("guest", func(t *testing.T) {
		srv := startServer(t)
		host, link, guest := startWithScriptedHost(t, srv)
		closeInTime(t, link)
		guest.expect(guest.peer("host", LinkReconnecting, ""), guest.peer("host", LinkConnecting, ""))
		srv.cutOff("guest")
		host.close()
		// The offered link may still open until its time limit.
		guest.expect(serverDown)
		guest.expectNothing()
		guest.advance(guestLinkLimit)
		guest.skipTo(guest.peer("host", LinkReconnecting, ""))
		guest.advance(reconnectLimit)
		guest.skipTo(SessionEnded{Outcome: OutcomeLost})
		for _, e := range guest.all {
			if s, ok := e.(LinkState); ok && s.State == LinkWaiting {
				t.Errorf("a guest reported %+v", s)
			}
		}
	})
}

// The pause counts from the start of the attempt, without the time that Hello
// takes.
func TestSessionRedialPauseCountsFromTheDial(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	asked, answer := make(chan struct{}, 10), make(chan struct{})
	host.onHello = func(context.Context) {
		asked <- struct{}{}
		<-answer
	}
	gate := make(chan struct{})
	srv.gate = gate
	host.run(Kept{Role: signaling.RoleHost})
	<-asked
	host.advance(time.Minute)
	close(answer)
	eventually(t, "attempt to connect", func() bool { return srv.dials() == 1 })
	host.advance(redialPause - time.Second)
	close(gate)
	host.expect(serverUp)
	if _, ok := host.next().(Code); !ok {
		t.Fatal("the host got no code")
	}
	host.advance(time.Second - time.Millisecond)
	srv.cut("host")
	host.expect(serverDown)
	host.waitRedial() // 1 ms too young
	host.advance(redialPause)
	host.expect(serverUp)

	host.advance(redialPause)
	srv.cut("host")
	host.expect(serverDown, serverUp)
}

// Requirement "New link after a loss": the pause after a link that did not open.
func TestSessionLinkRetry(t *testing.T) {
	srv := startServer(t)
	host := srv.raw("host")
	host.send(signaling.Host{})
	guest := srv.client("guest")
	guest.join(rawNext[signaling.Code](host).Code)
	rawNext[signaling.Paired](host)
	offer := <-host.signals
	answer, err := Encode(Description{Link: offer.LinkID(), Description: webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer, SDP: "nonsense",
	}})
	if err != nil {
		t.Fatal(err)
	}
	host.send(signaling.Signal{Data: answer})
	guest.linkFailed()
	guest.advance(linkRetryPause - time.Millisecond)
	if ids := srv.descriptions("guest"); len(ids) != 1 {
		t.Errorf("guest offered links %v before the pause was over", ids)
	}
	guest.advance(time.Millisecond)
	eventually(t, "second offer", func() bool { return len(srv.descriptions("guest")) == 2 })
	expectSent[signaling.Join](t, srv, "guest", 1)
	guest.expect(serverUp, guest.peer("host", LinkConnecting, ""))
	guest.expectNothing()
}

// A guest that sends many offers gets a few connections at a time, and none for
// an offer that another one has replaced.
func TestSessionFloodOfOffers(t *testing.T) {
	const offers = 50
	srv := startServer(t)
	host := srv.client("host")
	var created atomic.Int32
	release := make(chan struct{})
	host.onNewLink = func() {
		created.Add(1)
		<-release
	}
	code := host.host()
	guest := srv.raw("guest")
	guest.send(signaling.Join{Code: code})
	rawNext[signaling.Paired](guest)
	host.expect(host.peer("guest", LinkConnecting, ""))

	sample := newOutbox()
	newTestLink(t, LinkConfig{ID: NewLinkID(), Guest: true, Send: sample.send})
	offer := sample.all()[0].(Description)
	for i := range offers {
		offer.Link = NewLinkID()
		data, err := Encode(offer)
		if err != nil {
			t.Fatal(err)
		}
		guest.send(signaling.Signal{Data: data})
		if i < maxLinks {
			eventually(t, "connection", func() bool { return int(created.Load()) == i+1 })
		}
	}
	eventually(t, "last offer", func() (last bool) {
		host.do(func(s *Session) { last = s.link != nil && s.link.id == offer.Link })
		return last
	})
	if n := created.Load(); n != maxLinks {
		t.Errorf("%d connections at a time, want %d", n, maxLinks)
	}
	close(release)
	eventually(t, "answer to the last offer", func() bool { return len(srv.descriptions("host")) > 0 })
	if ids := srv.descriptions("host"); len(ids) != 1 || ids[0] != offer.Link {
		t.Errorf("host answered %v, want only %s", ids, offer.Link)
	}
	if n := created.Load(); n != maxLinks+1 {
		t.Errorf("%d connections in total, want %d", n, maxLinks+1)
	}

	for len(guest.signals) > 0 { // the answer to the last offer
		<-guest.signals
	}
	link := guest.offer()
	sendControl(t, link, peerHello("guest"))
	connected := host.peer("guest", LinkConnected, "")
	connected.Peer = transfer.PeerNew
	host.expect(connected)
}
