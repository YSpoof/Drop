package enginetest_test

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"drop/internal/signaling"
	"drop/internal/web/enginetest"
)

// serveSignaling mounts the real signaling server at /ws.
func serveSignaling(t *testing.T, server *enginetest.Server, servers ...signaling.ICEServer) {
	t.Helper()
	hub := signaling.NewHub(signaling.HubConfig{Version: "server-1", ClientVersion: 7, ICEServers: servers})
	handler := signaling.NewServer(hub, signaling.ServerOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	server.Handle("/ws", handler)
}

// serveAddress mounts stand-ins for the public address service below /address/.
func serveAddress(server *enginetest.Server) {
	answer := func(text string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(text)) }
	}
	server.Handle("/address/answers", answer("203.0.113.7\n"))
	server.Handle("/address/page", answer(strings.Repeat("<p>Please sign in</p>", 4096)))
	server.Handle("/address/refuses", http.NotFoundHandler())
	server.Handle("/address/resets", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	server.Handle("/address/silent", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	server.Handle("/address/stalls", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("203."))
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
}

// serveFalseServers mounts servers that misbehave below /signaling/.
func serveFalseServers(t *testing.T, server *enginetest.Server) {
	// Each takes the hello and the function that sends a message. The
	// connection ends when it returns.
	mount := func(name string, serve func(r *http.Request, ws *websocket.Conn, hello []byte, send func(string))) {
		server.Handle("/signaling/"+name, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Errorf("accept %s: %v", name, err)
				return
			}
			defer ws.CloseNow()
			_, hello, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			serve(r, ws, hello, func(text string) {
				_ = ws.Write(r.Context(), websocket.MessageText, []byte(text))
			})
		}))
	}
	welcome := func(version string) string {
		data, err := signaling.Encode(signaling.Welcome{Version: version})
		if err != nil {
			t.Error(err)
		}
		return string(data)
	}
	untilClosed := func(r *http.Request, ws *websocket.Conn) {
		for {
			if _, _, err := ws.Read(r.Context()); err != nil {
				return
			}
		}
	}

	mount("echo", func(r *http.Request, ws *websocket.Conn, hello []byte, send func(string)) {
		send(welcome(string(hello)))
		untilClosed(r, ws)
	})
	mount("newer", func(r *http.Request, ws *websocket.Conn, _ []byte, send func(string)) {
		send(`{"type":"unsupported","v":3}`)
	})
	mount("drops", func(_ *http.Request, _ *websocket.Conn, _ []byte, send func(string)) {
		send(welcome("drops"))
	})
	mount("odd", func(r *http.Request, ws *websocket.Conn, _ []byte, send func(string)) {
		send(`{"type":"peerLeft","reason":"left"}`)
		send(welcome("odd"))
		send(welcome("second"))
		send(`{"type":"somethingNew"}`)
		send(`not json`)
		_ = ws.Write(r.Context(), websocket.MessageBinary, []byte(`{"type":"replaced"}`))
		send(`{"type":"pong"}`)
		send(`{"type":"peerLeft","reason":"left"}`)
		untilClosed(r, ws)
	})
	mount("silent", func(r *http.Request, ws *websocket.Conn, _ []byte, _ func(string)) {
		untilClosed(r, ws)
	})
	mount("deaf", func(r *http.Request, ws *websocket.Conn, _ []byte, send func(string)) {
		send(welcome("deaf"))
		if r.URL.Query().Get("pongs") == "1" {
			if _, _, err := ws.Read(r.Context()); err != nil {
				return
			}
			send(`{"type":"pong"}`)
		}
		untilClosed(r, ws)
	})
	// It accepts the TCP connection and nothing more.
	server.Handle("/signaling/hangs", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
}

func TestSignaling(t *testing.T) {
	server := enginetest.NewServer(t)
	serveSignaling(t, server,
		signaling.ICEServer{URLs: []string{"stun:stun.example:3478"}},
		signaling.ICEServer{URLs: []string{"turn:turn.example"}, Username: "u", Credential: "c"})
	serveAddress(server)
	serveFalseServers(t, server)

	b := enginetest.NewProfile(t).Start(t)
	p := b.Open(t, server.UnitURL("signaling_test.js"))
	p.Timeout = 3 * time.Minute
	for _, result := range p.Results(t) {
		t.Run(result.Name, func(t *testing.T) {
			if !result.Passed {
				t.Error(result.Error)
			}
		})
	}
	// The tests make these requests fail.
	expected := regexp.MustCompile(`/address/(refuses|resets|silent|stalls)|/signaling/(missing|hangs|silent)`)
	for _, problem := range b.Problems() {
		if !expected.MatchString(problem) {
			t.Error(problem)
		}
	}
}
