// Command server is the Drop server: the web app at /, the client programs below
// /downloads/, signaling at /ws and a health check at /health.
package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"drop/internal/build"
	"drop/internal/downloads"
	"drop/internal/signaling"
	"drop/internal/web"
)

const (
	// shutdownTimeout leaves a margin to the 5 seconds the server may take to
	// exit.
	shutdownTimeout = 3 * time.Second
	// headerTimeout bounds how long a client may take to send its request.
	headerTimeout = 10 * time.Second
	// idleTimeout closes an HTTP connection without a request. It does not
	// apply to WebSocket connections.
	idleTimeout = 60 * time.Second
	// analyticsID is the Google Analytics property that also counted v1.
	analyticsID = "G-C1DYCGPZPX"
)

var shutdownSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals...)
	defer stop()
	if err := run(ctx, os.Getenv, listen, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "server:", err)
		os.Exit(1)
	}
}

// run serves until ctx ends, then closes all connections and returns nil. It
// calls listen with the configured port.
func run(ctx context.Context, getenv func(string) string, listen func(port string) (net.Listener, error), logTo io.Writer) error {
	cfg := readConfig(getenv)
	ln, err := listen(cfg.port)
	if err != nil {
		return err
	}
	logger := log.New(logTo, "", log.LstdFlags)
	addressSource := "the socket"
	if cfg.signaling.ClientIPHeader != "" {
		addressSource = "header " + cfg.signaling.ClientIPHeader
	}
	logger.Printf("listening on %s, client addresses from %s", ln.Addr(), addressSource)

	hub := signaling.NewHub(signaling.HubConfig{
		Version:       build.Version,
		ClientVersion: build.ClientVersion,
		ICEServers:    cfg.iceServers,
	})
	signalingServer := signaling.NewServer(hub, cfg.signaling)
	webServer := &http.Server{
		Handler: site(routes(signalingServer), downloads.New(nil)),
		// Otherwise net/http answers "OPTIONS *" itself, without the headers.
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            headerTimeout,
		IdleTimeout:                  idleTimeout,
		ErrorLog:                     logger,
	}

	ctx, stop := context.WithCancel(ctx)
	defer stop()
	signalingDone := make(chan struct{})
	go func() {
		defer close(signalingDone)
		signalingServer.Run(ctx)
	}()
	served := make(chan error, 1)
	go func() { served <- webServer.Serve(ln) }()

	select {
	case err = <-served:
		stop()
	case <-ctx.Done():
	}
	deadline, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	// Shutdown does not know the WebSocket connections: Run closes those.
	if webServer.Shutdown(deadline) != nil {
		webServer.Close()
	}
	select {
	case <-signalingDone:
	case <-deadline.Done():
	}
	return err
}

// listen accepts IPv6 and IPv4 connections on a port, or only IPv4 ones when
// the system has no IPv6.
func listen(port string) (net.Listener, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort("::", port))
	if errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL) {
		return net.Listen("tcp", net.JoinHostPort("0.0.0.0", port))
	}
	return ln, err
}

// site puts the web app and the client programs beside the routes of api, and
// the security headers on every answer.
func site(api http.Handler, clients *downloads.Handler) http.Handler {
	cfg := web.Config{
		Downloads:     clients.Available(),
		ServiceWorker: true,
		Manifest:      true,
	}
	// Only deployed builds count visits.
	if build.Version != "dev" {
		cfg.AnalyticsID = analyticsID
	}
	mux := http.NewServeMux()
	mux.Handle("/ws", api)
	mux.Handle("/health", api)
	mux.Handle(downloads.Prefix, clients)
	mux.Handle("/", web.New(cfg))
	return web.Headers(cfg, mux)
}

func routes(signalingServer http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /ws", signalingServer)
	// The mux answers other methods with 405 and the Allow header.
	mux.HandleFunc("GET /health", health)
	return mux
}

func health(w http.ResponseWriter, _ *http.Request) {
	body, err := json.Marshal(struct {
		OK  bool   `json:"ok"`
		SHA string `json:"sha"`
	}{true, build.Version})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	header := w.Header()
	header.Set("Content-Type", "application/json")
	header.Set("Cache-Control", "no-store")
	w.Write(body)
}
