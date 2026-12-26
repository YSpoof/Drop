package rtc_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/transfer"
)

// scene is two peers, the signaling server between them and the network that
// their links use.
type scene struct {
	t       *testing.T
	url     string
	network *network

	mu          sync.Mutex    // guards what the peers have recorded
	changed     chan struct{} // receives a value after each event
	host, guest *peer
}

func newScene(t *testing.T) *scene {
	t.Helper()
	if !relayed().IsValid() {
		t.Skip("the relays need an IPv4 address, and the network of this computer has only IPv6")
	}
	s := &scene{t: t, network: &network{t: t}, changed: make(chan struct{}, 1)}
	s.url = startSignaling(t, s.network)
	s.host = s.newPeer("host", true)
	s.guest = s.newPeer("guest", false)
	return s
}

// wait returns when ok holds, which runs with mu locked. Its failure shows the
// last events of both sides.
func (s *scene) wait(t *testing.T, what string, limit time.Duration, ok func() bool) {
	t.Helper()
	timeout := time.After(limit)
	for {
		s.mu.Lock()
		done := ok()
		s.mu.Unlock()
		if done {
			return
		}
		select {
		case <-s.changed:
		case <-timeout:
			t.Fatalf("not within %v: %s\n%s", limit, what, s.lastEvents())
		}
	}
}

func (s *scene) lastEvents() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	for _, p := range []*peer{s.host, s.guest} {
		fmt.Fprintf(&b, "last events of the %s:\n", p.device)
		for _, line := range p.log[max(0, len(p.log)-30):] {
			fmt.Fprintf(&b, "  %s\n", line)
		}
	}
	return b.String()
}

// peer is one device: an engine with a folder of its own files and a download
// folder, and its session.
type peer struct {
	scene        *scene
	device       string
	sources, dir string
	engine       *transfer.Engine
	sink         *transfer.FileSink
	session      *rtc.Session
	auto         bool // automatic download; without it the peer pulls each new offer itself
	closing      sync.Once

	// Guarded by scene.mu.

	own      map[string]*item
	received map[string]*item
	links    []rtc.LinkState
	code     string
	problems []string
	end      *rtc.SessionEnded
	log      []string
	progress string // ID in the last event when that is a Progress, or empty
}

// item is what the events have told about one item.
type item struct {
	kind, name, text, savedAs string
	size                      int64
	state                     transfer.State
	reason                    string
	offers                    int
	progress                  int64 // bytes stored, or credited for an own item
	interruptedAt             int64 // progress at the loss of the link, or 0
	resumedAt                 int64 // first progress after that, or the size when it was done before any
}

func (s *scene) newPeer(device string, auto bool) *peer {
	s.t.Helper()
	p := &peer{
		scene: s, device: device, auto: auto, sources: s.t.TempDir(), dir: s.t.TempDir(),
		own: map[string]*item{}, received: map[string]*item{},
	}
	sink, err := transfer.NewFileSink(p.dir, time.Now())
	if err != nil {
		s.t.Fatal(err)
	}
	p.sink = sink
	p.engine = transfer.NewEngine(transfer.Config{DeviceID: device, Sink: sink, AutoDownload: auto, OnEvent: p.onEvent})
	s.t.Cleanup(p.close)
	return p
}

func (p *peer) config() rtc.Config {
	return rtc.Config{URL: p.scene.url, Engine: p.engine, Hello: func(context.Context) signaling.Hello {
		return signaling.Hello{Kind: signaling.KindCLI, Version: "1", DeviceID: p.device, Name: p.device + "'s name"}
	}}
}

// close ends what the peer runs, in the order that a client has to keep.
func (p *peer) close() {
	p.closing.Do(func() {
		if p.session != nil {
			p.session.End()
			select {
			case <-p.session.Done():
			case <-time.After(time.Minute):
				p.scene.t.Errorf("the session of the %s does not end\n%s", p.device, p.scene.lastEvents())
				return // Closing the engine under a running session tells nothing more.
			}
		}
		p.engine.Close()
		if err := p.sink.Close(); err != nil {
			p.scene.t.Error(err)
		}
	})
}

func (p *peer) onEvent(e transfer.Event) {
	p.scene.mu.Lock()
	pull := p.record(e)
	p.scene.mu.Unlock()
	if pull != "" {
		p.engine.Pull(pull)
	}
	select {
	case p.scene.changed <- struct{}{}:
	default:
	}
}

// record returns the ID of a new file that the peer has to pull, or "".
func (p *peer) record(e transfer.Event) (pull string) {
	line := fmt.Sprintf("%s %T%+v", time.Now().Format("15:04:05.000"), e, e)
	if progress, ok := e.(transfer.Progress); ok && p.progress == progress.ID {
		p.log[len(p.log)-1] = line // Only the last one of a row counts.
	} else {
		p.log = append(p.log, line)
		p.progress = progress.ID
	}

	switch e := e.(type) {
	case rtc.Code:
		p.code = e.Code
	case rtc.LinkState:
		p.links = append(p.links, e)
	case rtc.SessionEnded:
		p.end = &e
	case transfer.AddedProblem:
		p.problems = append(p.problems, line)
	case transfer.OwnItem:
		p.own[e.ID] = &item{kind: e.Kind, name: e.Name, text: e.Text, size: e.Size, state: transfer.StateOffered, offers: 1}
	case transfer.OwnItemRemoved:
		delete(p.own, e.ID)
	case transfer.OwnState:
		if i := p.own[e.ID]; i != nil {
			i.state, i.reason = e.State, e.Reason
		}
	case transfer.OfferReceived:
		if i := p.received[e.ID]; i != nil {
			i.offers++
			return ""
		}
		p.received[e.ID] = &item{kind: e.Kind, name: e.Name, text: e.Text, size: e.Size, state: transfer.StateAvailable, offers: 1}
		if e.Kind == transfer.KindFile && !p.auto {
			return e.ID
		}
	case transfer.OfferRemoved:
		delete(p.received, e.ID)
	case transfer.ReceivedState:
		i := p.received[e.ID]
		if i == nil {
			p.problems = append(p.problems, "state of an unknown item: "+line)
			return ""
		}
		i.state, i.reason, i.savedAs = e.State, e.Reason, e.SavedAs
		switch {
		case e.State == transfer.StateInterrupted:
			i.interruptedAt, i.resumedAt = i.progress, 0
		case e.State == transfer.StateDone && i.interruptedAt > 0 && i.resumedAt == 0:
			i.resumedAt = i.size
		}
	case transfer.Progress:
		if i := p.own[e.ID]; i != nil && e.Own {
			i.progress = e.Bytes
		}
		if i := p.received[e.ID]; i != nil && !e.Own {
			i.progress = e.Bytes
			if i.interruptedAt > 0 && i.resumedAt == 0 {
				i.resumedAt = e.Bytes
			}
		}
	}
	return ""
}

// find returns the item with this name or text, or nil. The caller holds mu.
func find(items map[string]*item, nameOrText string) *item {
	for _, i := range items {
		if i.name == nameOrText && i.kind == transfer.KindFile || i.text == nameOrText && i.kind == transfer.KindText {
			return i
		}
	}
	return nil
}

// arrived reports whether both sides regard the item that the other side sent
// to p as finished. The caller holds mu.
func (p *peer) arrived(nameOrText string) bool {
	in, out := find(p.received, nameOrText), find(p.other().own, nameOrText)
	return in != nil && out != nil && in.state == transfer.StateDone && out.state == transfer.StateDelivered
}

func (p *peer) other() *peer {
	if p == p.scene.host {
		return p.scene.guest
	}
	return p.scene.host
}

// startSignaling runs a real signaling server. A proxy in front of it passes
// every message on and leads the ICE candidates through the network of the test.
func startSignaling(t *testing.T, network *network) (url string) {
	t.Helper()
	hub := signaling.NewHub(signaling.HubConfig{
		Version: "test", ClientVersion: 1,
		ICEServers: []signaling.ICEServer{{URLs: []string{}}}, // An empty list means the default server.
	})
	server := signaling.NewServer(hub, signaling.ServerOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	var running sync.WaitGroup
	running.Go(func() { server.Run(ctx) })
	origin := httptest.NewServer(server)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		running.Add(1)
		defer running.Done()
		if err := serveProxy(ctx, w, r, "ws"+strings.TrimPrefix(origin.URL, "http"), network); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(func() {
		cancel()
		proxy.Close()
		origin.Close()
		running.Wait()
		network.close()
		http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	})
	return "ws" + strings.TrimPrefix(proxy.URL, "http")
}

func serveProxy(ctx context.Context, w http.ResponseWriter, r *http.Request, url string, network *network) error {
	client, err := websocket.Accept(w, r, nil)
	if err != nil {
		return err
	}
	defer client.CloseNow()
	server, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		return err
	}
	client.SetReadLimit(signaling.MaxMessageSize)
	server.SetReadLimit(signaling.MaxMessageSize)
	var back sync.WaitGroup
	defer back.Wait()
	defer server.CloseNow()
	back.Go(func() {
		defer client.CloseNow()
		for {
			_, data, err := server.Read(ctx)
			if err != nil {
				return
			}
			// It goes on reading for the ping below when the client is gone.
			_ = client.Write(ctx, websocket.MessageText, data)
		}
	})
	var device string // known after the hello
	for {
		_, data, err := client.Read(ctx)
		if err != nil {
			break
		}
		if data = network.redirect(&device, data); data == nil {
			continue
		}
		if server.Write(ctx, websocket.MessageText, data) != nil {
			break
		}
	}
	// The server has handled the last messages when it answers.
	ping, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_ = server.Ping(ping)
	return nil
}

// network carries the packets of all links through UDP relays on this computer, so
// that a test can cut a link from outside.
type network struct {
	t *testing.T
	// quota is how many bytes of content each direction lets through at full
	// speed, or 0 for no limit.
	quota atomic.Int64
	// No content reaches a held device.
	hostHeld, guestHeld atomic.Bool

	mu      sync.Mutex
	wires   map[string]*wire // by link identifier
	sockets []*net.UDPConn
	closed  bool
	relays  sync.WaitGroup
}

// wire is the path of one link.
type wire struct {
	cut atomic.Bool
	// directions has two values for each relay. The mutex of the network guards the
	// slice.
	directions []*direction
}

// direction is one way through a relay.
type direction struct {
	held    *atomic.Bool // of the device at its end
	content atomic.Int64 // bytes of the packets with content
	next    time.Time    // when the last delayed one passes; owned by the goroutine of the direction
}

// contentPacket is a size that packets without content do not reach, such as
// acknowledgements and the checks that keep a connection alive.
const contentPacket = 600

// slowRate is the speed after the quota, in bytes per second. The packets wait and
// are not dropped, because SCTP recovers from many losses only after minutes.
const slowRate = 128 << 10

// limit makes the current links let only so many more bytes of content through at
// full speed in each direction, and the rest at slowRate. So a test has the time to
// hold a device in the middle of a transfer, however fast the computer is.
func (n *network) limit(quota int64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, w := range n.wires {
		for _, d := range w.directions {
			d.content.Store(0)
		}
	}
	n.quota.Store(quota)
}

// most returns the most bytes of content that a link which is not cut has
// carried in one direction, with their headers and repetitions.
func (n *network) most() int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	var most int64
	for _, w := range n.wires {
		if w.cut.Load() {
			continue
		}
		for _, d := range w.directions {
			most = max(most, d.content.Load())
		}
	}
	return most
}

// held returns the switch that holds a device.
func (n *network) held(device string) *atomic.Bool {
	if device == "host" {
		return &n.hostHeld
	}
	return &n.guestHeld
}

func (n *network) addDirection(w *wire, held *atomic.Bool) *direction {
	n.mu.Lock()
	defer n.mu.Unlock()
	d := &direction{held: held}
	w.directions = append(w.directions, d)
	return d
}

// cut makes the current links lose every packet from now on. Later links work,
// without a quota, and no device is held anymore.
func (n *network) cut() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, w := range n.wires {
		w.cut.Store(true)
	}
	n.quota.Store(0)
	n.hostHeld.Store(false)
	n.guestHeld.Store(false)
}

func (n *network) close() {
	n.mu.Lock()
	n.closed = true
	for _, s := range n.sockets {
		s.Close()
	}
	n.mu.Unlock()
	n.relays.Wait()
}

// relayed is the one address of this computer that the links use: the first IPv4
// address of a network, or 127.0.0.1 without one, when links have only that. It
// is not valid when the network has only IPv6: links then leave 127.0.0.1 out,
// and the relays carry IPv4.
var relayed = sync.OnceValue(func() netip.Addr {
	interfaces, _ := net.Interfaces()
	hasNetwork := false
	for _, i := range interfaces {
		if i.Flags&net.FlagRunning == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, addr := range addrs {
			prefix, err := netip.ParsePrefix(addr.String())
			if err != nil {
				continue
			}
			if prefix.Addr().Is4() {
				return prefix.Addr()
			}
			hasNetwork = hasNetwork || !prefix.Addr().IsLinkLocalUnicast()
		}
	}
	if hasNetwork {
		return netip.Addr{}
	}
	return netip.AddrFrom4([4]byte{127, 0, 0, 1})
})

// redirect changes a message from a client to the server. A candidate on the
// relayed address gets the port of a relay, and any other is dropped: the result
// is then nil. A hello sets device.
func (n *network) redirect(device *string, data []byte) []byte {
	m, err := signaling.Decode(data)
	if err != nil {
		n.t.Errorf("client sent %q: %v", data, err)
		return data
	}
	if hello, ok := m.(signaling.Hello); ok {
		*device = hello.DeviceID
	}
	signal, ok := m.(signaling.Signal)
	if !ok {
		return data
	}
	negotiation, err := rtc.Decode(signal.Data)
	if err != nil {
		n.t.Errorf("client sent %q: %v", data, err)
		return data
	}
	c, ok := negotiation.(rtc.Candidate)
	if !ok {
		if strings.Contains(string(data), "a=candidate") {
			n.t.Error("a description holds candidates, which bypass the relay")
		}
		return data
	}
	// candidate:<foundation> <component> <protocol> <priority> <address> <port> typ host
	fields := strings.Fields(c.Candidate.Candidate)
	if len(fields) < 8 || fields[2] != "udp" || fields[4] != relayed().String() {
		return nil
	}
	port, err := strconv.ParseUint(fields[5], 10, 16)
	if err != nil {
		n.t.Error(err)
		return nil
	}
	relay, err := n.relay(c.Link, *device, uint16(port))
	if err != nil {
		n.t.Error(err)
		return nil
	}
	fields[5] = strconv.Itoa(int(relay))
	c.Candidate.Candidate = strings.Join(fields, " ")
	if signal.Data, err = rtc.Encode(c); err == nil {
		data, err = signaling.Encode(signal)
	}
	if err != nil {
		n.t.Error(err)
		return nil
	}
	return data
}

// relay opens a port that stands for the port of a device.
func (n *network) relay(link, device string, port uint16) (uint16, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return 0, net.ErrClosed
	}
	if n.wires == nil {
		n.wires = map[string]*wire{}
	}
	if n.wires[link] == nil {
		n.wires[link] = &wire{}
	}
	w := n.wires[link]
	front, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(relayed(), 0)))
	if err != nil {
		return 0, err
	}
	n.keep(front)
	n.relays.Go(func() { n.forward(w, device, front, netip.AddrPortFrom(relayed(), port)) })
	return front.LocalAddr().(*net.UDPAddr).AddrPort().Port(), nil
}

func (n *network) keep(s *net.UDPConn) {
	_ = s.SetReadBuffer(4 << 20) // The system may allow less.
	n.sockets = append(n.sockets, s)
}

// forward passes on what arrives at front to target, the port of device, and the
// answers back. Each sender gets a socket of its own, as behind a NAT.
func (n *network) forward(w *wire, device string, front *net.UDPConn, target netip.AddrPort) {
	senders := map[netip.AddrPort]*net.UDPConn{}
	d := n.addDirection(w, n.held(device))
	buf := make([]byte, 64<<10)
	for {
		size, from, err := front.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		if from.Addr().Unmap() != relayed() {
			continue // pion also tries its sockets on other interfaces.
		}
		back := senders[from]
		if back == nil {
			if back = n.dial(target); back == nil {
				return
			}
			senders[from] = back
			n.relays.Go(func() { n.answer(w, device, front, from, back) })
		}
		n.carry(w, d, buf[:size], func(packet []byte) {
			_, _ = back.Write(packet) // It fails when the peer has closed its port.
		})
	}
}

// dial returns nil when the network is closed.
func (n *network) dial(target netip.AddrPort) *net.UDPConn {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil
	}
	s, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(target))
	if err != nil {
		n.t.Error(err)
		return nil
	}
	n.keep(s)
	return s
}

func (n *network) answer(w *wire, device string, front *net.UDPConn, to netip.AddrPort, back *net.UDPConn) {
	other := "host"
	if device == "host" {
		other = "guest"
	}
	d := n.addDirection(w, n.held(other))
	buf := make([]byte, 64<<10)
	for {
		size, err := back.Read(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err == nil {
			n.carry(w, d, buf[:size], func(packet []byte) { _, _ = front.WriteToUDPAddrPort(packet, to) })
		}
	}
}

// carry sends a packet on, now or later, unless the wire is cut or the device is
// held by then.
func (n *network) carry(w *wire, d *direction, packet []byte, send func([]byte)) {
	if w.cut.Load() {
		return
	}
	if len(packet) < contentPacket {
		send(packet)
		return
	}
	if d.held.Load() {
		return
	}
	carried := d.content.Add(int64(len(packet)))
	if quota := n.quota.Load(); quota == 0 || carried <= quota {
		send(packet)
		return
	}
	now := time.Now()
	if d.next.Before(now) {
		d.next = now
	}
	d.next = d.next.Add(time.Duration(len(packet)) * time.Second / slowRate)
	packet = bytes.Clone(packet)
	time.AfterFunc(d.next.Sub(now), func() {
		if !w.cut.Load() && !d.held.Load() {
			send(packet)
		}
	})
}

// linkStates returns the states of the links from the given event on. The caller
// holds mu.
func (p *peer) linkStates(from int) []string {
	var states []string
	for _, l := range p.links[from:] {
		states = append(states, l.State)
	}
	return states
}

// connected reports whether the last of the events from the given one on is a
// link to a peer of this kind. The caller holds mu.
func (p *peer) connected(from int, kind string) bool {
	if len(p.links) <= from {
		return false
	}
	last := p.links[len(p.links)-1]
	return last.State == rtc.LinkConnected && last.Peer == kind
}
