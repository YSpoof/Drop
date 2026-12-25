package rtc

import (
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"drop/internal/signaling"
	"drop/internal/transfer"
)

func TestSessionConnects(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	checkLink(t, host, guest)
	host.expectNothing()
	guest.expectNothing()
	if offers, answers := srv.descriptions("guest"), srv.descriptions("host"); len(offers) != 1 || len(answers) != 1 || offers[0] != answers[0] {
		t.Errorf("guest offered links %v, host answered %v", offers, answers)
	}
}

// The engine reports the first offers of a link after the session has reported
// the link, also when the session is slow and the offers are there already.
func TestSessionConnectedBeforeTheFirstOffers(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	code := host.host()
	guest := srv.raw("guest")
	guest.send(signaling.Join{Code: code})
	rawNext[signaling.Paired](guest)
	link := guest.offer()
	host.expect(host.peer("guest", LinkConnecting, ""))
	const count = 1000
	func() {
		// onOpen stops a timer, so it waits for the clock.
		host.fakeClock.mu.Lock()
		defer host.fakeClock.mu.Unlock()
		sendControl(t, link, peerHello("guest"))
		for i := range count {
			sendControl(t, link, transfer.TextOffer{ID: fmt.Sprintf("%032x", i), Text: fmt.Sprint(i)})
		}
		waitAcknowledged(t, link)
		time.Sleep(200 * time.Millisecond) // enough for an engine that does not wait
	}()
	host.waitItem(func(e transfer.Event) bool {
		offer, ok := e.(transfer.OfferReceived)
		return ok && offer.Text == fmt.Sprint(count-1)
	})
	host.mu.Lock()
	defer host.mu.Unlock()
	connected := slices.IndexFunc(host.all, func(e transfer.Event) bool {
		state, ok := e.(LinkState)
		return ok && state.State == LinkConnected
	})
	first := slices.IndexFunc(host.all, func(e transfer.Event) bool { _, ok := e.(transfer.OfferReceived); return ok })
	if connected < 0 || connected > first {
		t.Errorf("connected is event %d, the first offer event %d", connected, first)
	}
}

// Requirement "ICE servers", scenario "Configured server": pion asks the server
// for the public address.
func TestSessionConfiguredServer(t *testing.T) {
	stun, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stun.Close()
	srv := startServer(t, signaling.ICEServer{URLs: []string{"stun:" + stun.LocalAddr().String()}})
	startSession(t, srv)

	if err := stun.SetReadDeadline(time.Now().Add(testTimeout / 2)); err != nil {
		t.Fatal(err)
	}
	request := make([]byte, 1500)
	n, _, err := stun.ReadFrom(request)
	if err != nil {
		t.Fatalf("the STUN server was not asked: %v", err)
	}
	const binding, cookie = "\x00\x01", "\x21\x12\xa4\x42"
	if got := string(request[:n]); !strings.HasPrefix(got, binding) || got[4:8] != cookie {
		t.Errorf("received %x instead of a binding request", got)
	}
}

// Requirement "Time limit to open a link", scenario "No direct path", and
// requirement "End of a guest without its user", scenario "First link not
// possible".
func TestSessionNoDirectPath(t *testing.T) {
	srv := startServer(t)
	host, guest := srv.client("host"), srv.client("guest")
	guest.blocked.Store(true)
	code := host.host()
	guest.join(code)
	guest.expect(serverUp, host.connecting())
	host.expect(guest.connecting())

	guest.advance(29 * time.Second)
	guest.expectNothing()
	guest.advance(time.Second)
	guest.expectEnd(SessionEnded{Outcome: OutcomeUnreachable})
	host.expect(guest.waiting(ReasonUnreachable)) // peerLeft with reason disconnected
	expectSent[signaling.Leave](t, srv, "guest", 0)
	expectSent[signaling.Leave](t, srv, "host", 0)

	other := srv.client("other")
	other.join(code)
	other.expect(serverUp, host.connecting(), host.connected(transfer.PeerNew))
	host.expect(other.connecting(), other.connected(transfer.PeerNew))
}

// Requirement "Host after a failed link", scenario "Guest with a blocked
// network": this guest stays.
func TestSessionGuestWithABlockedNetwork(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	code := host.host()
	guest := srv.raw("guest")
	guest.send(signaling.Join{Code: code})
	rawNext[signaling.Paired](guest)
	host.expect(host.peer("guest", LinkConnecting, ""))

	host.advance(34 * time.Second)
	host.expectNothing()
	expectSent[signaling.Leave](t, srv, "host", 0)
	host.advance(time.Second)
	host.expect(host.peer("guest", LinkWaiting, ReasonUnreachable))
	if m := rawNext[signaling.PeerLeft](guest); m.Reason != signaling.PeerLeftByLeave {
		t.Errorf("guest received %+v", m)
	}

	other := srv.client("other")
	other.join(code)
	host.expect(other.connecting(), other.connected(transfer.PeerNew))
}

// Requirement "Host after a failed link", scenario "Several attempts after a
// loss".
func TestSessionSeveralAttemptsAfterALoss(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	code := host.host()
	guest := srv.raw("guest")
	guest.send(signaling.Join{Code: code})
	rawNext[signaling.Paired](guest)
	link := guest.offer()
	sendControl(t, link, peerHello("guest"))
	host.expect(host.peer("guest", LinkConnecting, ""), LinkState{
		State: LinkConnected, DeviceID: "guest", PeerName: "guest's name", Peer: transfer.PeerNew,
	})
	host.blocked.Store(true)
	closeInTime(t, link)
	host.expect(host.peer("guest", LinkReconnecting, ""))

	guest.close()
	guest = srv.raw("guest")
	guest.send(signaling.Join{Code: code})
	rawNext[signaling.Paired](guest)
	host.expect(host.peer("guest", LinkConnecting, ""))
	attempt := func(id string) {
		t.Helper()
		answers := len(srv.descriptions("host"))
		guest.newLink(id, true)
		eventually(t, "answer", func() bool { return len(srv.descriptions("host")) > answers })
	}
	attempt("00000000000000aa")
	host.advance(32 * time.Second)
	attempt("00000000000000bb")
	host.advance(34 * time.Second)
	host.do(func(s *Session) {
		if s.link == nil || s.link.id != "00000000000000bb" {
			t.Errorf("link %+v before the time limit", s.link)
		}
	})
	host.advance(time.Second)
	host.do(func(s *Session) {
		if s.link != nil {
			t.Error("the link is still there after the time limit")
		}
	})
	host.expectNothing()
	expectSent[signaling.Leave](t, srv, "host", 0)
}

// Requirement "Peer version mismatch", scenario "Newer host".
func TestSessionNewerHost(t *testing.T) {
	srv := startServer(t)
	host := srv.raw("host")
	host.send(signaling.Host{})
	guest := srv.client("guest")
	guest.join(rawNext[signaling.Code](host).Code)
	link := host.answer()
	newer := peerHello("host")
	newer.V = 3
	sendControl(t, link, newer)
	guest.expect(serverUp, guest.peer("host", LinkConnecting, ""))
	guest.expectEnd(SessionEnded{Outcome: OutcomeUpdateNeeded, PeerVersion: 3})
	if m, err := transfer.Decode(receive(t, link.Control())); err != nil || m.(transfer.Hello).V != 2 {
		t.Errorf("host received %+v, %v", m, err)
	}
	expectSent[signaling.Leave](t, srv, "guest", 0)
}

// Requirement "Peer version mismatch", scenario "Newer guest".
func TestSessionNewerGuest(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	code := host.host()
	guest := srv.raw("guest")
	guest.send(signaling.Join{Code: code})
	rawNext[signaling.Paired](guest)
	newer := peerHello("guest")
	newer.V = 3
	sendControl(t, guest.offer(), newer)
	host.expect(host.peer("guest", LinkConnecting, ""), LinkState{
		State: LinkWaiting, DeviceID: "guest", PeerName: "guest's name", Reason: ReasonUpdateNeeded, PeerVersion: 3,
	})
	guest.close()

	other := srv.client("other")
	eventually(t, "free code", func() bool {
		paired := true
		host.do(func(s *Session) { paired = s.pair != nil })
		return !paired
	})
	other.join(code)
	host.expect(other.connecting(), other.connected(transfer.PeerNew))
}

// Requirement "Intended end of a session", scenario "User ends the session", and
// requirement "Giving up a code", scenario "Host ends the session".
func TestSessionUserEndsTheSession(t *testing.T) {
	for _, side := range []string{"guest", "host"} {
		t.Run(side, func(t *testing.T) {
			srv := startServer(t)
			host, guest := startSession(t, srv)
			code := host.kept().Code
			ending, other := guest, host
			if side == "host" {
				ending, other = host, guest
			}
			ending.session.End()
			ending.expectEnd(SessionEnded{Outcome: OutcomeEnded})
			other.expectEnd(SessionEnded{Outcome: OutcomeEnded})
			expectSent[signaling.Join](t, srv, "guest", 1)
			expectSent[signaling.Unhost](t, srv, "host", 1)
			if side == "host" {
				expectSent[signaling.Leave](t, srv, "host", 1)
				expectSent[signaling.Leave](t, srv, "guest", 0)
			}

			late := srv.client("late")
			late.join(code)
			late.expect(serverUp, JoinFailed{Reason: signaling.JoinInvalid})
			late.expectEnd(SessionEnded{Outcome: OutcomeJoinFailed, Reason: signaling.JoinInvalid})
		})
	}
}

// The engine learns of the end of the session before the client does.
func TestSessionEndIsToldToTheEngine(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	startTransfer(t, host, guest)
	host.session.End()
	guest.expectEnd(SessionEnded{Outcome: OutcomeEnded})
	failed := slices.IndexFunc(guest.all, func(e transfer.Event) bool {
		s, ok := e.(transfer.ReceivedState)
		return ok && s.State == transfer.StateFailed && s.Reason == transfer.ReasonSessionEnded
	})
	if failed < 0 || failed > slices.Index(guest.all, transfer.Event(SessionEnded{Outcome: OutcomeEnded})) {
		t.Errorf("the download failed at event %d of %+v", failed, guest.all)
	}
}

// Requirement "Messages before the end of a link", scenario "Goodbye behind many
// offers". Without the leave, only the bye can end the session.
func TestSessionGoodbyeBehindManyOffers(t *testing.T) {
	for _, leave := range []bool{false, true} {
		t.Run(fmt.Sprintf("leave %v", leave), func(t *testing.T) {
			srv := startServer(t)
			host := srv.client("host")
			code := host.host()
			guest := srv.raw("guest")
			guest.send(signaling.Join{Code: code})
			rawNext[signaling.Paired](guest)
			link := guest.offer()
			sendControl(t, link, peerHello("guest"))
			host.expect(host.peer("guest", LinkConnecting, ""), LinkState{
				State: LinkConnected, DeviceID: "guest", PeerName: "guest's name", Peer: transfer.PeerNew,
			})
			release := host.holdEngine()
			for i := range 1000 {
				sendControl(t, link, transfer.TextOffer{ID: fmt.Sprintf("%032x", i), Text: fmt.Sprint(i)})
			}
			sendControl(t, link, transfer.Bye{})
			waitAcknowledged(t, link)
			closeInTime(t, link)
			if leave {
				// The session ends by the leave and waits for the link, whose
				// messages the engine has not handled yet.
				guest.send(signaling.Leave{})
				<-host.session.ending
				eventually(t, "wait for the link", func() bool { return host.limit(byeLimit) != nil })
			}
			release()
			host.expectEnd(SessionEnded{Outcome: OutcomeEnded})
		})
	}
}

// Requirement "Peer left the pairing", scenario "Peer leaves while
// reconnecting".
func TestSessionPeerLeavesWhileReconnecting(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	host.blocked.Store(true)
	guest.breakLink()
	host.expect(guest.reconnecting(), guest.connecting())
	guest.expect(host.reconnecting(), host.connecting())
	guest.session.End()
	guest.expectEnd(SessionEnded{Outcome: OutcomeEnded})
	host.expectEnd(SessionEnded{Outcome: OutcomeEnded})
}

// Requirement "Peer left the pairing", scenario "Guest cancels before the link
// opens".
func TestSessionGuestCancelsBeforeTheLinkOpens(t *testing.T) {
	srv := startServer(t)
	host, guest := srv.client("host"), srv.client("guest")
	guest.blocked.Store(true)
	code := host.host()
	guest.join(code)
	host.expect(guest.connecting())
	guest.expect(serverUp, host.connecting())
	guest.session.End()
	guest.expectEnd(SessionEnded{Outcome: OutcomeEnded})
	host.expect(guest.waiting(ReasonLeft))

	guest.blocked.Store(false)
	guest.join(code)
	host.expect(guest.connecting(), guest.connected(transfer.PeerNew))
}

// Requirement "Peer left the pairing", scenario "Host gives up the first link".
func TestSessionHostGivesUpTheFirstLink(t *testing.T) {
	srv := startServer(t)
	host := srv.raw("host")
	host.send(signaling.Host{})
	guest := srv.client("guest")
	guest.join(rawNext[signaling.Code](host).Code)
	rawNext[signaling.Paired](host)
	host.send(signaling.Leave{})
	guest.expect(serverUp, guest.peer("host", LinkConnecting, ""))
	guest.expectEnd(SessionEnded{Outcome: OutcomeUnreachable})
}

// Requirement "Failed start of a session", scenario "Wrong code".
func TestSessionWrongCode(t *testing.T) {
	guest := startServer(t).client("guest")
	guest.join("0000")
	guest.expect(serverUp, JoinFailed{Reason: signaling.JoinInvalid})
	guest.expectEnd(SessionEnded{Outcome: OutcomeJoinFailed, Reason: signaling.JoinInvalid})
}

// Requirement "Failed start of a session", scenario "Server lost later".
func TestSessionServerLostLater(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	code := host.host()
	srv.stop()
	host.expect(serverDown)
	for range 12 { // one minute
		host.waitRedial()
		host.advance(redialPause)
	}
	host.waitRedial()
	host.expectNothing()

	srv.start()
	host.advance(redialPause)
	host.expect(serverUp)
	guest := srv.client("guest")
	guest.join(code)
	host.expect(guest.connecting(), guest.connected(transfer.PeerNew))
}

func TestSessionFirstContactFails(t *testing.T) {
	t.Run("server unreachable", func(t *testing.T) {
		srv := startServer(t)
		srv.stop()
		host := srv.client("host")
		host.run(Kept{Role: signaling.RoleHost})
		host.expectEnd(SessionEnded{Outcome: OutcomeServerUnreachable})
	})
	t.Run("server unsupported", func(t *testing.T) {
		srv := startServer(t)
		srv.set(&srv.reject, true)
		guest := srv.client("guest")
		guest.join("0000")
		guest.expectEnd(SessionEnded{Outcome: OutcomeServerUnsupported})
	})
	t.Run("no code", func(t *testing.T) {
		srv := startServer(t)
		srv.takeAllCodes()
		host := srv.client("host")
		host.run(Kept{Role: signaling.RoleHost})
		host.expect(serverUp)
		host.expectEnd(SessionEnded{Outcome: OutcomeNoCode})
	})
}

// hostGoesAway starts a guest whose host has lost its connection. It returns the
// code and what the host needs to come back.
func hostGoesAway(t *testing.T, srv *testServer) (guest *testClient, code signaling.Code) {
	t.Helper()
	host := srv.raw("host")
	host.send(signaling.Host{})
	code = rawNext[signaling.Code](host)
	host.close()
	guest = srv.client("guest")
	eventually(t, "reservation", func() bool {
		probe := srv.raw("probe")
		defer probe.close()
		probe.send(signaling.Join{Code: code.Code})
		m, ok := (<-probe.messages).(signaling.JoinFailed)
		return ok && m.Reason == signaling.JoinAway
	})
	guest.join(code.Code)
	guest.expect(serverUp, JoinFailed{Reason: signaling.JoinAway}, LinkState{State: LinkConnecting, Reason: ReasonAway})
	return guest, code
}

// Requirement "Host away at the first join", scenario "Host returns".
func TestSessionHostReturnsBeforeTheFirstJoin(t *testing.T) {
	srv := startServer(t)
	guest, code := hostGoesAway(t, srv)
	for range 12 { // one minute
		guest.advance(5 * time.Second)
		guest.expect(JoinFailed{Reason: signaling.JoinAway})
		guest.expectNothing()
	}
	host := srv.client("host")
	host.run(Kept{Role: signaling.RoleHost, Code: code.Code, Token: code.Token})
	host.expect(serverUp, Code{Code: code.Code})
	guest.advance(5 * time.Second)
	guest.expect(host.connecting(), host.connected(transfer.PeerNew))
}

// Requirement "Host away at the first join", scenario "Host does not return".
func TestSessionHostDoesNotReturn(t *testing.T) {
	srv := startServer(t)
	guest, _ := hostGoesAway(t, srv)
	srv.expireCodes()
	guest.advance(5 * time.Second)
	guest.expect(JoinFailed{Reason: signaling.JoinInvalid})
	guest.expectEnd(SessionEnded{Outcome: OutcomeJoinFailed, Reason: signaling.JoinInvalid})
}

// Requirement "Host away at the first join", scenario "Another guest was
// faster".
func TestSessionAnotherGuestWasFaster(t *testing.T) {
	srv := startServer(t)
	guest, code := hostGoesAway(t, srv)
	host, other := srv.raw("host"), srv.raw("other")
	host.send(signaling.Host{Code: code.Code, Token: code.Token})
	rawNext[signaling.Code](host)
	other.send(signaling.Join{Code: code.Code})
	rawNext[signaling.Paired](other)
	guest.advance(5 * time.Second)
	guest.expect(JoinFailed{Reason: signaling.JoinBusy})
	guest.expectEnd(SessionEnded{Outcome: OutcomeJoinFailed, Reason: signaling.JoinBusy})
}

// The wait for a host that is away ends after 10 minutes.
func TestSessionHostStaysAway(t *testing.T) {
	srv := startServer(t)
	guest, _ := hostGoesAway(t, srv)
	guest.advance(10*time.Minute - time.Second)
	guest.do(func(s *Session) {
		if s.end != nil {
			t.Errorf("ended early with %+v", s.end)
		}
	})
	guest.advance(time.Second)
	e := guest.next()
	for e == (JoinFailed{Reason: signaling.JoinAway}) {
		e = guest.next()
	}
	if e != (SessionEnded{Outcome: OutcomeJoinFailed, Reason: signaling.JoinAway}) {
		t.Errorf("last event %+v", e)
	}
	guest.waitDone()
}
