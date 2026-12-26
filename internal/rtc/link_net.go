package rtc

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
)

// tuneSocket, when not nil, is given each UDP socket that pion opens. Only a
// measurement in the tests sets it.
var tuneSocket func(transport.UDPConn)

// linkNet is the network that pion sees for one link.
type linkNet struct {
	*stdnet.Net
	// ctx ends the lookups of names. pion cannot cancel them, but waits for
	// them when it closes a connection.
	ctx        context.Context
	interfaces []*transport.Interface
}

func newLinkNet(ctx context.Context) (*linkNet, error) {
	system, err := stdnet.NewNet()
	if err != nil {
		return nil, err
	}
	all, err := system.Interfaces()
	if err != nil {
		return nil, err
	}
	return &linkNet{Net: system, ctx: ctx, interfaces: usableInterfaces(all)}, nil
}

// usableInterfaces leaves out interfaces and addresses that only cost time: pion
// checks each address with every address of the peer, and on a computer with many
// interfaces these checks delay the link by seconds.
//
// These are interfaces that are off or not connected, such as the bridge of
// Docker after its last container has ended, and the IPv6 link-local addresses,
// which pion checks but never tells the peer about. An IP filter of pion would
// also remove these, but then pion asks the STUN servers once from each address
// instead of once.
//
// The loopback interface stays only when no other one has an address. A guest on
// the computer of its host reaches the host from 127.0.0.1 too, and pion, which
// prefers the first interface, would choose that way for good. Firefox answers
// there but never checks a loopback address itself, so the link would not open.
// The price: a link between two clients of one computer ends when the computer
// loses its network.
func usableInterfaces(all []*transport.Interface) []*transport.Interface {
	const connected = net.FlagUp | net.FlagRunning
	kept := make([]*transport.Interface, 0, len(all))
	hasNetwork := false
	for _, from := range all {
		if from.Flags&connected != connected {
			continue
		}
		to := transport.NewInterface(from.Interface)
		addrs, _ := from.Addrs() // The only error is that there are none.
		for _, addr := range addrs {
			ip, ok := addr.(*net.IPNet)
			if ok && ip.IP.To4() == nil && ip.IP.IsLinkLocalUnicast() {
				continue
			}
			to.AddAddress(addr)
			hasNetwork = hasNetwork || !isLoopback(to)
		}
		kept = append(kept, to)
	}
	if hasNetwork {
		kept = slices.DeleteFunc(kept, isLoopback)
	}
	return kept
}

func isLoopback(i *transport.Interface) bool { return i.Flags&net.FlagLoopback != 0 }

// Interfaces returns the interfaces with the addresses that pion may use.
func (n *linkNet) Interfaces() ([]*transport.Interface, error) { return n.interfaces, nil }

// ListenUDP is net.ListenUDP, with tuneSocket applied to the socket.
func (n *linkNet) ListenUDP(network string, addr *net.UDPAddr) (transport.UDPConn, error) {
	conn, err := n.Net.ListenUDP(network, addr)
	if err == nil && tuneSocket != nil {
		tuneSocket(conn)
	}
	return conn, err
}

// ResolveUDPAddr is net.ResolveUDPAddr for a host and a port, but it stops when
// the link ends.
func (n *linkNet) ResolveUDPAddr(network, address string) (*net.UDPAddr, error) {
	host, service, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := net.DefaultResolver.LookupPort(n.ctx, network, service)
	if err != nil {
		return nil, err
	}
	// "udp", "udp4" and "udp6" become "ip", "ip4" and "ip6".
	ips, err := net.DefaultResolver.LookupNetIP(n.ctx, "ip"+strings.TrimPrefix(network, "udp"), host)
	if err != nil {
		return nil, err
	}
	// Like the net package, prefer IPv4 when both would do.
	ip := ips[max(0, slices.IndexFunc(ips, func(ip netip.Addr) bool { return ip.Unmap().Is4() }))]
	return net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip.Unmap(), uint16(port))), nil
}
