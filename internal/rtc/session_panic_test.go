package rtc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"drop/internal/signaling"
)

// catchPanics makes the next session of c report its panics to the returned
// channel.
func (c *testClient) catchPanics(change func(*Config)) <-chan any {
	panics := make(chan any, 10)
	c.change = func(cfg *Config) {
		cfg.OnPanic = func(value any) { panics <- value }
		if change != nil {
			change(cfg)
		}
	}
	return panics
}

// expectPanic waits for the end of the session, which has reported one panic.
func (c *testClient) expectPanic(panics <-chan any, want string) {
	c.t.Helper()
	select {
	case got := <-panics:
		if text, _ := got.(string); text != want {
			if err, ok := got.(error); !ok || !strings.Contains(err.Error(), want) {
				c.t.Errorf("reported %v, want %s", got, want)
			}
		}
	case <-time.After(testTimeout / 2):
		c.t.Fatal("no panic was reported")
	}
	c.skipTo(SessionEnded{Outcome: OutcomeEnded})
	c.waitDone()
	c.session.End()
	c.expectNothing()
	if len(panics) > 0 {
		c.t.Errorf("reported %v too", <-panics)
	}
}

func TestSessionPanicOfTheLoop(t *testing.T) {
	srv := startServer(t)
	host, guest := srv.client("host"), srv.client("guest")
	panics := host.catchPanics(func(cfg *Config) {
		report := cfg.OnPanic
		cfg.OnPanic = func(value any) {
			host.session.End() // allowed, and without effect
			report(value)
		}
	})
	guest.join(host.host())
	host.skipTo(guest.connected("new"))
	host.session.post(func() { panic("loop") })
	host.expectPanic(panics, "loop")
	guest.skipTo(SessionEnded{Outcome: OutcomeEnded})
	waitSent[signaling.Leave](t, srv, "host", 1)
	waitSent[signaling.Unhost](t, srv, "host", 1)
}

// A panic during the goodbye is reported too, and the session still releases its
// link and its connection to the server and gives its last event.
func TestSessionPanicOfTheGoodbye(t *testing.T) {
	srv := startServer(t)
	host, guest := srv.client("host"), srv.client("guest")
	panics := host.catchPanics(func(cfg *Config) {
		withTimeout := cfg.clock.withTimeout
		cfg.clock.withTimeout = func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
			if d == byeLimit {
				panic("goodbye")
			}
			return withTimeout(ctx, d)
		}
	})
	guest.join(host.host())
	host.skipTo(guest.connected("new"))
	var a *attempt
	var c *serverConn
	host.do(func(s *Session) { a, c = s.link, s.server })
	host.session.End()
	host.expectPanic(panics, "goodbye")
	for what, ended := range map[string]<-chan struct{}{"link": a.gone, "connection to the server": c.ctx.Done()} {
		select {
		case <-ended:
		default:
			t.Errorf("the %s outlives the session", what)
		}
	}
}

func TestSessionPanicOfALink(t *testing.T) {
	srv := startServer(t)
	host, guest := srv.client("host"), srv.client("guest")
	panics := guest.catchPanics(nil)
	guest.onNewLink = func() { panic("link") }
	guest.join(host.host())
	guest.expectPanic(panics, "link")
}

func TestSessionPanicInHello(t *testing.T) {
	host := startServer(t).client("host")
	panics := host.catchPanics(nil)
	host.onHello = func(context.Context) { panic("hello") }
	host.run(Kept{Role: signaling.RoleHost})
	host.expectPanic(panics, "hello")
}

func TestSessionPanicOfTheReader(t *testing.T) {
	host := startServer(t).client("host")
	panics := host.catchPanics(func(cfg *Config) {
		cfg.onReceive = func(signaling.Message) { panic("reader") }
	})
	host.run(Kept{Role: signaling.RoleHost})
	host.expectPanic(panics, "reader")
}

func TestSessionPanicOfTheWriter(t *testing.T) {
	host := startServer(t).client("host")
	panics := host.catchPanics(func(cfg *Config) {
		withTimeout := cfg.clock.withTimeout
		cfg.clock.withTimeout = func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
			// dialLimit is as long, so the limit does not tell the writer.
			if strings.Contains(string(debug.Stack()), ".(*Session).write(") {
				panic("writer")
			}
			return withTimeout(ctx, d)
		}
	})
	host.run(Kept{Role: signaling.RoleHost})
	host.expectPanic(panics, "writer")
}

// pion calls OnBufferedAmountLow of the sender, whose channel is closed.
func TestSessionPanicInACallbackOfPion(t *testing.T) {
	srv := startServer(t)
	host, guest := srv.client("host"), srv.client("guest")
	links := make(chan *Link, 1)
	panics := host.catchPanics(func(cfg *Config) {
		cfg.onLink = func(l *Link) { links <- l }
	})
	guest.join(host.host())
	host.skipTo(guest.connected("new"))
	guest.skipTo(host.connected("new"))
	link := <-links
	close(link.low)
	path := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(path, make([]byte, 16<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	host.engine.AddFile(path)
	host.expectPanic(panics, "send on closed channel")
	if err := link.Err(); !errors.Is(err, ErrLost) || !strings.Contains(err.Error(), "send on closed channel") {
		t.Errorf("the link ended with %v", err)
	}
}

// A panic of NewLink leaves no connection behind, which nobody could close.
func TestLinkPanicOfTheOffer(t *testing.T) {
	checkGoroutines(t)
	defer func() {
		if value := recover(); value != "offer" {
			t.Errorf("NewLink panicked with %v", value)
		}
	}()
	_, _ = NewLink(LinkConfig{
		ID: NewLinkID(), Guest: true, DisconnectLimit: time.Second,
		Send: func(Negotiation) { panic("offer") },
	})
}

// A panic of watch does not keep Close waiting. Without a connection, both
// looking at its state and closing it panic.
func TestLinkPanicOfWatch(t *testing.T) {
	var panics int
	l := &Link{
		stopNet:      func() {},
		stateChanged: make(chan struct{}, 1),
		closing:      make(chan struct{}),
		done:         make(chan struct{}),
		released:     make(chan struct{}),
	}
	l.onPanic = func(any) {
		panics++
		l.end(ErrLost)
	}
	notify(l.stateChanged)
	l.watch(time.Second)
	closeInTime(t, l)
	if panics != 2 || !errors.Is(l.Err(), ErrLost) {
		t.Errorf("%d panics, link ended with %v", panics, l.Err())
	}
}

func TestPanicGuard(t *testing.T) {
	run := func(onPanic func(any)) (escaped any) {
		defer func() { escaped = recover() }()
		func() {
			defer guard(onPanic)
			panic("boom")
		}()
		return nil
	}
	var reported any
	if escaped := run(func(value any) { reported = value }); escaped != nil || reported != "boom" {
		t.Errorf("reported %v, escaped %v", reported, escaped)
	}
	if escaped := run(nil); escaped != "boom" {
		t.Errorf("without a hook, %v escaped", escaped)
	}
}
