package signaling

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand/v2"
	"net/netip"
	"reflect"
	"strconv"
	"testing"
	"time"
)

// hubTest drives a hub with a clock that only the test advances.
type hubTest struct {
	*testing.T
	hub   *Hub
	now   time.Time
	addrs uint32
}

func newHubTest(t *testing.T, cfg HubConfig) *hubTest {
	return &hubTest{T: t, hub: NewHub(cfg), now: start}
}

// freshAddr returns an address that no earlier call returned.
func (ht *hubTest) freshAddr() netip.Addr {
	ht.addrs++
	return netip.AddrFrom4([4]byte(binary.BigEndian.AppendUint32(nil, 10<<24|ht.addrs)))
}

func (ht *hubTest) connect(addr netip.Addr) *Conn {
	ht.Helper()
	c, ok := ht.hub.Connect(addr)
	if !ok {
		ht.Fatalf("Connect(%v) refused", addr)
	}
	return c
}

// clientFrom returns a connection that has completed the handshake.
func (ht *hubTest) clientFrom(addr netip.Addr, hello Hello) *Conn {
	ht.Helper()
	c := ht.connect(addr)
	ht.handle(c, hello)
	if got := one[Welcome](ht, c); len(got.ICEServers) == 0 {
		ht.Fatalf("welcome without ICE servers: %+v", got)
	}
	return c
}

func (ht *hubTest) client(name string) *Conn {
	ht.Helper()
	hello := validHello()
	hello.DeviceID, hello.Name = "id-"+name, name
	return ht.clientFrom(ht.freshAddr(), hello)
}

// host returns a hosting client and its code message.
func (ht *hubTest) host(name string) (*Conn, Code) {
	ht.Helper()
	c := ht.client(name)
	ht.handle(c, Host{})
	return c, one[Code](ht, c)
}

// join pairs guest with the host of a code and returns the message of each.
func (ht *hubTest) join(host, guest *Conn, code string) (toHost, toGuest Paired) {
	ht.Helper()
	ht.handle(guest, Join{Code: code})
	return one[Paired](ht, host), one[Paired](ht, guest)
}

func (ht *hubTest) handle(c *Conn, m Message) {
	ht.hub.Handle(c, m, ht.now)
}

func (ht *hubTest) disconnect(c *Conn) {
	ht.hub.Disconnect(c, ht.now)
}

// drain returns the queued messages and whether the hub has ended the
// connection. It does not block.
func drain(t testing.TB, c *Conn) (messages []Message, ended bool) {
	t.Helper()
	for {
		select {
		case data, open := <-c.Outgoing():
			if !open {
				return messages, true
			}
			m, err := Decode(data)
			if err != nil {
				t.Fatalf("Decode(%s): %v", data, err)
			}
			messages = append(messages, m)
		default:
			return messages, false
		}
	}
}

// expect checks that exactly the wanted messages are queued on an open
// connection.
func (ht *hubTest) expect(c *Conn, want ...Message) {
	ht.Helper()
	got, ended := drain(ht, c)
	if ended {
		ht.Errorf("connection has ended")
	}
	if !reflect.DeepEqual(got, want) {
		ht.Errorf("received %+v, want %+v", got, want)
	}
}

// expectEnded checks the last messages of a connection that the hub has ended.
func (ht *hubTest) expectEnded(c *Conn, want ...Message) {
	ht.Helper()
	got, ended := drain(ht, c)
	if !ended {
		ht.Errorf("connection is still open")
	}
	if !reflect.DeepEqual(got, want) {
		ht.Errorf("received %+v, want %+v", got, want)
	}
}

// one returns the only queued message, which must be an M.
func one[M Message](ht *hubTest, c *Conn) M {
	ht.Helper()
	got, ended := drain(ht, c)
	if len(got) == 1 && !ended {
		if m, ok := got[0].(M); ok {
			return m
		}
	}
	var want M
	ht.Fatalf("received %+v (ended %v), want one %T", got, ended, want)
	return want
}

// drawing is a random source that yields the given codes, each followed by a
// token, and pseudorandom bytes after them.
func drawing(codes ...string) io.Reader {
	var buf bytes.Buffer
	for i, code := range codes {
		n, _ := strconv.Atoi(code)
		buf.Write(binary.BigEndian.AppendUint16(nil, uint16(n)))
		buf.Write(bytes.Repeat([]byte{byte(i + 1)}, tokenBytes))
	}
	return io.MultiReader(&buf, rand.NewChaCha8([32]byte{}))
}

func TestVersionHandshake(t *testing.T) {
	iceServers := []ICEServer{{URLs: []string{"stun:a.example"}}}
	cfg := HubConfig{Version: "abc", ClientVersion: 7, ICEServers: iceServers}
	v3 := validHello()
	v3.V = 3
	longID := validHello()
	longID.DeviceID = string(bytes.Repeat([]byte("a"), 80))

	t.Run("scenario Supported client", func(t *testing.T) {
		ht := newHubTest(t, cfg)
		c := ht.connect(addr)
		ht.handle(c, validHello())
		ht.expect(c, Welcome{Version: "abc", ClientVersion: 7, ICEServers: iceServers})
		ht.handle(c, validHello())
		ht.expect(c) // a second hello is ignored
	})
	rejected := []struct {
		name  string
		first Message
	}{
		{"scenario Client of another protocol version", v3},
		{"scenario v1 client", nil}, // announce does not decode
		{"scenario Invalid device identifier", longID},
		{"first message is not hello", Host{}},
		{"first message is ping", Ping{}},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			ht := newHubTest(t, cfg)
			c := ht.connect(addr)
			ht.handle(c, tt.first)
			ht.expectEnded(c, Unsupported{V: 2})
			ht.handle(c, validHello()) // must not send on the closed queue
			ht.disconnect(c)
		})
	}
}

func TestIgnoredMessages(t *testing.T) {
	ht := newHubTest(t, HubConfig{})
	idle := ht.client("idle")
	hosting, _ := ht.host("hosting")
	host, code := ht.host("host")
	guest := ht.client("guest")
	ht.join(host, guest, code.Code)
	all := []*Conn{idle, hosting, host, guest}
	for _, c := range all {
		for _, m := range []Message{
			nil, validHello(), Welcome{}, Unsupported{}, Code{}, HostFailed{},
			JoinFailed{}, Paired{}, PeerLeft{}, Pong{},
		} {
			ht.handle(c, m)
		}
	}
	for _, c := range all {
		ht.expect(c)
	}
}

func TestHelloFieldsReachPeer(t *testing.T) {
	ht := newHubTest(t, HubConfig{})
	host, code := ht.host("host")
	hello := validHello()
	hello.Name = "La\x1bp\ntop"
	guest := ht.clientFrom(ht.freshAddr(), hello)
	toHost, _ := ht.join(host, guest, code.Code)
	if want := (Peer{DeviceID: "device-1", Name: "Laptop"}); toHost.Peer != want {
		t.Errorf("scenario Name with control characters: peer = %+v, want %+v", toHost.Peer, want)
	}
}

func TestICEServers(t *testing.T) {
	two := []ICEServer{{URLs: []string{"stun:a.example", "stun:b.example"}}}
	tests := []struct {
		name       string
		configured []ICEServer
		want       []ICEServer
	}{
		{"scenario Default configuration", nil, []ICEServer{{URLs: []string{"stun:stun.l.google.com:19302"}}}},
		{"scenario Configured servers", two, two},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ht := newHubTest(t, HubConfig{ICEServers: tt.configured})
			c := ht.connect(addr)
			ht.handle(c, validHello())
			if got := one[Welcome](ht, c).ICEServers; !reflect.DeepEqual(got, tt.want) {
				t.Errorf("iceServers = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestHosting(t *testing.T) {
	t.Run("scenario New host", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{Rand: drawing("0007")})
		_, code := ht.host("host")
		if want := (Code{Code: "0007", Token: "01010101010101010101010101010101"}); code != want {
			t.Errorf("code = %+v, want %+v", code, want)
		}
	})
	t.Run("collision draws again", func(t *testing.T) {
		// The second host draws 4821 (two bytes) and then a fresh code.
		held := binary.BigEndian.AppendUint16(nil, 4821)
		source := append(append(held, make([]byte, tokenBytes)...), held...)
		source = append(source, binary.BigEndian.AppendUint16(nil, 1234)...)
		ht := newHubTest(t, HubConfig{Rand: io.MultiReader(bytes.NewReader(source), drawing())})
		_, first := ht.host("first")
		_, second := ht.host("second")
		if first.Code != "4821" || second.Code != "1234" {
			t.Errorf("codes = %s, %s, want 4821, 1234", first.Code, second.Code)
		}
	})
	t.Run("scenario Repeated host request", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{Rand: drawing("4821")})
		host, code := ht.host("host")
		if code.Code != "4821" {
			t.Fatalf("code = %s, want 4821", code.Code)
		}
		ht.handle(host, Host{})
		ht.expect(host, code)
		ht.handle(host, Host{Code: "1111", Token: "other"})
		ht.expect(host, code)

		guest := ht.client("guest")
		ht.join(host, guest, code.Code)
		ht.handle(host, Host{})
		ht.expect(host, code)
		ht.handle(guest, Host{})
		ht.expect(guest)
	})
	t.Run("scenario Codes are unique", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		codes := map[string]bool{}
		for i := range 500 {
			_, code := ht.host(fmt.Sprint(i))
			if !ValidCode(code.Code) {
				t.Fatalf("code %q is malformed", code.Code)
			}
			codes[code.Code] = true
		}
		if len(codes) != 500 {
			t.Errorf("%d distinct codes, want 500", len(codes))
		}
	})
	t.Run("no code is free", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{Rand: drawing()})
		var last *Conn
		codes := map[string]bool{}
		for range codeCount {
			c, code := ht.host("host")
			codes[code.Code] = true
			last = c
		}
		if len(codes) != codeCount {
			t.Fatalf("%d distinct codes, want %d", len(codes), codeCount)
		}
		late := ht.client("late")
		ht.handle(late, Host{})
		ht.expect(late, HostFailed{Reason: HostUnavailable})

		// A reserved code is not free either.
		ht.disconnect(last)
		ht.handle(late, Host{})
		ht.expect(late, HostFailed{Reason: HostUnavailable})
		ht.now = ht.now.Add(ReservationTime)
		ht.handle(late, Host{})
		one[Code](ht, late)
	})
}

func TestCodeLifetime(t *testing.T) {
	t.Run("scenario Code reused after a session", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		host, code := ht.host("host")
		guest := ht.client("guest")
		ht.join(host, guest, code.Code)
		ht.disconnect(guest)
		ht.expect(host, PeerLeft{Reason: PeerLeftByDisconnect})
		ht.join(host, ht.client("other"), code.Code)
	})
	t.Run("scenario Host gives the code up", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		host, code := ht.host("host")
		ht.handle(host, Unhost{})
		ht.expect(host)
		guest := ht.client("guest")
		ht.handle(guest, Join{Code: code.Code})
		ht.expect(guest, JoinFailed{Reason: JoinInvalid})
		// The former host is idle: it may join others and host again.
		other, otherCode := ht.host("other")
		ht.join(other, host, otherCode.Code)
	})
	t.Run("unhost is ignored outside hosting", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		host, code := ht.host("host")
		guest := ht.client("guest")
		ht.handle(guest, Unhost{})
		ht.join(host, guest, code.Code)
		ht.handle(host, Unhost{})
		ht.handle(guest, Unhost{})
		ht.expect(host)
		ht.expect(guest)
		ht.handle(guest, Leave{})
		ht.expect(host, PeerLeft{Reason: PeerLeftByLeave})
		ht.join(host, guest, code.Code)
	})
	t.Run("scenario Leave does not release a code", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		host, code := ht.host("host")
		guest := ht.client("guest")
		ht.handle(host, Leave{})
		ht.handle(guest, Leave{})
		ht.expect(host)
		ht.expect(guest)
		ht.join(host, guest, code.Code)
	})
}

func TestCodeReservation(t *testing.T) {
	// drop returns a hub where the host of 4821 has just disconnected.
	drop := func(t *testing.T) (*hubTest, Code) {
		ht := newHubTest(t, HubConfig{Rand: drawing("4821")})
		host, code := ht.host("host")
		ht.disconnect(host)
		ht.expectEnded(host)
		return ht, code
	}
	t.Run("scenario Host reconnects", func(t *testing.T) {
		ht, code := drop(t)
		ht.now = ht.now.Add(ReservationTime - 1)
		host := ht.client("host")
		ht.handle(host, Host(code))
		ht.expect(host, code)
		ht.join(host, ht.client("guest"), "4821")
	})
	t.Run("paired host reconnects", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		host, code := ht.host("host")
		ht.join(host, ht.client("guest"), code.Code)
		ht.disconnect(host)
		host = ht.client("host")
		ht.handle(host, Host(code))
		ht.expect(host, code)
	})
	t.Run("scenario Another client asks for a reserved code", func(t *testing.T) {
		for _, token := range []string{"", "wrong"} {
			ht, code := drop(t)
			other := ht.client("other")
			ht.handle(other, Host{Code: "4821", Token: token})
			if got := one[Code](ht, other); got.Code == "4821" || got.Token == code.Token {
				t.Errorf("token %q got %+v", token, got)
			}
		}
	})
	t.Run("scenario Reservation expires", func(t *testing.T) {
		for _, sweep := range []bool{false, true} {
			ht, code := drop(t)
			ht.now = ht.now.Add(ReservationTime)
			if sweep {
				ht.hub.Sweep(ht.now)
				if n := len(ht.hub.reserved); n != 0 {
					t.Errorf("%d reservations after Sweep, want 0", n)
				}
			}
			late := ht.client("late")
			ht.handle(late, Host(code))
			if got := one[Code](ht, late); got.Token == code.Token {
				t.Errorf("sweep %v: expired reservation was given back", sweep)
			}
			guest := ht.client("guest")
			ht.handle(guest, Join{Code: "4821"})
			ht.expect(guest, JoinFailed{Reason: JoinInvalid})

			ht.hub.rand = drawing("4821") // the code may be drawn again
			_, got := ht.host("next")
			if got.Code != "4821" {
				t.Errorf("sweep %v: code = %s, want 4821", sweep, got.Code)
			}
		}
	})
	t.Run("Sweep keeps a live reservation", func(t *testing.T) {
		ht, code := drop(t)
		ht.now = ht.now.Add(ReservationTime - 1)
		ht.hub.Sweep(ht.now)
		host := ht.client("host")
		ht.handle(host, Host(code))
		ht.expect(host, code)
	})
}

// hostFrom returns a hosting client of an address and its code message.
func (ht *hubTest) hostFrom(addr netip.Addr) (*Conn, Code) {
	ht.Helper()
	c := ht.clientFrom(addr, validHello())
	ht.handle(c, Host{})
	return c, one[Code](ht, c)
}

// hostsFrom connects n hosts of an address, disconnects them in order and
// returns their codes.
func (ht *hubTest) hostsFrom(addr netip.Addr, n int) (codes []string) {
	ht.Helper()
	conns := make([]*Conn, n)
	for i := range conns {
		c, code := ht.hostFrom(addr)
		conns[i] = c
		codes = append(codes, code.Code)
	}
	for _, c := range conns {
		ht.disconnect(c)
	}
	return codes
}

// checkReservations checks that exactly the given codes are reserved, and that
// the lists per address agree with them.
func (ht *hubTest) checkReservations(want ...string) {
	ht.Helper()
	for _, code := range want {
		if !ht.hub.isReserved(code, ht.now) {
			ht.Errorf("code %s is not reserved", code)
		}
	}
	if n := len(ht.hub.reserved); n != len(want) {
		ht.Errorf("%d reservations, want %d", n, len(want))
	}
	checkReservationLists(ht, ht.hub)
}

// checkReservationLists checks that each reservation is listed once, under its
// address, and that no address exceeds the limit.
func checkReservationLists(t testing.TB, h *Hub) {
	t.Helper()
	listed := 0
	for key, codes := range h.reservedBy {
		listed += len(codes)
		if len(codes) == 0 || len(codes) > maxReservations {
			t.Errorf("address %v holds %d reservations", key, len(codes))
		}
		for _, code := range codes {
			if h.reserved[code].key != key {
				t.Errorf("code %s is listed under %v by mistake", code, key)
			}
		}
	}
	if listed != len(h.reserved) {
		t.Errorf("%d reservations are listed, %d exist", listed, len(h.reserved))
	}
}

func TestReservationLimit(t *testing.T) {
	five := []string{"0001", "0002", "0003", "0004", "0005"}
	t.Run("scenario Many hosts from one address disconnect", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{Rand: drawing(five...)})
		ht.hostsFrom(addr, 5)
		ht.checkReservations(five[1:]...)
		guest := ht.client("guest")
		ht.handle(guest, Join{Code: "0001"})
		ht.expect(guest, JoinFailed{Reason: JoinInvalid})
		ht.handle(guest, Join{Code: "0002"})
		ht.expect(guest, JoinFailed{Reason: JoinAway})
		ht.hub.rand = drawing("0001")
		if _, code := ht.host("next"); code.Code != "0001" {
			t.Errorf("code = %s, want 0001", code.Code)
		}
	})
	t.Run("IPv6 neighbors share the limit", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{Rand: drawing(five...)})
		ht.hostsFrom(netip.MustParseAddr("2001:db8::1"), 3)
		ht.hostsFrom(netip.MustParseAddr("2001:db8::2"), 2)
		ht.checkReservations(five[1:]...)
	})
	t.Run("other addresses are not affected", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		first := ht.hostsFrom(ht.freshAddr(), maxReservations)
		second := ht.hostsFrom(ht.freshAddr(), maxReservations)
		ht.checkReservations(append(first, second...)...)
	})
	t.Run("a reclaimed code makes room", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{Rand: drawing(five...)})
		conns := make([]*Conn, 4)
		codes := make([]Code, 4)
		for i := range conns {
			conns[i], codes[i] = ht.hostFrom(addr)
		}
		for _, c := range conns {
			ht.disconnect(c)
		}
		// Reclaimed from another address, it frees a place of the first one.
		host := ht.client("host")
		ht.handle(host, Host(codes[1]))
		ht.expect(host, codes[1])
		ht.checkReservations("0001", "0003", "0004")
		ht.hostsFrom(addr, 1)
		ht.checkReservations("0001", "0003", "0004", "0005")
	})
	t.Run("expired reservations", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{Rand: drawing("0001", "0002", "0003", "0001")})
		ht.hostsFrom(addr, 2)
		ht.now = ht.now.Add(ReservationTime / 2)
		ht.hostsFrom(addr, 1)
		ht.now = ht.now.Add(ReservationTime / 2)
		ht.host("next") // draws the expired 0001
		checkReservationLists(t, ht.hub)
		ht.hub.Sweep(ht.now)
		ht.checkReservations("0003")
		ht.hub.Sweep(ht.now.Add(ReservationTime))
		ht.checkReservations()
	})
}

func TestHostTakeover(t *testing.T) {
	t.Run("scenario Host changes network", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		old, code := ht.host("host")
		host := ht.client("host")
		ht.handle(host, Host(code))
		ht.expect(host, code)
		ht.expectEnded(old, Replaced{}) // scenario Old connection is told
		ht.disconnect(old)              // must not touch the code of the new connection
		ht.join(host, ht.client("guest"), code.Code)
	})
	t.Run("scenario Takeover during a pairing", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		old, code := ht.host("host")
		guest := ht.client("guest")
		ht.join(old, guest, code.Code)
		host := ht.client("host")
		ht.handle(host, Host(code))
		ht.expect(host, code)
		ht.expect(guest, PeerLeft{Reason: PeerLeftByDisconnect})
		ht.expectEnded(old, Replaced{}) // scenario Old connection is told
		ht.join(host, guest, code.Code)
	})
	t.Run("old queue is full", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		old, code := ht.host("host")
		for range SendQueueLength {
			ht.handle(old, Ping{})
		}
		host := ht.client("host")
		ht.handle(host, Host(code))
		ht.expect(host, code)
		messages, ended := drain(t, old)
		if len(messages) != SendQueueLength || messages[len(messages)-1] != (Pong{}) || !ended {
			t.Errorf("old connection has %d messages, ended %v", len(messages), ended)
		}
		ht.checkReservations()
	})
	t.Run("takeover evicts no reservation", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{Rand: drawing("0001", "0002", "0003", "0004", "0005")})
		codes := ht.hostsFrom(addr, maxReservations)
		_, code := ht.hostFrom(addr)
		host := ht.clientFrom(addr, validHello())
		ht.handle(host, Host(code))
		ht.expect(host, code)
		ht.checkReservations(codes...)
	})
	t.Run("scenario Wrong token", func(t *testing.T) {
		ht := newHubTest(t, HubConfig{})
		old, code := ht.host("host")
		for _, token := range []string{"", "wrong"} {
			other := ht.client("other")
			ht.handle(other, Host{Code: code.Code, Token: token})
			if got := one[Code](ht, other); got.Code == code.Code {
				t.Errorf("token %q took the code over", token)
			}
		}
		ht.expect(old)
		ht.join(old, ht.client("guest"), code.Code)
	})
}
