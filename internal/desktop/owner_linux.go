package desktop

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// tcpEstablished is the state of an open connection. Rows in other states can
// lack the user: the system writes 0, the number of root, for a closed socket.
const tcpEstablished = "01"

// currentUser returns the number of the user who runs the app.
func currentUser() (string, error) {
	return strconv.Itoa(os.Getuid()), nil
}

// connectionUser returns the number of the user whose program holds the client
// end of a connection. It fails with errNoOwner when the system lists none.
func connectionUser(client, server netip.AddrPort) (string, error) {
	// A client can use an IPv6 socket for an IPv4 address.
	for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		table, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue // a system without IPv6 has no tcp6
		}
		if err != nil {
			return "", err
		}
		if user, ok := findUser(string(table), client, server); ok {
			return user, nil
		}
	}
	return "", errNoOwner
}

// findUser returns the user of the socket in a table of /proc/net whose own
// address is client and whose peer is server.
func findUser(table string, client, server netip.AddrPort) (string, bool) {
	for line := range strings.Lines(table) {
		// Number, own address, peer, state, queues, timer, retransmits, user.
		fields := strings.Fields(line)
		if len(fields) < 8 || fields[3] != tcpEstablished {
			continue
		}
		local, localOK := parseProcAddr(fields[1])
		remote, remoteOK := parseProcAddr(fields[2])
		if localOK && remoteOK && local == client && remote == server {
			return fields[7], true
		}
	}
	return "", false
}

// parseProcAddr reads an address such as 0100007F:1F90. The kernel prints each
// 32 bits of the address as one number in the byte order of the computer. An
// IPv4 address inside an IPv6 one is returned as IPv4.
func parseProcAddr(s string) (netip.AddrPort, bool) {
	hexAddr, hexPort, _ := strings.Cut(s, ":")
	ip, err := hex.DecodeString(hexAddr)
	if err != nil || len(ip)%4 != 0 {
		return netip.AddrPort{}, false
	}
	for i := 0; i < len(ip); i += 4 {
		binary.NativeEndian.PutUint32(ip[i:], binary.BigEndian.Uint32(ip[i:]))
	}
	addr, ok := netip.AddrFromSlice(ip)
	port, err := strconv.ParseUint(hexPort, 16, 16)
	return netip.AddrPortFrom(addr.Unmap(), uint16(port)), ok && err == nil
}
