package desktop

import (
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"testing"
)

const (
	tcpSample = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 64608263 1 0000000000000000 99 0 0 10 0
   1: 0100007F:1F90 0100007F:9C40 01 00000000:00000000 00:00000000 00000000  1000        0 64608264 1 0000000000000000 20 4 30 10 -1
   2: 0100007F:9C40 0100007F:1F90 01 00000000:00000000 00:00000000 00000000  1001        0 64608265 1 0000000000000000 20 4 30 10 -1
   3: 0100007F:9C41 0100007F:1F90 06 00000000:00000000 03:00000F9E 00000000     0        0 0 3 0000000000000000
   4: 0100007F:9C42 0100007F:1F91 01 00000000:00000000 00:00000000 00000000  1002        0 64608266 1 0000000000000000 20 4 30 10 -1
   5: 0200007F:9C43 0100007F:1F90 01 00000000:00000000 00:00000000 00000000  1003        0 64608267 1 0000000000000000 20 4 30 10 -1
   6: 0100007F:9C44 0100007F:1F90 01
`
	tcp6Sample = `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000001000000:9C40 00000000000000000000000001000000:1F90 01 00000000:00000000 00:00000000 00000000  1004        0 2713 1 0000000000000000 99 0 0 10 0
   1: 0000000000000000FFFF00000100007F:9C40 0000000000000000FFFF00000100007F:1F90 01 00000000:00000000 00:00000000 00000000  1000        0 2714 1 0000000000000000 20 4 30 10 -1
`
)

func TestFindUser(t *testing.T) {
	tests := map[string]struct {
		table, client, server string
		want                  string // empty when no user is found
	}{
		"IPv4 socket of another user":      {tcpSample, "127.0.0.1:40000", "127.0.0.1:8080", "1001"},
		"own end of the same connection":   {tcpSample, "127.0.0.1:8080", "127.0.0.1:40000", "1000"},
		"mapped address in an IPv6 socket": {tcp6Sample, "127.0.0.1:40000", "127.0.0.1:8080", "1000"},
		"IPv6 address":                     {tcp6Sample, "[::1]:40000", "[::1]:8080", "1004"},
		"port not listed":                  {tcpSample, "127.0.0.1:39999", "127.0.0.1:8080", ""},
		"closed, listed with user 0":       {tcpSample, "127.0.0.1:40001", "127.0.0.1:8080", ""},
		"connected to another port":        {tcpSample, "127.0.0.1:40002", "127.0.0.1:8080", ""},
		"port on another address":          {tcpSample, "127.0.0.1:40003", "127.0.0.1:8080", ""},
		"row that is cut off":              {tcpSample, "127.0.0.1:40004", "127.0.0.1:8080", ""},
		"empty table":                      {"", "127.0.0.1:40000", "127.0.0.1:8080", ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok := findUser(tt.table, netip.MustParseAddrPort(tt.client), netip.MustParseAddrPort(tt.server))
			if got != tt.want || ok != (tt.want != "") {
				t.Errorf("got %q, %v, want %q", got, ok, tt.want)
			}
		})
	}
}

func TestParseProcAddrRefusesNonsense(t *testing.T) {
	for _, s := range []string{"", ":", "0100007F", "0100007F:", "0100007F:12345", "0100007:1F90", "01000000007F:1F90", "zz00007F:1F90"} {
		if got, ok := parseProcAddr(s); ok {
			t.Errorf("%q was read as %v", s, got)
		}
	}
}

// Requirement "Only the user of the app", with the real lookup for a client
// that reaches the IPv4 address through an IPv6 socket.
func TestOwnClientOnMappedSocket(t *testing.T) {
	st := startServer(t, nil)
	fd, err := syscall.Socket(syscall.AF_INET6, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Skipf("no IPv6 sockets: %v", err)
	}
	file := os.NewFile(uintptr(fd), "client")
	defer file.Close()
	to := &syscall.SockaddrInet6{Port: st.srv.port, Addr: netip.MustParseAddr("::ffff:127.0.0.1").As16()}
	if err := syscall.Connect(fd, to); err != nil {
		t.Fatal(err)
	}
	conn, err := net.FileConn(file)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cookie := st.srv.Cookie()
	resp := exchange(t, conn, "GET / HTTP/1.1\r\nHost: "+strings.TrimPrefix(st.srv.Origin(), "http://")+
		"\r\nCookie: "+cookie.Name+"="+cookie.Value+"\r\n\r\n")
	if resp.StatusCode != http.StatusOK || st.reached.Load() != 1 {
		t.Errorf("status %d, handler reached %d times", resp.StatusCode, st.reached.Load())
	}
}
