package pagetest

import (
	"context"
	"encoding/json/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"drop/internal/build"
	"drop/internal/downloads"
	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/web"
)

// liveSite is the web app with its signaling server, put together as in
// cmd/server. After slow, UDP relays carry the links between the clients, which
// can be slow or lose everything.
type liveSite struct {
	t      *testing.T
	url    string
	server *signaling.Server

	relays atomic.Bool
	rate   atomic.Int64 // bytes of content per second and direction, 0 without a limit
	isDown atomic.Bool

	ctx      context.Context
	mu       sync.Mutex
	pages    http.Handler // the web app, which a test can deploy again
	requests []string     // the paths that reached the server
	sockets  []*net.UDPConn
	closed   bool
	running  sync.WaitGroup
}

func newLiveSite(t *testing.T) *liveSite {
	t.Helper()
	return newLiveSiteOf(t, web.Config{ServiceWorker: true, Manifest: true})
}

func newLiveSiteOf(t *testing.T, cfg web.Config) *liveSite {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	s := &liveSite{t: t, ctx: ctx, server: signaling.NewServer(signaling.NewHub(signaling.HubConfig{
		Version: build.Version, ClientVersion: build.ClientVersion,
		// It answers nobody, so the test needs no internet: only a privileged
		// process can listen on the port, and none does. Firefox refuses many low
		// ports, such as that of discard.
		ICEServers: []signaling.ICEServer{{URLs: []string{"stun:127.0.0.1:2"}}},
	}), signaling.ServerOptions{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.server.Run(ctx)
	}()

	cfg.Downloads = downloads.New(nil).Available()
	s.pages = web.New(cfg)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws", func(w http.ResponseWriter, r *http.Request) {
		if s.relays.Load() {
			s.proxy(w, r)
			return
		}
		s.server.ServeHTTP(w, r)
	})
	mux.Handle("GET /behindProxy", s.server)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, r.URL.Path)
		pages := s.pages
		s.mu.Unlock()
		pages.ServeHTTP(w, r)
	})
	served := httptest.NewServer(web.Headers(cfg, mux))
	s.url = served.URL
	t.Cleanup(func() {
		s.mu.Lock()
		s.closed = true
		for _, socket := range s.sockets {
			socket.Close()
		}
		s.mu.Unlock()
		stop()
		<-done
		s.running.Wait()
		served.CloseClientConnections() // Chrome keeps some open
		served.Close()
	})
	return s
}

// deployNext serves the next build of the web app from now on.
func (s *liveSite) deployNext() {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pages = nextBuild(s.t, s.pages)
}

// asked returns how many requests below a path reached the server.
func (s *liveSite) asked(prefix string) (count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, path := range s.requests {
		if strings.HasPrefix(path, prefix) {
			count++
		}
	}
	return count
}

// slow lets the links of the clients that connect from now on carry so many
// bytes per second, so that a test can act in the middle of a transfer.
func (s *liveSite) slow(bytesPerSecond int64) {
	s.relays.Store(true)
	s.rate.Store(bytesPerSecond)
}

// fast ends the limit of slow, also for open links.
func (s *liveSite) fast() { s.rate.Store(0) }

// cut loses every packet between the clients until mend, without a word to
// either side.
func (s *liveSite) cut()  { s.isDown.Store(true) }
func (s *liveSite) mend() { s.isDown.Store(false) }

// begin counts a goroutine or request that the end of the test waits for.
func (s *liveSite) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.running.Add(1)
	}
	return !s.closed
}

// proxy passes on the signaling messages of one client, and leads its
// candidates through relays.
func (s *liveSite) proxy(w http.ResponseWriter, r *http.Request) {
	if !s.begin() {
		return
	}
	defer s.running.Done()
	server, _, err := websocket.Dial(s.ctx, "ws"+strings.TrimPrefix(s.url, "http")+"/behindProxy", nil)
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
	pass := func(from, to *websocket.Conn, change func([]byte) []byte) {
		from.SetReadLimit(signaling.MaxMessageSize)
		for {
			_, data, err := from.Read(s.ctx)
			if err != nil {
				to.CloseNow()
				return
			}
			if data = change(data); data != nil {
				_ = to.Write(s.ctx, websocket.MessageText, data) // The next read reports the end.
			}
		}
	}
	var back sync.WaitGroup
	back.Go(func() { pass(server, client, func(data []byte) []byte { return data }) })
	pass(client, server, s.redirect)
	back.Wait()
}

// redirect returns a message of a client with a relay in place of its address,
// or nil for a candidate that has none: only UDP over IPv4 is needed.
func (s *liveSite) redirect(data []byte) []byte {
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
		port, err := s.relay(target)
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
		s.t.Error(err)
		return nil
	}
	return data
}

// relay opens a port that stands for that of a client, on the same address.
func (s *liveSite) relay(target netip.AddrPort) (port int, err error) {
	front, err := s.listen(func() (*net.UDPConn, error) {
		return net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(target.Addr(), 0)))
	})
	if err != nil {
		return 0, err
	}
	if s.begin() {
		go s.forward(front, target)
	}
	return front.LocalAddr().(*net.UDPAddr).Port, nil
}

func (s *liveSite) listen(open func() (*net.UDPConn, error)) (*net.UDPConn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, net.ErrClosed
	}
	socket, err := open()
	if err == nil {
		s.sockets = append(s.sockets, socket)
	}
	return socket, err
}

// forward passes on what arrives at front to target, and the answers back. Each
// sender gets a socket of its own, as behind a NAT.
func (s *liveSite) forward(front *net.UDPConn, target netip.AddrPort) {
	defer s.running.Done()
	senders := map[netip.AddrPort]*net.UDPConn{}
	var free time.Time
	buf := make([]byte, 64<<10)
	for {
		size, from, err := front.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		back := senders[from]
		if back == nil {
			back, err = s.listen(func() (*net.UDPConn, error) {
				return net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(target))
			})
			if err != nil {
				continue
			}
			senders[from] = back
			if s.begin() {
				go s.answer(front, from, back)
			}
		}
		if s.carry(size, &free) {
			_, _ = back.Write(buf[:size]) // It fails when the client has closed its port.
		}
	}
}

func (s *liveSite) answer(front *net.UDPConn, to netip.AddrPort, back *net.UDPConn) {
	defer s.running.Done()
	var free time.Time
	buf := make([]byte, 64<<10)
	for s.ctx.Err() == nil {
		size, err := back.Read(buf)
		if err == nil && s.carry(size, &free) {
			_, _ = front.WriteToUDPAddrPort(buf[:size], to)
		}
	}
}

// carry waits as long as the line needs for a packet, and says whether it
// arrives. free is when the line is free again. Packets without content, such as
// acknowledgements, are smaller than 600 bytes and take no time.
func (s *liveSite) carry(size int, free *time.Time) bool {
	if rate := s.rate.Load(); rate > 0 && size >= 600 {
		if now := time.Now(); free.Before(now) {
			*free = now
		}
		*free = free.Add(time.Duration(size) * time.Second / time.Duration(rate))
		time.Sleep(time.Until(*free))
	}
	return !s.isDown.Load()
}

// jsonOf returns a value as a JavaScript literal.
func jsonOf(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
