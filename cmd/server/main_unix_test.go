//go:build unix

package main

import (
	"bytes"
	"context"
	"drop/internal/build"
	"drop/internal/signaling"
	"net"
	"os"
	"os/signal"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Covers "Shutdown" of the requirement "Listening address and shutdown", and
// "Configured servers" of the signaling specification. One client has finished
// the handshake; the other has only opened a TCP connection.
func TestRunShutsDownWithClients(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// Wired as in main: the test process sends itself the signal below.
	ctx, stop := signal.NotifyContext(t.Context(), shutdownSignals...)
	defer stop()
	var logged bytes.Buffer // read only after run has returned
	var port string
	exited := make(chan error, 1)
	go func() {
		exited <- run(ctx, env(map[string]string{
			"DROP_CLIENT_IP_HEADER": "CF-Connecting-IP",
			"DROP_STUN_URLS":        "stun:a.example:3478,stun:b.example:3478",
		}), func(p string) (net.Listener, error) {
			port = p
			return ln, nil
		}, &logged)
	}()

	dialCtx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	client, welcome, err := signaling.Dial(dialCtx, "ws://"+ln.Addr().String()+"/ws", signaling.Hello{
		Kind: signaling.KindCLI, Version: "dev", DeviceID: "device-1", Name: "Laptop",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	want := signaling.Welcome{
		Version:       build.Version,
		ClientVersion: build.ClientVersion,
		ICEServers:    []signaling.ICEServer{{URLs: []string{"stun:a.example:3478", "stun:b.example:3478"}}},
	}
	if !reflect.DeepEqual(welcome, want) {
		t.Errorf("welcome = %+v, want %+v", welcome, want)
	}
	silent, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()

	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not return within 5 seconds")
	}
	if _, err := client.Receive(dialCtx); err == nil || dialCtx.Err() != nil {
		t.Errorf("client connection still open after shutdown: %v", err)
	}
	if port != defaultPort {
		t.Errorf("run listened on port %q, want %q", port, defaultPort)
	}
	if log := logged.String(); strings.Count(log, "\n") != 1 ||
		!strings.Contains(log, ln.Addr().String()) || !strings.Contains(log, "CF-Connecting-IP") {
		t.Errorf("log = %q, want one line with the address and the header", log)
	}
}
