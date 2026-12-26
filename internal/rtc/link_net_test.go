package rtc

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/pion/transport/v5"
	"github.com/pion/webrtc/v4"

	"drop/internal/signaling"
)

// useLoopback makes pion use the loopback interface alone, as on a computer
// without a network.
func useLoopback(t *testing.T, s *webrtc.SettingEngine) {
	n, err := newLinkNet(context.Background())
	if err != nil {
		t.Error(err)
		return
	}
	all, err := n.Net.Interfaces()
	if err != nil {
		t.Error(err)
		return
	}
	n.interfaces = usableInterfaces(slices.DeleteFunc(slices.Clone(all), func(i *transport.Interface) bool { return !isLoopback(i) }))
	s.SetNet(n)
}

// TestNoLinkLocalAddresses verifies that pion does not get the addresses that
// make a link slow on a computer with many interfaces, or that lead nowhere.
func TestNoLinkLocalAddresses(t *testing.T) {
	const connected = net.FlagUp | net.FlagRunning
	bridge := transport.NewInterface(net.Interface{Name: "bridge0", Flags: connected})
	for _, cidr := range []string{"172.17.0.1/16", "169.254.7.7/16", "fe80::1/64", "fd00::1/64", "2001:db8::1/64"} {
		ip, network, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		network.IP = ip
		bridge.AddAddress(network)
	}
	unused := transport.NewInterface(net.Interface{Name: "tap0", Flags: connected})
	unused.AddAddress(&net.IPNet{IP: net.ParseIP("fe80::2"), Mask: net.CIDRMask(64, 128)})

	noCarrier := transport.NewInterface(net.Interface{Name: "docker0", Flags: net.FlagUp})
	off := transport.NewInterface(net.Interface{Name: "eth1", Flags: net.FlagBroadcast})
	for _, i := range []*transport.Interface{noCarrier, off} {
		i.AddAddress(&net.IPNet{IP: net.IPv4(192, 168, 5, 1), Mask: net.CIDRMask(24, 32)})
	}
	loopback := transport.NewInterface(net.Interface{Name: "lo", Flags: connected | net.FlagLoopback})

	kept := usableInterfaces([]*transport.Interface{noCarrier, bridge, off, unused, loopback})
	if len(kept) != 2 || kept[0].Name != "bridge0" || kept[0].Flags != connected || kept[1].Name != "tap0" {
		t.Fatalf("interfaces %v", kept)
	}
	addrs, err := kept[0].Addrs()
	if got, want := fmt.Sprint(addrs), "[172.17.0.1/16 169.254.7.7/16 fd00::1/64 2001:db8::1/64]"; err != nil || got != want {
		t.Errorf("addresses %s, %v, want %s", got, err, want)
	}
	if addrs, _ := kept[1].Addrs(); len(addrs) != 0 {
		t.Errorf("addresses %v of an interface with a link-local one", addrs)
	}

	// The same on the interfaces of this computer.
	guest, _ := connect(t, LinkConfig{}, LinkConfig{})
	for _, s := range guest.pc.GetStats() {
		c, ok := s.(webrtc.ICECandidateStats)
		if !ok || c.Type != webrtc.StatsTypeLocalCandidate {
			continue
		}
		if ip, err := netip.ParseAddr(c.IP); err != nil || ip.Is6() && ip.IsLinkLocalUnicast() {
			t.Errorf("local candidate with address %q, %v", c.IP, err)
		}
	}
}

// TestLoopbackOnlyWithoutNetwork verifies that pion gets 127.0.0.1 only on a
// computer without another address. A guest on the computer of its host would
// choose it, and Firefox, which never checks a loopback address, could not agree.
func TestLoopbackOnlyWithoutNetwork(t *testing.T) {
	const connected = net.FlagUp | net.FlagRunning
	with := func(name string, flags net.Flags, ip net.IP) *transport.Interface {
		i := transport.NewInterface(net.Interface{Name: name, Flags: connected | flags})
		i.AddAddress(&net.IPNet{IP: ip, Mask: net.CIDRMask(8*len(ip)-8, 8*len(ip))})
		return i
	}
	loopback := with("lo", net.FlagLoopback, net.IPv4(127, 0, 0, 1).To4())
	network := with("eth0", 0, net.IPv4(192, 168, 5, 1).To4())
	linkLocal := with("tap0", 0, net.ParseIP("fe80::2"))
	for _, tt := range []struct {
		name string
		all  []*transport.Interface
		want []string
	}{
		{"network", []*transport.Interface{loopback, network}, []string{"eth0"}},
		{"no network", []*transport.Interface{loopback}, []string{"lo"}},
		{"no usable address", []*transport.Interface{loopback, linkLocal}, []string{"lo", "tap0"}},
	} {
		var got []string
		for _, i := range usableInterfaces(tt.all) {
			got = append(got, i.Name)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: interfaces %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestResolveUDPAddr(t *testing.T) {
	n, err := newLinkNet(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ network, address string }{
		{"udp4", "127.0.0.1:3478"},
		{"udp", "127.0.0.1:3478"},
		{"udp6", "[::1]:3478"},
		{"udp4", "224.0.0.251:5353"}, // pion looks up the two addresses of mDNS.
		{"udp6", "[ff02::fb]:5353"},
		{"udp4", "localhost:3478"},
		{"udp6", "127.0.0.1:3478"},
		{"udp4", "127.0.0.1"},
	} {
		want, wantErr := net.ResolveUDPAddr(tt.network, tt.address)
		got, err := n.ResolveUDPAddr(tt.network, tt.address)
		if (err != nil) != (wantErr != nil) || got.String() != want.String() {
			t.Errorf("%s %s = %v, %v, want %v, %v", tt.network, tt.address, got, err, want, wantErr)
		}
	}
}

// TestCloseDuringNameLookup closes a link while pion looks up the name of the
// STUN server and no name server answers.
func TestCloseDuringNameLookup(t *testing.T) {
	checkGoroutines(t)
	asked := make(chan struct{}, 1)
	earlier := net.DefaultResolver
	t.Cleanup(func() { net.DefaultResolver = earlier })
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			notify(asked)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	l := newTestLink(t, LinkConfig{
		ID: NewLinkID(), Guest: true, Send: func(Negotiation) {},
		ICEServers: []signaling.ICEServer{{URLs: []string{"stun:stun.invalid:3478"}}},
	})
	select {
	case <-asked:
	case <-time.After(10 * time.Second):
		t.Fatal("the name of the server was not looked up")
	}
	start := time.Now()
	closeInTime(t, l)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("Close took %v", took)
	}
}
