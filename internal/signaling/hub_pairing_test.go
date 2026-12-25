package signaling

import (
	"encoding/json/jsontext"
	"fmt"
	"net/netip"
	"testing"
	"time"
)

func TestJoin(t *testing.T) {
	ht := newHubTest(t, HubConfig{})
	host, code := ht.host("host")
	guest := ht.client("guest")
	toHost, toGuest := ht.join(host, guest, code.Code)
	if want := (Paired{Role: RoleHost, Peer: Peer{DeviceID: "id-guest", Name: "guest"}}); toHost != want {
		t.Errorf("scenario Successful join: host received %+v, want %+v", toHost, want)
	}
	if len(toGuest.Token) != 2*tokenBytes {
		t.Errorf("guest token = %q", toGuest.Token)
	}
	toGuest.Token = ""
	if want := (Paired{Role: RoleGuest, Peer: Peer{DeviceID: "id-host", Name: "host"}}); toGuest != want {
		t.Errorf("scenario Successful join: guest received %+v, want %+v", toGuest, want)
	}
}

func TestFailedJoin(t *testing.T) {
	t.Run("scenario Unknown code", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{Rand: drawing("4821")})
		ht.host("host")
		for _, code := range []string{"1234", "", "482", "48211", "abcd"} {
			guest := ht.client("guest")
			ht.handle(guest, Join{Code: code})
			ht.expect(guest, JoinFailed{Reason: JoinInvalid})
		}
	})
	t.Run("scenario Host is away", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		host, code := ht.host("host")
		ht.disconnect(host)
		ht.now = ht.now.Add(time.Minute)
		guest := ht.client("guest")
		for range 2 * failLimit { // never becomes rateLimited
			ht.handle(guest, Join{Code: code.Code})
			ht.expect(guest, JoinFailed{Reason: JoinAway})
		}
	})
	t.Run("scenario Host is busy", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		host, code := ht.host("host")
		guest := ht.client("guest")
		ht.join(host, guest, code.Code)
		other := ht.client("other")
		for range 2 * failLimit {
			ht.handle(other, Join{Code: code.Code})
			ht.expect(other, JoinFailed{Reason: JoinBusy})
		}
		ht.expect(host)
		signal := Signal{Data: jsontext.Value(`1`)}
		ht.handle(guest, signal)
		ht.expect(host, signal)
	})
	t.Run("scenario Sender is hosting", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		host, code := ht.host("host")
		_, otherCode := ht.host("other")
		ht.handle(host, Join{Code: otherCode.Code})
		ht.expect(host, JoinFailed{Reason: JoinState})

		guest := ht.client("guest")
		ht.join(host, guest, code.Code)
		for _, c := range []*Conn{host, guest} {
			ht.handle(c, Join{Code: otherCode.Code})
			ht.expect(c, JoinFailed{Reason: JoinState})
		}
	})
}

func TestSameNetworkHint(t *testing.T) {
	const public = "203.0.113.7"
	tests := []struct {
		name        string
		host, guest string
		want        bool
	}{
		{"scenario Same public address", public, public, true},
		{"scenario One side reported nothing", public, "", false},
		{"only the guest reported", "", public, false},
		{"nobody reported", "", "", false},
		{"different addresses", public, "203.0.113.8", false},
		{"scenario Private address reported", "192.168.0.10", "192.168.0.10", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ht := newHubTest(t, HubConfig{})
			hello := validHello()
			hello.PublicIPv4 = tt.host
			host := ht.clientFrom(ht.freshAddr(), hello)
			ht.handle(host, Host{})
			hello.PublicIPv4 = tt.guest
			guest := ht.clientFrom(ht.freshAddr(), hello)
			toHost, toGuest := ht.join(host, guest, one[Code](ht, host).Code)
			if toHost.LAN != tt.want || toGuest.LAN != tt.want {
				t.Errorf("lan = %v, %v, want %v", toHost.LAN, toGuest.LAN, tt.want)
			}
		})
	}
}

func TestJoinRateLimit(t *testing.T) {
	// guess sends failing joins; the only host holds 4821.
	guess := func(ht *hubTest, c *Conn, n int) {
		ht.Helper()
		for range n {
			ht.handle(c, Join{Code: "0000"})
			ht.expect(c, JoinFailed{Reason: JoinInvalid})
		}
	}
	setup := func(t *testing.T) (*hubTest, *Conn) {
		ht := newHubTest(t, HubConfig{Rand: drawing("4821")})
		host, _ := ht.host("host")
		return ht, host
	}
	t.Run("scenario Guessing codes", func(t *testing.T) {
		ht, host := setup(t)
		guesser := ht.clientFrom(addr, validHello())
		guess(ht, guesser, failLimit)
		ht.handle(guesser, Join{Code: "4821"})
		ht.expect(guesser, JoinFailed{Reason: JoinRateLimited, RetryAfter: 60})

		// A new connection of the address is blocked too.
		again := ht.clientFrom(addr, validHello())
		ht.now = ht.now.Add(100 * time.Millisecond)
		ht.handle(again, Join{Code: "4821"})
		ht.expect(again, JoinFailed{Reason: JoinRateLimited, RetryAfter: 60})
		ht.now = start.Add(time.Minute - 1)
		ht.handle(again, Join{Code: "4821"})
		ht.expect(again, JoinFailed{Reason: JoinRateLimited, RetryAfter: 1})
		ht.expect(host)

		ht.now = start.Add(time.Minute)
		ht.join(host, again, "4821")
	})
	t.Run("scenario Other addresses are not affected", func(t *testing.T) {
		ht, host := setup(t)
		guess(ht, ht.clientFrom(addr, validHello()), failLimit)
		ht.join(host, ht.client("guest"), "4821")
	})
	t.Run("scenario IPv6 neighbors", func(t *testing.T) {
		ht, _ := setup(t)
		first := ht.clientFrom(netip.MustParseAddr("2001:db8::1"), validHello())
		second := ht.clientFrom(netip.MustParseAddr("2001:db8::2"), validHello())
		guess(ht, first, 3)
		guess(ht, second, 2)
		for _, c := range []*Conn{second, first} {
			ht.handle(c, Join{Code: "4821"})
			ht.expect(c, JoinFailed{Reason: JoinRateLimited, RetryAfter: 60})
		}
	})
	t.Run("Sweep forgets idle addresses", func(t *testing.T) {
		ht, _ := setup(t)
		guess(ht, ht.clientFrom(addr, validHello()), 1)
		ht.hub.Sweep(ht.now.Add(time.Hour))
		if n := ht.hub.limiter.Len(); n != 0 {
			t.Errorf("limiter remembers %d addresses, want 0", n)
		}
	})
}

func TestGuestReturn(t *testing.T) {
	setup := func(t *testing.T) (ht *hubTest, host, old *Conn, code, token string) {
		ht = newHubTest(t, HubConfig{})
		host, c := ht.host("host")
		old = ht.clientFrom(addr, validHello())
		_, toGuest := ht.join(host, old, c.Code)
		return ht, host, old, c.Code, toGuest.Token
	}
	peer := Peer{DeviceID: "device-1", Name: "Laptop"}

	t.Run("scenario Guest changes network", func(t *testing.T) {
		ht, host, old, code, token := setup(t)
		for range 2 * failLimit { // successful returns do not count as failures
			guest := ht.clientFrom(addr, validHello())
			ht.handle(guest, Join{Code: code, Token: token})
			ht.expect(host, PeerLeft{Reason: PeerLeftByDisconnect}, Paired{Role: RoleHost, Peer: peer})
			ht.expectEnded(old, Replaced{}) // scenario Old guest connection is told
			got := one[Paired](ht, guest)
			if got.Role != RoleGuest || got.Token == "" || got.Token == token {
				t.Errorf("guest received %+v after token %s", got, token)
			}
			ht.disconnect(old) // must not touch the new pairing
			ht.expect(host)
			old, token = guest, got.Token
		}
	})
	t.Run("scenario Another device tries the code", func(t *testing.T) {
		ht, host, old, code, token := setup(t)
		other := ht.client("other")
		for _, wrong := range []string{"", "wrong", token[1:]} {
			ht.handle(other, Join{Code: code, Token: wrong})
			ht.expect(other, JoinFailed{Reason: JoinBusy})
		}
		ht.expect(host)
		ht.expect(old)
	})
	t.Run("token of an earlier pairing", func(t *testing.T) {
		ht, host, old, code, token := setup(t)
		ht.handle(old, Leave{})
		ht.expect(host, PeerLeft{Reason: PeerLeftByLeave})
		ht.join(host, ht.client("next"), code)
		ht.handle(old, Join{Code: code, Token: token})
		ht.expect(old, JoinFailed{Reason: JoinBusy})
	})
	t.Run("blocked address", func(t *testing.T) {
		ht, host, _, code, token := setup(t)
		guest := ht.clientFrom(addr, validHello())
		failTimes(&ht.hub.limiter, addr, ht.now, failLimit)
		ht.handle(guest, Join{Code: code, Token: token})
		ht.expect(guest, JoinFailed{Reason: JoinRateLimited, RetryAfter: 60})
		ht.expect(host)
	})
	t.Run("host queue is full", func(t *testing.T) {
		ht, host, old, code, token := setup(t)
		for range SendQueueLength {
			ht.handle(host, Ping{})
		}
		guest := ht.clientFrom(addr, validHello())
		ht.handle(guest, Join{Code: code, Token: token})
		ht.expect(guest, JoinFailed{Reason: JoinAway})
		ht.expectEnded(old, Replaced{}) // scenario Old guest connection is told
		if messages, ended := drain(t, host); len(messages) != SendQueueLength || !ended {
			t.Errorf("host has %d messages, ended %v", len(messages), ended)
		}
	})
}

func TestSignalRelay(t *testing.T) {
	t.Run("scenario Relay", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		host, code := ht.host("host")
		guest := ht.client("guest")
		ht.join(host, guest, code.Code)
		// The spacing shows that the data is not reformatted.
		candidate := Signal{Data: jsontext.Value(`{"type":"candidate", "candidate":{"a":1}}`)}
		second := Signal{Data: jsontext.Value(`"second"`)}
		ht.handle(guest, candidate)
		ht.handle(guest, second)
		ht.expect(host, candidate, second)
		ht.expect(guest)
		ht.handle(host, candidate)
		ht.expect(guest, candidate)
		ht.expect(host)
	})
	t.Run("scenario Not paired", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		host, code := ht.host("host")
		guest := ht.client("guest")
		ht.join(host, guest, code.Code)
		waiting, _ := ht.host("waiting")
		idle := ht.client("idle")
		signal := Signal{Data: jsontext.Value(`1`)}
		ht.handle(waiting, signal)
		ht.handle(idle, signal)
		for _, c := range []*Conn{host, guest, waiting, idle} {
			ht.expect(c)
		}
	})
}

func TestEndOfPairing(t *testing.T) {
	leave := func(ht *hubTest, c *Conn) { ht.handle(c, Leave{}) }
	tests := []struct {
		name      string
		end       func(*hubTest, *Conn)
		hostEnds  bool
		reason    string
		codeAfter string // reason a later join fails with; empty when it pairs
	}{
		{"scenario Guest leaves", leave, false, PeerLeftByLeave, ""},
		{"host leaves", leave, true, PeerLeftByLeave, ""},
		{"guest connection drops", (*hubTest).disconnect, false, PeerLeftByDisconnect, ""},
		{"scenario Host connection drops", (*hubTest).disconnect, true, PeerLeftByDisconnect, JoinAway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ht := newHubTest(t, HubConfig{})
			host, code := ht.host("host")
			guest := ht.client("guest")
			ht.join(host, guest, code.Code)
			ender, other := guest, host
			if tt.hostEnds {
				ender, other = host, guest
			}
			tt.end(ht, ender)
			ht.expect(other, PeerLeft{Reason: tt.reason})
			if messages, _ := drain(t, ender); len(messages) != 0 {
				t.Errorf("ending side received %+v", messages)
			}
			ht.handle(other, Signal{Data: jsontext.Value(`1`)})

			next := ht.client("next")
			if tt.codeAfter != "" {
				ht.handle(next, Join{Code: code.Code})
				ht.expect(next, JoinFailed{Reason: tt.codeAfter})
			} else {
				ht.join(host, next, code.Code)
			}
			if tt.hostEnds { // the guest is neither hosting nor paired
				ht.handle(guest, Host{})
				one[Code](ht, guest)
			}
		})
	}
}

func TestLiveness(t *testing.T) {
	ht := newHubTest(t, HubConfig{})
	idle := ht.client("idle")
	hosting, _ := ht.host("hosting")
	host, code := ht.host("host")
	guest := ht.client("guest")
	ht.join(host, guest, code.Code)
	for _, c := range []*Conn{idle, hosting, host, guest} {
		ht.handle(c, Ping{})
		ht.expect(c, Pong{}) // scenario Ping
	}
}

func TestTooManyConnections(t *testing.T) {
	ht := newHubTest(t, HubConfig{})
	conns := make([]*Conn, MaxConnsPerAddr)
	for i := range conns {
		conns[i] = ht.connect(netip.MustParseAddr(fmt.Sprintf("2001:db8::%x", i+1)))
	}
	neighbor := netip.MustParseAddr("2001:db8::ffff")
	if _, ok := ht.hub.Connect(neighbor); ok {
		t.Error("scenario Too many connections: connection 33 of a /64 was accepted")
	}
	ht.connect(netip.MustParseAddr("2001:db8:0:1::1"))

	// The hub ends this connection, but its socket is open until Disconnect.
	ht.handle(conns[0], nil)
	if _, ok := ht.hub.Connect(neighbor); ok {
		t.Error("ended connection was not counted before Disconnect")
	}
	ht.disconnect(conns[0])
	ht.disconnect(conns[0]) // idempotent: frees one place only
	ht.connect(neighbor)
	if _, ok := ht.hub.Connect(neighbor); ok {
		t.Error("second Disconnect freed another place")
	}
}

func TestSlowReader(t *testing.T) {
	for _, hostIsSlow := range []bool{false, true} {
		t.Run(fmt.Sprintf("scenario Slow reader, host %v", hostIsSlow), func(t *testing.T) {
			ht := newHubTest(t, HubConfig{})
			host, code := ht.host("host")
			guest := ht.client("guest")
			ht.join(host, guest, code.Code)
			slow, partner := guest, host
			if hostIsSlow {
				slow, partner = host, guest
			}
			signal := Signal{Data: jsontext.Value(`1`)}
			for range SendQueueLength {
				ht.handle(partner, signal)
			}
			ht.expect(partner)
			ht.handle(partner, signal)
			ht.expect(partner, PeerLeft{Reason: PeerLeftByDisconnect})
			if messages, ended := drain(t, slow); len(messages) != SendQueueLength || !ended {
				t.Errorf("slow reader has %d messages, ended %v", len(messages), ended)
			}
			if hostIsSlow {
				next := ht.client("next")
				ht.handle(next, Join{Code: code.Code})
				ht.expect(next, JoinFailed{Reason: JoinAway})
			} else {
				ht.join(host, ht.client("next"), code.Code)
			}
		})
	}
}

// A joiner that does not read is ended without the host noticing.
func TestJoinWithFullQueue(t *testing.T) {
	ht := newHubTest(t, HubConfig{})
	host, code := ht.host("host")
	guest := ht.client("guest")
	for range SendQueueLength {
		ht.handle(guest, Ping{})
	}
	ht.handle(guest, Join{Code: code.Code})
	if _, ended := drain(t, guest); !ended {
		t.Error("guest is still open")
	}
	ht.expect(host)
	ht.join(host, ht.client("next"), code.Code)
}
