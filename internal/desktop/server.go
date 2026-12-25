package desktop

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// headerTimeout bounds how long a client may take to send its request.
	headerTimeout = 10 * time.Second
	// idleTimeout closes a connection without a request. It does not apply to
	// WebSocket connections.
	idleTimeout = 60 * time.Second
	// The table of connections can change while it is read, so a missing row is
	// looked for ownerTries times.
	ownerTries = 3
	ownerPause = 30 * time.Millisecond
	// refusedTimeout bounds how long a refused client may still send its body.
	refusedTimeout = time.Second
	// maxLoggedRefusals keeps a refused client from filling the disk.
	maxLoggedRefusals = 100
)

// errNoOwner says that the system lists no owner for a connection.
var errNoOwner = errors.New("no owner found")

// ownerKey is the context key of the result of Server.checkOwner, a
// func() error.
type ownerKey struct{}

// Server is the local web server of the desktop app. It listens on 127.0.0.1
// only, and every request passes its checks before a handler sees it.
type Server struct {
	handler    http.Handler
	cookieless *http.ServeMux // the addresses of HandleWithoutCookie
	log        *slog.Logger

	listener net.Listener
	http     *http.Server
	stop     context.CancelFunc // ends the context of every request

	host   string // 127.0.0.1:<port>
	port   int
	secret string // value of the cookie
	policy string // Content-Security-Policy

	refusals atomic.Int64 // that the log was asked to hold

	appUser string
	// connUser is connectionUser. Tests replace it before Serve.
	connUser func(client, server netip.AddrPort) (string, error)
}

// NewServer draws the secret of this run and listens on a free port of
// 127.0.0.1. The server answers once Serve runs, with handler for every request
// that passes the checks.
func NewServer(handler http.Handler, log *slog.Logger) (*Server, error) {
	user, err := currentUser()
	if err != nil {
		return nil, fmt.Errorf("desktop: user of the app: %w", err)
	}
	// Not localhost: another user could listen on [::1] with the same port.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("desktop: local server: %w", err)
	}
	secret := make([]byte, 32)
	rand.Read(secret)
	host := listener.Addr().String()
	ctx, stop := context.WithCancel(context.Background())
	s := &Server{
		handler:    handler,
		cookieless: http.NewServeMux(),
		log:        log,
		listener:   listener,
		stop:       stop,
		host:       host,
		port:       listener.Addr().(*net.TCPAddr).Port,
		secret:     hex.EncodeToString(secret),
		policy: "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; " +
			"connect-src 'self' ws://" + host + "; base-uri 'none'; form-action 'self'; frame-ancestors 'none'",
		appUser:  user,
		connUser: connectionUser,
	}
	s.http = &http.Server{
		Handler: http.HandlerFunc(s.serveHTTP),
		// Otherwise net/http answers "OPTIONS *" itself, without the checks.
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            headerTimeout,
		IdleTimeout:                  idleTimeout,
		ErrorLog:                     slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		BaseContext:                  func(net.Listener) context.Context { return ctx },
		ConnContext:                  s.connContext,
	}
	return s, nil
}

// Origin returns the origin of the server, http://127.0.0.1:<port>.
func (s *Server) Origin() string { return "http://" + s.host }

// Cookie returns the cookie that a request needs. Its value is the secret of
// this run and must not get into an address, an argument, a page or a log.
func (s *Server) Cookie() *http.Cookie {
	return &http.Cookie{
		Name:     "drop_" + strconv.Itoa(s.port),
		Value:    s.secret,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	}
}

// HandleWithoutCookie serves the addresses of a http.ServeMux pattern with
// handler, also for a request without the cookie. Every other check applies.
// The handler must do its own check, such as that of a ticket.
func (s *Server) HandleWithoutCookie(pattern string, handler http.Handler) {
	s.cookieless.Handle(pattern, handler)
}

// Serve answers requests until Shutdown is called, and then returns nil.
func (s *Server) Serve() error {
	if err := s.http.Serve(s.listener); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("desktop: local server: %w", err)
	}
	return nil
}

// Shutdown stops listening and ends the context of every request, which a
// handler of a WebSocket must obey. It waits for the other requests until ctx
// ends, and then closes their connections.
func (s *Server) Shutdown(ctx context.Context) {
	s.stop()
	if s.http.Shutdown(ctx) != nil {
		s.http.Close()
	}
	s.listener.Close() // the HTTP server closes it only when Serve has run
}

// serveHTTP sets the headers of every answer, makes the checks of every request
// and passes the request on. The order of the checks is that of the design.
//
// A request that net/http cannot read (400, 431, 501, 505) and one with an
// unknown Expect (417) never get here: net/http answers them itself, without
// these headers, with a fixed text, and closes the connection.
func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", s.policy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "no-store") // the handler replaces it for versioned files

	owner, ok := r.Context().Value(ownerKey{}).(func() error)
	if !ok {
		owner = func() error { return errNoOwner }
	}
	if err := owner(); err != nil {
		s.refuse(w, r, http.StatusForbidden, slog.LevelWarn, err.Error())
		return
	}
	// A request line with a whole address has a host of its own, for which
	// net/http drops the Host header.
	if r.Host != s.host || r.URL.Host != "" {
		s.refuse(w, r, http.StatusForbidden, slog.LevelDebug, "host")
		return
	}
	if !slices.Contains([]string{http.MethodGet, http.MethodHead, http.MethodPost}, r.Method) {
		h.Set("Allow", "GET, HEAD, POST")
		s.refuse(w, r, http.StatusMethodNotAllowed, slog.LevelDebug, "method")
		return
	}
	if !s.fromOwnPage(r) {
		s.refuse(w, r, http.StatusForbidden, slog.LevelDebug, "origin")
		return
	}
	if _, pattern := s.cookieless.Handler(r); pattern != "" {
		s.cookieless.ServeHTTP(w, r)
		return
	}
	if !s.hasCookie(r) {
		s.refuse(w, r, http.StatusUnauthorized, slog.LevelDebug, "cookie")
		return
	}
	s.handler.ServeHTTP(w, r)
}

// refuse answers with a status and nothing else, and ends the connection, so
// that a connection has at most one refusal.
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, status int, level slog.Level, reason string) {
	s.logRefusal(r.Context(), level, reason)
	w.Header().Set("Connection", "close")
	// net/http reads the rest of the body before it closes, without a limit of
	// its own. An error means that the connection is gone.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(refusedTimeout))
	http.Error(w, http.StatusText(status), status)
}

// logRefusal logs the first refusals of a run. Those of a level that is not
// logged do not count.
func (s *Server) logRefusal(ctx context.Context, level slog.Level, reason string) {
	if !s.log.Enabled(ctx, level) {
		return
	}
	switch n := s.refusals.Add(1); {
	case n <= maxLoggedRefusals:
		s.log.Log(ctx, level, "request refused", "reason", reason)
	case n == maxLoggedRefusals+1:
		s.log.Log(ctx, level, "further refusals are not logged")
	}
}

// fromOwnPage checks Origin and Sec-Fetch-Site. A cookie knows no port, so the
// browser also adds ours to the requests of pages on other local ports.
func (s *Server) fromOwnPage(r *http.Request) bool {
	for _, site := range r.Header.Values("Sec-Fetch-Site") {
		// "none" is a load that the user or the app started, not a page.
		if site != "same-origin" && site != "none" {
			return false
		}
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		upgrade := len(r.Header.Values("Upgrade")) > 0
		return !upgrade && (r.Method == http.MethodGet || r.Method == http.MethodHead)
	}
	return len(origins) == 1 && origins[0] == s.Origin()
}

// hasCookie reports whether the request has exactly one cookie of this server,
// with the secret of this run.
func (s *Server) hasCookie(r *http.Request) bool {
	cookies := r.CookiesNamed(s.Cookie().Name)
	// The time depends on the length only, and that is no secret.
	return len(cookies) == 1 && subtle.ConstantTimeCompare([]byte(cookies[0].Value), []byte(s.secret)) == 1
}

// connContext attaches the result of checkOwner to a new connection. The lookup
// starts at once, because the port or the process of a client that is gone can
// get another owner, and beside the accept loop, because it can take a moment.
func (s *Server) connContext(ctx context.Context, c net.Conn) context.Context {
	owner := sync.OnceValue(func() error { return s.checkOwner(c) })
	go owner()
	return context.WithValue(ctx, ownerKey{}, owner)
}

// checkOwner returns nil when the program at the other end of c belongs to the
// user of the app.
func (s *Server) checkOwner(c net.Conn) error {
	client, clientErr := netip.ParseAddrPort(c.RemoteAddr().String())
	server, serverErr := netip.ParseAddrPort(c.LocalAddr().String())
	if err := errors.Join(clientErr, serverErr); err != nil {
		return err
	}
	user, err := s.connUser(client, server)
	for try := 1; try < ownerTries && errors.Is(err, errNoOwner); try++ {
		time.Sleep(ownerPause)
		user, err = s.connUser(client, server)
	}
	if err != nil {
		return err
	}
	if user != s.appUser {
		return fmt.Errorf("it belongs to user %s", user)
	}
	return nil
}
