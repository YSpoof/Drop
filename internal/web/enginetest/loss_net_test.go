package enginetest_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/web/enginetest"
)

// lossNet is what lies between the two clients: a signaling server that can
// stop, a proxy to it for each client, and a UDP relay for each address that a
// client offers. The relays carry all packets of the links.
type lossNet struct {
	t            *testing.T
	server       *enginetest.Server
	page, native *lossProxy
	// quota is how many bytes of content each direction still lets through, or 0
	// for no limit. It holds a transfer in the middle, however fast the computer is.
	// Repeated packets count too, so less of a file arrives.
	quota atomic.Int64
	// deployment is the version of the service worker.
	deployment atomic.Int64

	hub     atomic.Pointer[signaling.Server] // nil while the server is down
	stopHub func()

	ctx     context.Context
	mu      sync.Mutex
	wires   map[string]*atomic.Bool // whether a link is cut, by its identifier
	sockets []*net.UDPConn
	closed  bool
	running sync.WaitGroup
}

func newLossNet(t *testing.T) *lossNet {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	n := &lossNet{t: t, server: enginetest.NewServer(t), ctx: ctx, wires: map[string]*atomic.Bool{}}
	n.page = &lossProxy{net: n, conns: map[*lossConn]bool{}}
	n.native = &lossProxy{net: n, conns: map[*lossConn]bool{}}
	serveAddress(n.server)
	n.server.Handle("/worker/serviceWorkerBuild.js", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `export const version = "build%d", buildFiles = [], publicFiles = [];`, n.deployment.Load())
	}))
	n.server.Handle("/ws", n.page)
	n.server.Handle("/native", n.native)
	n.server.Handle("/hub", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hub := n.hub.Load(); hub != nil {
			hub.ServeHTTP(w, r)
			return
		}
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(func() {
		cancel()
		n.mu.Lock()
		n.closed = true
		for _, s := range n.sockets {
			s.Close()
		}
		n.mu.Unlock()
		n.stopHub()
		n.running.Wait()
	})
	n.startHub(newLossHub())
	return n
}

func newLossHub() *signaling.Hub {
	return signaling.NewHub(signaling.HubConfig{
		Version: "server-1", ClientVersion: 7,
		// It answers nobody, on a port that Firefox does not refuse, as in feedServer.
		ICEServers: []signaling.ICEServer{{URLs: []string{"stun:127.0.0.1:2"}}},
	})
}

// startHub starts the signaling server. With the hub of an earlier one it still
// knows the codes, and with a new one it knows nothing, as after a restart.
func (n *lossNet) startHub(hub *signaling.Hub) {
	server := signaling.NewServer(hub, signaling.ServerOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.Run(ctx)
	}()
	n.hub.Store(server)
	n.stopHub = func() {
		n.hub.Store(nil)
		cancel()
		<-done
	}
}

// begin counts a goroutine or request that the end of the test waits for.
func (n *lossNet) begin() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.closed {
		n.running.Add(1)
	}
	return !n.closed
}

// cut makes the current links lose every packet from now on, without a word to
// either side. Later links work, without a quota.
func (n *lossNet) cut() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, isCut := range n.wires {
		isCut.Store(true)
	}
	n.quota.Store(0)
}

// lossProxy passes on the signaling messages of one client.
type lossProxy struct {
	net    *lossNet
	mu     sync.Mutex
	conns  map[*lossConn]bool
	kept   rtc.Kept // what the client could keep for a restored session
	paired int      // how often the server has paired the client
}

type lossConn struct {
	client, server *websocket.Conn
	dead           atomic.Bool // the client gets no word through any more
}

func (p *lossProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := p.net.ctx
	if !p.net.begin() {
		return
	}
	defer p.net.running.Done()
	server, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(p.net.server.URL, "http")+"/hub", nil)
	if err != nil {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	defer server.CloseNow()
	client, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer client.CloseNow()
	client.SetReadLimit(signaling.MaxMessageSize)
	server.SetReadLimit(signaling.MaxMessageSize)
	c := &lossConn{client: client, server: server}
	p.mu.Lock()
	p.conns[c] = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.conns, c)
		p.mu.Unlock()
	}()

	var back sync.WaitGroup
	defer back.Wait()
	defer server.CloseNow()
	back.Go(func() {
		for {
			_, data, err := server.Read(ctx)
			if err != nil {
				if !c.dead.Load() {
					client.CloseNow()
				}
				return
			}
			p.note(data)
			_ = client.Write(ctx, websocket.MessageText, data)
		}
	})
	for {
		_, data, err := client.Read(ctx)
		if err != nil {
			return
		}
		p.note(data)
		if data = p.net.redirect(data); data != nil && !c.dead.Load() {
			_ = server.Write(ctx, websocket.MessageText, data)
		}
	}
}

// note keeps what a restored session needs. No event of a session has the token.
func (p *lossProxy) note(data []byte) {
	message, err := signaling.Decode(data)
	if err != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch m := message.(type) {
	case signaling.Code:
		p.kept.Role, p.kept.Code, p.kept.Token = signaling.RoleHost, m.Code, m.Token
	case signaling.Join:
		p.kept.Role, p.kept.Code = signaling.RoleGuest, m.Code
	case signaling.Paired:
		p.paired++
		p.kept.PeerID = m.Peer.DeviceID
		if m.Token != "" {
			p.kept.Token = m.Token
		}
	}
}

// session returns what the client could keep, and how often it was paired.
func (p *lossProxy) session() (kept rtc.Kept, paired int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.kept, p.paired
}

// waitPaired waits until the server has paired the client this often.
func (p *lossProxy) waitPaired(t *testing.T, times int) {
	t.Helper()
	for limit := time.Now().Add(endToEndTimeout); ; time.Sleep(50 * time.Millisecond) {
		if _, paired := p.session(); paired >= times {
			return
		}
		if time.Now().After(limit) {
			t.Fatalf("the server did not pair a client %d times within %v", times, endToEndTimeout)
		}
	}
}

func (p *lossProxy) forEach(end func(*lossConn)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for c := range p.conns {
		end(c)
	}
}

// drop ends the connections of the client on both sides.
func (p *lossProxy) drop() {
	p.forEach(func(c *lossConn) { c.client.CloseNow() })
}

// silence ends them for the server alone. What the client still says is lost, as
// if its process had been killed.
func (p *lossProxy) silence() {
	p.forEach(func(c *lossConn) {
		c.dead.Store(true)
		c.server.CloseNow()
	})
}

// redirect leads the candidates of a client through relays. The result is nil
// for a candidate that has none: only UDP over IPv4 is needed.
func (n *lossNet) redirect(data []byte) []byte {
	message, err := signaling.Decode(data)
	signal, ok := message.(signaling.Signal)
	if err != nil || !ok {
		return data
	}
	negotiation, err := rtc.Decode(signal.Data)
	if err != nil {
		return data
	}
	switch m := negotiation.(type) {
	case rtc.Description:
		// Each candidate also comes alone.
		lines := strings.SplitAfter(m.Description.SDP, "\n")
		m.Description.SDP = strings.Join(slices.DeleteFunc(lines, func(line string) bool {
			return strings.HasPrefix(line, "a=candidate") || strings.HasPrefix(line, "a=end-of-candidates")
		}), "")
		negotiation = m
	case rtc.Candidate:
		// candidate:<foundation> <component> <protocol> <priority> <address> <port> typ host
		fields := strings.Fields(m.Candidate.Candidate)
		if len(fields) < 8 || !strings.EqualFold(fields[2], "udp") || fields[7] != "host" {
			return nil
		}
		target, err := netip.ParseAddrPort(net.JoinHostPort(fields[4], fields[5]))
		if err != nil || !target.Addr().Is4() {
			return nil
		}
		port, err := n.relay(m.Link, target)
		if err != nil {
			return nil
		}
		fields[5] = strconv.Itoa(port)
		m.Candidate.Candidate = strings.Join(fields, " ")
		negotiation = m
	}
	if signal.Data, err = rtc.Encode(negotiation); err == nil {
		data, err = signaling.Encode(signal)
	}
	if err != nil {
		n.t.Error(err)
		return nil
	}
	return data
}

// relay opens a port that stands for that of a client, on the same address.
func (n *lossNet) relay(link string, target netip.AddrPort) (port int, err error) {
	front, err := n.listen(func() (*net.UDPConn, error) {
		return net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(target.Addr(), 0)))
	})
	if err != nil {
		return 0, err
	}
	n.mu.Lock()
	if n.wires[link] == nil {
		n.wires[link] = &atomic.Bool{}
	}
	isCut := n.wires[link]
	n.mu.Unlock()
	if n.begin() {
		go n.forward(isCut, front, target)
	}
	return front.LocalAddr().(*net.UDPAddr).Port, nil
}

func (n *lossNet) listen(open func() (*net.UDPConn, error)) (*net.UDPConn, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil, net.ErrClosed
	}
	s, err := open()
	if err == nil {
		_ = s.SetReadBuffer(4 << 20) // The system may allow less.
		n.sockets = append(n.sockets, s)
	}
	return s, err
}

// forward passes on what arrives at front to target, and the answers back. Each
// sender gets a socket of its own, as behind a NAT.
func (n *lossNet) forward(isCut *atomic.Bool, front *net.UDPConn, target netip.AddrPort) {
	defer n.running.Done()
	senders := map[netip.AddrPort]*net.UDPConn{}
	var used int64
	buf := make([]byte, 64<<10)
	for {
		size, from, err := front.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		back := senders[from]
		if back == nil {
			back, err = n.listen(func() (*net.UDPConn, error) {
				return net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(target))
			})
			if err != nil {
				continue
			}
			senders[from] = back
			if n.begin() {
				go n.answer(isCut, front, from, back)
			}
		}
		if n.pass(isCut, size, &used) {
			_, _ = back.Write(buf[:size]) // It fails when the client has closed its port.
		}
	}
}

func (n *lossNet) answer(isCut *atomic.Bool, front *net.UDPConn, to netip.AddrPort, back *net.UDPConn) {
	defer n.running.Done()
	var used int64
	buf := make([]byte, 64<<10)
	for {
		size, err := back.Read(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err == nil && n.pass(isCut, size, &used) {
			_, _ = front.WriteToUDPAddrPort(buf[:size], to)
		}
	}
}

// pass reports whether a packet gets through. Packets without content, such as
// acknowledgements and the checks of the connection, are smaller than 600 bytes.
func (n *lossNet) pass(isCut *atomic.Bool, size int, used *int64) bool {
	if quota := n.quota.Load(); quota > 0 && size >= 600 {
		if *used >= quota {
			return false
		}
		*used += int64(size)
	}
	return !isCut.Load()
}
