package rtc

import (
	"bytes"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"drop/internal/signaling"
	"drop/internal/transfer"
)

// waitUnpaired waits until the session knows that its pairing has ended.
func (c *testClient) waitUnpaired() {
	c.t.Helper()
	eventually(c.t, "end of the pairing of "+c.device, func() (unpaired bool) {
		c.do(func(s *Session) { unpaired = s.pair == nil })
		return unpaired
	})
}

// waitRedial waits until the session pauses after a failed attempt to connect.
func (c *testClient) waitRedial() {
	c.t.Helper()
	eventually(c.t, "failed attempt of "+c.device, func() (failed bool) {
		c.do(func(s *Session) { failed = s.redial.running() })
		return failed
	})
}

// startTransfer sends a file that takes a while. It returns when content has
// arrived. The returned function checks that more is to come, waits for it, and
// verifies the file.
func startTransfer(t *testing.T, from, to *testClient) (finish func()) {
	t.Helper()
	content := make([]byte, 48<<20)
	_, _ = rand.NewChaCha8([32]byte{1}).Read(content)
	path := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	from.engine.AddFile(path)
	to.waitItem(func(e transfer.Event) bool {
		p, ok := e.(transfer.Progress)
		return ok && p.Bytes > 0
	})
	done := func(e transfer.Event) bool {
		s, ok := e.(transfer.ReceivedState)
		return ok && s.State == transfer.StateDone && s.SavedAs == "big.bin"
	}
	return func() {
		t.Helper()
		to.mu.Lock()
		if slices.ContainsFunc(to.all, done) {
			t.Error("the transfer was over too early to test anything")
		}
		to.mu.Unlock()
		to.waitItem(done)
		got, err := os.ReadFile(filepath.Join(to.dir, "big.bin"))
		if err != nil || !bytes.Equal(got, content) {
			t.Errorf("received %d bytes that differ, %v", len(got), err)
		}
		to.mu.Lock()
		defer to.mu.Unlock()
		for _, e := range to.all {
			if s, ok := e.(transfer.ReceivedState); ok && s.State == transfer.StateInterrupted {
				t.Error("the transfer was interrupted")
			}
		}
	}
}

// startWithScriptedHost connects a new guest with a scripted host.
func startWithScriptedHost(t *testing.T, srv *testServer) (host *rawPeer, link *Link, guest *testClient) {
	t.Helper()
	host = srv.raw("host")
	host.send(signaling.Host{})
	guest = srv.client("guest")
	guest.join(rawNext[signaling.Code](host).Code)
	link = host.answer()
	rawNext[signaling.Paired](host)
	sendControl(t, link, peerHello("host"))
	connected := guest.peer("host", LinkConnected, "")
	connected.Peer = transfer.PeerNew
	guest.expect(serverUp, guest.peer("host", LinkConnecting, ""), connected)
	guest.advance(redialPause)
	return host, link, guest
}

// Requirement "New link after a loss", scenario "Signaling still paired", and
// scenario "Link lost and back" of the session feed.
func TestSessionSignalingStillPaired(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	host.breakLink()
	host.expect(guest.reconnecting(), guest.connecting(), guest.connected(transfer.PeerReturned))
	guest.expect(host.reconnecting(), host.connecting(), host.connected(transfer.PeerReturned))
	checkLink(t, host, guest)
	expectSent[signaling.Join](t, srv, "guest", 1)
	expectSent[signaling.Leave](t, srv, "guest", 0)
	if ids := srv.descriptions("guest"); len(ids) != 2 || ids[0] == ids[1] {
		t.Errorf("guest offered links %v, want two different ones", ids)
	}
}

// Requirement "Joining again", scenario "Host returns".
func TestSessionHostReturns(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	srv.cutOff("host")
	guest.expect(JoinFailed{Reason: signaling.JoinAway})
	host.breakLink()
	guest.expect(host.reconnecting())
	guest.advance(5 * time.Second)
	guest.expect(JoinFailed{Reason: signaling.JoinAway})

	host.expect(serverDown, guest.reconnecting())
	host.expire(dialLimit)
	host.waitRedial()
	host.advance(redialPause)
	host.expect(serverUp)
	eventually(t, "code of the host", func() (hosting bool) {
		host.do(func(s *Session) { hosting = !s.asking })
		return hosting
	})
	guest.advance(15 * time.Second)
	guest.expect(host.connecting(), host.connected(transfer.PeerReturned))
	host.expect(guest.connecting(), guest.connected(transfer.PeerReturned))
	joins := expectSent[signaling.Join](t, srv, "guest", 4)
	if joins[1].Token == "" || joins[3] != joins[1] {
		t.Errorf("joins %+v, want the token in each after the first", joins)
	}
}

// expectJoinAfter checks that the guest sends its next join after pause, and not
// before.
func (c *testClient) expectJoinAfter(pause time.Duration) {
	c.t.Helper()
	joins := len(sent[signaling.Join](c.srv, c.device))
	c.advance(pause - time.Millisecond)
	c.expectNothing()
	expectSent[signaling.Join](c.t, c.srv, c.device, joins)
	c.advance(time.Millisecond)
	waitSent[signaling.Join](c.t, c.srv, c.device, joins+1)
}

// Requirement "Joining again": the joins come after 0, 5, 20 and 35 seconds.
func TestSessionJoiningAgainRhythm(t *testing.T) {
	srv, guest := startHostless(t) // The first join was answered.
	expectSent[signaling.Join](t, srv, "guest", 2)
	for _, pause := range []time.Duration{5 * time.Second, 15 * time.Second, 15 * time.Second} {
		guest.expectJoinAfter(pause)
		guest.expect(JoinFailed{Reason: signaling.JoinAway})
	}
}

// Requirement "Joining again", scenario "Host page reloaded". After the new
// pairing, the next loss starts with the short pause again.
func TestSessionHostPageReloaded(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	kept := host.kept()
	srv.cutOff("host") // The first page does not come back.
	guest.expect(JoinFailed{Reason: signaling.JoinAway})
	host.breakLink()
	guest.expect(host.reconnecting())

	guest.advance(2 * time.Second)
	reloaded := srv.client("host")
	reloaded.run(kept)
	reloaded.expect(LinkState{State: LinkReconnecting, DeviceID: "guest"}, serverUp, Code{Code: kept.Code})
	guest.expectJoinAfter(3 * time.Second)
	guest.expect(host.connecting(), host.connected(transfer.PeerRestarted))
	reloaded.expect(guest.connecting(), guest.connected(transfer.PeerNew))

	reloaded.advance(redialPause) // From now on it dials at once.
	srv.cutOff("host")
	guest.expect(JoinFailed{Reason: signaling.JoinAway})
	guest.expectJoinAfter(5 * time.Second)
	guest.expect(JoinFailed{Reason: signaling.JoinAway})
	guest.expectJoinAfter(15 * time.Second)
}

// Requirement "Joining again", scenario "Guest changes its network", and
// requirement "Dead signaling connection", scenario "Network change".
func TestSessionGuestChangesItsNetwork(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	srv.freeze("guest")
	guest.breakLink()
	host.expect(guest.reconnecting())
	guest.expect(host.reconnecting(), host.connecting())
	guest.expire(aliveLimit)
	guest.expect(serverDown, serverUp, host.connected(transfer.PeerReturned))
	host.expect(guest.connecting(), guest.connected(transfer.PeerReturned))
	expectSent[signaling.Join](t, srv, "guest", 2)
	checkLink(t, host, guest)
}

// Requirement "Joining again", scenario "Code no longer exists".
func TestSessionCodeNoLongerExists(t *testing.T) {
	srv := startServer(t)
	host, link, guest := startWithScriptedHost(t, srv)
	closeInTime(t, link)
	guest.expect(guest.peer("host", LinkReconnecting, ""), guest.peer("host", LinkConnecting, ""))
	host.close()
	guest.expect(guest.peer("host", LinkReconnecting, ""), JoinFailed{Reason: signaling.JoinAway})
	srv.expireCodes()
	guest.advance(5 * time.Second)
	guest.expect(JoinFailed{Reason: signaling.JoinInvalid})
	guest.expectEnd(SessionEnded{Outcome: OutcomeLost, Reason: signaling.JoinInvalid})
	expectSent[signaling.Leave](t, srv, "guest", 0)
}

// Requirement "Restoring signaling", scenario "Host gets another code", and
// requirement "Join after a refused code", scenario "Code is still gone".
func TestSessionCodeIsStillGone(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	srv.stop()
	host.waitRedial()
	guest.waitRedial()
	srv.forget(1)
	srv.start()
	host.advance(redialPause)
	host.expect(serverDown, serverUp)
	code := host.next().(Code)
	if joins := sent[signaling.Join](srv, "guest"); joins[0].Code == code.Code {
		t.Fatalf("the new code %s is the old one", code.Code)
	}
	guest.advance(redialPause)
	guest.expect(serverDown, serverUp, JoinFailed{Reason: signaling.JoinInvalid})
	guest.advance(time.Minute)
	expectSent[signaling.Join](t, srv, "guest", 2)
	checkLink(t, host, guest)
	host.expectNothing()

	host.breakLink()
	guest.expect(host.reconnecting(), JoinFailed{Reason: signaling.JoinInvalid})
	guest.expectEnd(SessionEnded{Outcome: OutcomeLost, Reason: signaling.JoinInvalid})
	expectSent[signaling.Join](t, srv, "guest", 3)
	host.expect(guest.reconnecting())
	host.expectNothing()
}

// Requirement "Host replaced by a stranger", scenario "Code given to another
// host".
func TestSessionCodeGivenToAnotherHost(t *testing.T) {
	srv := startServer(t)
	_, link, guest := startWithScriptedHost(t, srv)
	code := guest.kept().Code
	srv.stop()
	guest.waitRedial()
	closeInTime(t, link)
	srv.forget(0)
	srv.start()
	stranger := srv.raw("stranger")
	stranger.send(signaling.Host{})
	if got := rawNext[signaling.Code](stranger).Code; got != code {
		t.Fatalf("stranger got code %s, want %s", got, code)
	}
	guest.expect(serverDown, guest.peer("host", LinkReconnecting, ""))
	guest.advance(redialPause)
	guest.expect(serverUp)
	guest.expectEnd(SessionEnded{Outcome: OutcomeLost, Reason: signaling.JoinInvalid})
	rawNext[signaling.Paired](stranger)
	if m := rawNext[signaling.PeerLeft](stranger); m.Reason != signaling.PeerLeftByLeave {
		t.Errorf("stranger received %+v", m)
	}
	if ids := srv.descriptions("guest"); len(ids) != 1 {
		t.Errorf("guest offered links %v, want only the first", ids)
	}
}

// Requirement "Host replaced by a stranger": the link to the first host is still
// open.
func TestSessionCodeGivenToAnotherHostDuringALink(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	code := guest.kept().Code
	srv.stop()
	host.waitRedial()
	guest.waitRedial()
	srv.forget(0)
	srv.start()
	stranger := srv.raw("stranger")
	stranger.send(signaling.Host{})
	if got := rawNext[signaling.Code](stranger).Code; got != code {
		t.Fatalf("stranger got code %s, want %s", got, code)
	}
	guest.advance(redialPause)
	guest.expect(serverDown, serverUp)
	rawNext[signaling.Paired](stranger)
	if m := rawNext[signaling.PeerLeft](stranger); m.Reason != signaling.PeerLeftByLeave {
		t.Errorf("stranger received %+v", m)
	}
	guest.advance(time.Minute)
	guest.expectNothing()
	expectSent[signaling.Join](t, srv, "guest", 2)
	expectSent[signaling.Leave](t, srv, "guest", 1)
	if ids := srv.descriptions("guest"); len(ids) != 1 {
		t.Errorf("guest offered links %v, want only the first", ids)
	}
	checkLink(t, host, guest)
}

// restartBeforeTheFirstLink pairs a new guest with a scripted host that answers
// no offer. The server then restarts without its codes, device gets the same code
// as host, and the guest joins again.
func restartBeforeTheFirstLink(t *testing.T, srv *testServer, device string) (host *rawPeer, guest *testClient) {
	t.Helper()
	first := srv.raw("host")
	first.send(signaling.Host{})
	code := rawNext[signaling.Code](first).Code
	guest = srv.client("guest")
	guest.join(code)
	guest.expect(serverUp, guest.peer("host", LinkConnecting, ""))
	eventually(t, "first offer", func() bool { return len(srv.descriptions("guest")) == 1 })
	srv.stop()
	guest.waitRedial()
	srv.forget(0)
	srv.start()
	host = srv.raw(device)
	host.send(signaling.Host{})
	if got := rawNext[signaling.Code](host).Code; got != code {
		t.Fatalf("%s got code %s, want %s", device, got, code)
	}
	guest.advance(redialPause)
	guest.expect(serverDown, serverUp)
	rawNext[signaling.Paired](host)
	return host, guest
}

// Requirement "Host replaced by a stranger", scenario "Code given to another
// host before the first link".
func TestSessionCodeGivenToAnotherHostBeforeTheFirstLink(t *testing.T) {
	srv := startServer(t)
	stranger, guest := restartBeforeTheFirstLink(t, srv, "stranger")
	guest.expectEnd(SessionEnded{Outcome: OutcomeLost, Reason: signaling.JoinInvalid})
	if m := rawNext[signaling.PeerLeft](stranger); m.Reason != signaling.PeerLeftByLeave {
		t.Errorf("stranger received %+v", m)
	}
	expectSent[signaling.Leave](t, srv, "guest", 1)
	if n := len(stranger.signals); n != 0 {
		t.Errorf("stranger received %d signals", n)
	}
	if ids := srv.descriptions("guest"); len(ids) != 1 {
		t.Errorf("guest offered links %v, want only the first", ids)
	}
}

// The counterpart: the same host has its code again.
func TestSessionSameHostAfterARestartBeforeTheFirstLink(t *testing.T) {
	srv := startServer(t)
	host, guest := restartBeforeTheFirstLink(t, srv, "host")
	sendControl(t, host.answer(), peerHello("host"))
	connected := guest.peer("host", LinkConnected, "")
	connected.Peer = transfer.PeerNew
	guest.expect(connected)
	expectSent[signaling.Leave](t, srv, "guest", 0)
}

// Requirement "Values of each signaling connection", scenario "Name changed
// during a session".
func TestSessionNameChangedDuringASession(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	guest.setName("new name")
	guest.advance(time.Minute)
	guest.expectNothing()
	expectSent[signaling.Hello](t, srv, "guest", 1)

	srv.cut("guest")
	guest.expect(serverDown, serverUp)
	if hellos := waitSent[signaling.Hello](t, srv, "guest", 2); hellos[1].Name != "new name" {
		t.Errorf("second hello %+v", hellos[1])
	}
	checkLink(t, host, guest)
	host.expectNothing()
}

// Requirement "Signaling loss during a working link", scenario "Server restart
// during a transfer".
func TestSessionServerRestartDuringATransfer(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	finish := startTransfer(t, guest, host)
	srv.stop()
	host.waitRedial()
	guest.waitRedial()
	srv.start()
	host.advance(redialPause)
	guest.advance(redialPause)
	finish()
	host.expect(serverDown, serverUp)
	guest.expect(serverDown, serverUp)
	host.expectNothing()
}

// Requirement "Restoring signaling", scenario "Guest restores the pairing".
func TestSessionGuestRestoresThePairing(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	srv.cut("guest")
	guest.expect(serverDown, serverUp)
	eventually(t, "pairing", func() (paired bool) {
		guest.do(func(s *Session) { paired = s.pair != nil })
		return paired
	})
	checkLink(t, host, guest)
	host.do(func(s *Session) {
		if s.pair == nil {
			t.Error("the host is not paired")
		}
	})
	host.expectNothing()
	guest.expectNothing()
	expectSent[signaling.Join](t, srv, "guest", 2)
	if ids := srv.descriptions("guest"); len(ids) != 1 {
		t.Errorf("guest offered links %v, want only the first", ids)
	}
}

// Requirement "Restoring signaling", scenario "Host changes its network".
func TestSessionHostChangesItsNetwork(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	srv.freeze("host")
	host.breakLink()
	guest.expect(host.reconnecting(), host.connecting())
	host.expect(guest.reconnecting())
	host.expire(aliveLimit)
	host.expect(serverDown, serverUp, guest.connecting(), guest.connected(transfer.PeerReturned))
	guest.expect(host.reconnecting(), host.connecting(), host.connected(transfer.PeerReturned))
	hosts := expectSent[signaling.Host](t, srv, "host", 2)
	if hosts[1].Code == "" || hosts[1].Token == "" {
		t.Errorf("second host message %+v", hosts[1])
	}
}

// Requirement "No free code after a reconnect", scenario "Code becomes free".
func TestSessionCodeBecomesFree(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	host.host()
	srv.stop()
	host.waitRedial()
	srv.forget(1)
	freeOne := srv.takeAllCodes()
	srv.start()
	host.advance(redialPause)
	host.expect(serverDown, serverUp)
	waitForPause := func() {
		t.Helper()
		eventually(t, "pause", func() (waiting bool) {
			host.do(func(s *Session) { waiting = s.askTimer.running() })
			return waiting
		})
	}
	waitForPause()
	host.advance(15 * time.Second)
	waitForPause()
	host.expectNothing()
	expectSent[signaling.Host](t, srv, "host", 3)
	host.advance(5 * time.Second)
	freeOne()
	host.advance(10 * time.Second)
	if _, ok := host.next().(Code); !ok {
		t.Error("the host got no code")
	}
}

// Requirement "Dead signaling connection", scenario "Server that does not
// answer".
func TestSessionServerThatDoesNotAnswer(t *testing.T) {
	srv := startServer(t)
	srv.set(&srv.silent, true)
	guest := srv.client("guest")
	guest.join("0000")
	eventually(t, "attempt to connect", func() bool { return srv.dials() == 1 })
	guest.expire(10 * time.Second)
	guest.expectEnd(SessionEnded{Outcome: OutcomeServerUnreachable})
}

// Requirement "Unsupported by the server", scenario "Server updated during a
// transfer".
func TestSessionServerUpdatedDuringATransfer(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	finish := startTransfer(t, host, guest)
	srv.stop()
	host.waitRedial()
	guest.waitRedial()
	srv.set(&srv.reject, true)
	srv.start()
	host.advance(redialPause)
	guest.advance(redialPause)
	finish()
	dials := srv.dials()
	for _, c := range []*testClient{host, guest} {
		c.expect(serverDown)
		c.advance(time.Minute)
		c.expectNothing()
	}
	if n := srv.dials(); n != dials {
		t.Errorf("%d connections after unsupported", n-dials)
	}
	host.breakLink()
	host.expectEnd(SessionEnded{Outcome: OutcomeServerUnsupported})
	guest.expectEnd(SessionEnded{Outcome: OutcomeServerUnsupported})
}

// Requirement "Other devices during a working link", scenario "Another guest
// during a session".
func TestSessionAnotherGuestDuringASession(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	srv.cutOff("guest")
	host.waitUnpaired()
	other := srv.raw("other")
	other.send(signaling.Join{Code: host.kept().Code})
	rawNext[signaling.Paired](other)
	if m := rawNext[signaling.PeerLeft](other); m.Reason != signaling.PeerLeftByLeave {
		t.Errorf("other guest received %+v", m)
	}
	checkLink(t, host, guest)
	host.expectNothing()
}

// Requirement "Other devices during a working link", scenario "Another guest
// while reconnecting".
func TestSessionAnotherGuestWhileReconnecting(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	srv.cutOff("guest")
	host.waitUnpaired()
	guest.breakLink()
	host.expect(guest.reconnecting())
	other := srv.client("other")
	other.join(host.kept().Code)
	host.expect(other.connecting(), other.connected(transfer.PeerNew))
	checkLink(t, host, other)
}

// Requirement "Replaced client", scenario "Duplicated browser tab".
func TestSessionDuplicatedTab(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	second := srv.client("guest")
	second.run(guest.kept())
	guest.expectEnd(SessionEnded{Outcome: OutcomeReplaced})
	host.expect(guest.reconnecting(), guest.connecting(), guest.connected(transfer.PeerRestarted))
	second.expect(LinkState{State: LinkReconnecting, DeviceID: "host"}, serverUp, host.connecting(), host.connected(transfer.PeerNew))
	checkLink(t, host, second)
	expectSent[signaling.Leave](t, srv, "guest", 0)
}

// Requirement "Replaced client", scenario "Own reconnect". The session closes a
// connection that it gives up, so only a message that is on its way to the loop
// can still arrive.
func TestSessionOwnReconnect(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	var old *serverConn
	guest.do(func(s *Session) { old = s.server })
	srv.freeze("guest")
	guest.breakLink()
	guest.expect(host.reconnecting(), host.connecting())
	guest.expire(aliveLimit)
	guest.expect(serverDown, serverUp, host.connected(transfer.PeerReturned))
	guest.do(func(s *Session) { s.onMessage(old, signaling.Replaced{}) })
	checkLink(t, host, guest)
	guest.expectNothing()
}

// Requirement "Recognizing a peer", scenario "Join after giving up".
func TestSessionJoinAfterGivingUp(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	srv.cutOff("host")
	guest.expect(JoinFailed{Reason: signaling.JoinAway})
	guest.breakLink()
	guest.expect(host.reconnecting())
	guest.advance(reconnectLimit)
	guest.expectLast(SessionEnded{Outcome: OutcomeLost})

	host.expect(serverDown, guest.reconnecting())
	host.expire(dialLimit)
	host.waitRedial()
	host.advance(redialPause)
	host.expect(serverUp)
	eventually(t, "code", func() (back bool) {
		host.do(func(s *Session) { back = s.connected() && !s.asking })
		return back
	})
	guest.join(host.kept().Code)
	guest.expect(serverUp, host.connecting(), host.connected(transfer.PeerReturned))
	host.expect(guest.connecting(), guest.connected(transfer.PeerReturned))
}

// expectLast is expectEnd after any number of joins that find the host away.
func (c *testClient) expectLast(want SessionEnded) {
	c.t.Helper()
	e := c.next()
	for e == (JoinFailed{Reason: signaling.JoinAway}) {
		e = c.next()
	}
	if e != want {
		c.t.Errorf("last event %+v, want %+v", e, want)
	}
	c.waitDone()
	c.expectNothing()
}
