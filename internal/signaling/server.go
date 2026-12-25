package signaling

import (
	"context"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	// writeTimeout bounds the sending of one message, on both sides.
	writeTimeout = 10 * time.Second
	// sweepInterval is how often the server sweeps its hub.
	sweepInterval = time.Minute
)

// ServerOptions configures a Server.
type ServerOptions struct {
	// ClientIPHeader names the request header that carries the client address.
	// The socket address is used when it is empty, and for a request whose
	// header holds no IP address.
	ClientIPHeader string
	// AllowedOrigins lists the origins, such as "https://drop.example", that
	// may connect besides the origin of the server itself.
	AllowedOrigins []string
}

// Server connects WebSocket clients to a Hub. It is the http.Handler of the
// signaling endpoint; Run must run beside it.
type Server struct {
	hub  *Hub
	opts ServerOptions

	// Tests shorten these before the first request.
	helloTimeout  time.Duration
	idleTimeout   time.Duration
	writeTimeout  time.Duration
	sweepInterval time.Duration

	ctx  context.Context // ends every connection when Run returns
	stop context.CancelFunc
	mu   sync.Mutex // orders stop and open.Add
	open sync.WaitGroup
}

// NewServer returns a Server for a hub.
func NewServer(hub *Hub, opts ServerOptions) *Server {
	ctx, stop := context.WithCancel(context.Background())
	return &Server{
		hub:           hub,
		opts:          opts,
		helloTimeout:  HelloTimeout,
		idleTimeout:   IdleTimeout,
		writeTimeout:  writeTimeout,
		sweepInterval: sweepInterval,
		ctx:           ctx,
		stop:          stop,
	}
}

// Run sweeps the hub periodically until ctx ends. It then closes every
// connection, waits until all of them have ended, and returns. The server
// refuses connections from then on.
func (s *Server) Run(ctx context.Context) {
	sweep := time.NewTicker(s.sweepInterval)
	defer sweep.Stop()
	for {
		select {
		case now := <-sweep.C:
			s.hub.Sweep(now)
		case <-ctx.Done():
			s.mu.Lock()
			s.stop()
			s.mu.Unlock()
			s.open.Wait()
			return
		}
	}
}

// ServeHTTP upgrades the request to a WebSocket connection and serves it until
// it ends.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.begin() {
		http.Error(w, "server is shutting down", http.StatusServiceUnavailable)
		return
	}
	defer s.open.Done()

	if !s.originAllowed(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	conn, ok := s.hub.Connect(s.clientAddr(r))
	if !ok {
		http.Error(w, "too many connections", http.StatusTooManyRequests)
		return
	}
	// The library's own origin check is off: originAllowed replaces it.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		// Accept has answered the request.
		s.hub.Disconnect(conn, time.Now())
		return
	}
	ws.SetReadLimit(MaxMessageSize)

	written := make(chan struct{})
	go func() {
		defer close(written)
		s.writeLoop(ws, conn)
	}()
	s.readLoop(ws, conn)
	s.hub.Disconnect(conn, time.Now()) // also ends writeLoop
	ws.CloseNow()
	<-written
}

// begin counts a request that Run has to wait for. It returns false once the
// server is stopped.
func (s *Server) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return false
	}
	s.open.Add(1)
	return true
}

// originAllowed applies the origin rule: native clients send no Origin header,
// browsers must come from this host or from a configured origin.
func (s *Server) originAllowed(r *http.Request) bool {
	if len(r.Header.Values("Origin")) == 0 {
		return true
	}
	origin := r.Header.Get("Origin")
	if u, err := url.Parse(origin); err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host) {
		return true
	}
	return slices.ContainsFunc(s.opts.AllowedOrigins, func(allowed string) bool {
		return strings.EqualFold(allowed, origin)
	})
}

func (s *Server) clientAddr(r *http.Request) netip.Addr {
	if s.opts.ClientIPHeader != "" {
		if addr, err := netip.ParseAddr(r.Header.Get(s.opts.ClientIPHeader)); err == nil {
			return addr
		}
	}
	// net/http always sets RemoteAddr to an address and port.
	socket, _ := netip.ParseAddrPort(r.RemoteAddr)
	return socket.Addr()
}

// readLoop passes received messages to the hub until the connection ends or
// stays silent for too long.
func (s *Server) readLoop(ws *websocket.Conn, conn *Conn) {
	timeout := s.helloTimeout
	for {
		// The library closes the connection when the context ends.
		ctx, cancel := context.WithTimeout(s.ctx, timeout)
		_, data, err := ws.Read(ctx)
		cancel()
		if err != nil {
			return
		}
		m, err := Decode(data)
		if err != nil {
			m = nil
		}
		s.hub.Handle(conn, m, time.Now())
		timeout = s.idleTimeout
	}
}

// writeLoop sends the outgoing messages of conn. It closes the socket when the
// hub ends the connection or a message cannot be sent. There is no closing
// handshake: the library waits for the peer's part of it without a time limit
// when the peer stops in the middle of a frame.
func (s *Server) writeLoop(ws *websocket.Conn, conn *Conn) {
	defer ws.CloseNow()
	for data := range conn.Outgoing() {
		ctx, cancel := context.WithTimeout(s.ctx, s.writeTimeout)
		err := ws.Write(ctx, websocket.MessageText, data)
		cancel()
		if err != nil {
			return
		}
	}
}
