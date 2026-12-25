package transfer

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// Requirement "Peer handshake".
func TestScenarioLinkOpens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.connect()
		hello := only[Hello](t, p.take())
		if hello.V != 2 || hello.DeviceID != "engine-device" || !isID(hello.SessionID) {
			t.Errorf("received %+v", hello)
		}
		if len(p.opened) != 0 {
			t.Error("the link was reported as open before the hello of the peer")
		}
		p.tell(peerHello("a"))
		p.expect(OffersEnd{})
		if got := <-p.opened; got != peerHello("a") {
			t.Errorf("opened with %+v", got)
		}
	})
}

// What opened emits comes before the events that follow from the link, and a
// bye after it still reaches the peer.
func TestOpenedEmitsFirst(t *testing.T) {
	type linkOpened struct{}
	setUp := func(t *testing.T, onOpen func(e *Engine)) (*engineTest, *scriptPeer, FileOffer) {
		et := newEngineTest(t)
		offer := fileOffer("1", "a", testBytes(10))
		p := et.handshake()
		item := et.addSource(newTestSource("own", testBytes(10)))
		p.tell(offer, Ack{ID: item.ID})
		p.take()
		p.lose()
		et.takeEvents()
		p = et.connect(func(p *scriptPeer) { p.onOpen = func() { onOpen(et.engine) } })
		p.take()
		p.tell(peerHello("b"))
		return et, p, offer
	}
	t.Run("events", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et, p, offer := setUp(t, func(e *Engine) { e.Emit(linkOpened{}) })
			p.tell(offer)
			events := et.takeEvents()
			if len(events) != 4 || events[0] != (linkOpened{}) || events[1] != (OfferRemoved{ID: offer.ID}) || events[3] != shown(offer) {
				t.Errorf("events %+v", events)
			}
		})
	})
	t.Run("bye", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, p, _ := setUp(t, (*Engine).Bye)
			p.expectServed(nil)
			p.expect(Bye{})
		})
	})
}

func TestScenarioNoMessageBeforeTheHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		if _, err := et.engine.AddText("hi"); err != nil {
			t.Fatal(err)
		}
		item := only[OwnItem](t, et.takeEvents())
		p := et.connect()
		only[Hello](t, p.take())
		p.tell(peerHello("a"))
		p.expect(TextOffer{ID: item.ID, Text: "hi"}, OffersEnd{})
	})
}

// Requirement "Peer version mismatch", scenarios "Newer host", "Newer guest"
// and "First message is not a hello".
func TestScenarioVersionMismatch(t *testing.T) {
	offer := `{"type":"offer","id":"` + repeatID("1") + `","kind":"text","text":"hi"}`
	for name, tt := range map[string]struct {
		first   string
		version int
	}{
		"newer peer":        {`{"type":"hello","v":3,"next":true}`, 3},
		"not a hello":       {offer, 0},
		"not JSON":          {`hello`, 0},
		"hello without v":   {`{"type":"hello"}`, 0},
		"hello without IDs": {`{"type":"hello","v":2}`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.connect(holdHello)
				p.tellRaw(tt.first)
				synctest.Wait()
				if len(p.served) != 0 {
					t.Error("the link was closed before the hello was sent")
				}
				p.engine.ctrl.release()
				p.expectServed(&VersionError{Version: tt.version})
				only[Hello](t, p.take())
				<-p.link.Done()
				et.expectEvents()

				// Another peer can connect.
				et.handshake()
			})
		})
	}
}

// holdHello keeps the hello of the engine on its way.
func holdHello(p *scriptPeer) { p.engine.ctrl.hold() }

func TestVersionMismatchWithoutAWayOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.connect(holdHello)
		start := time.Now()
		p.tellRaw(`{"type":"hello","v":3}`)
		p.expectServed(&VersionError{Version: 3})
		if took := time.Since(start); took != drainLimit {
			t.Errorf("closed after %v, want %v", took, drainLimit)
		}
	})
}

// The caller of Serve can give up a link while it handles the hello. Then the
// link changes no item and offers nothing. The two sides race, so one round
// would not always show it.
func TestServeEndsWhileTheLinkOpens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		et.addSource(newTestSource("own", nil))
		offer := fileOffer("1", "a", testBytes(10))
		p.tell(offer)
		et.expectEvents(shown(offer))
		p.lose()
		for range 100 {
			ctx, cancel := context.WithCancel(t.Context())
			p := &scriptPeer{T: t, served: make(chan error, 1)}
			p.engine, p.link = newMemLinks(0)
			go p.read()
			go func() { p.served <- et.engine.Serve(ctx, p.engine, func(Hello) { cancel() }) }()
			p.tell(peerHello("a"))
			p.expectServed(context.Canceled)
			if offers := pick[FileOffer](p.take()); len(offers) != 0 { // its hello can get lost
				t.Errorf("received %+v", offers)
			}
			et.expectEvents()
		}
	})
}

// Close while the caller of Serve handles the hello.
func TestCloseWhileTheLinkOpens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		et.addSource(newTestSource("own", nil))
		closed := make(chan struct{})
		p := et.connect(func(p *scriptPeer) {
			p.onOpen = func() {
				go func() {
					et.engine.Close()
					close(closed)
				}()
				synctest.Wait() // its command comes before the greeting
			}
		})
		p.tell(peerHello("a"))
		<-closed
		p.expectServed(ErrClosed)
		only[Hello](t, p.take())
		et.expectEvents()
	})
}

// Requirement "Session identifier", scenarios "New link" and "Reloaded page".
func TestScenarioSessionIdentifier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		first := et.connect()
		hello := only[Hello](t, first.take())
		first.link.Close()
		first.expectServed(ErrLinkLost)
		if again := only[Hello](t, et.connect().take()); again != hello {
			t.Errorf("hello %+v on the new link, want %+v", again, hello)
		}
		restarted := only[Hello](t, newEngineTest(t).connect().take())
		if restarted.DeviceID != hello.DeviceID || restarted.SessionID == hello.SessionID {
			t.Errorf("hello %+v after a restart, before %+v", restarted, hello)
		}
	})
}

// Requirement "Control message format", scenarios "Unknown type" and "Invalid
// field".
func TestIgnoredMessages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		p.tellRaw(`{"type":"somethingNew"}`)
		p.tellRaw(`{"type":"credit","bytes":"1"}`)
		p.tellRaw(`{"type":"offer","kind":"other","id":"` + repeatID("1") + `"}`)
		p.tellRaw(`[`)
		p.tell(TextOffer{ID: repeatID("2"), Text: "still open"})
		p.expect(Ack{ID: repeatID("2")})
	})
}

func TestServeEnds(t *testing.T) {
	for name, tt := range map[string]struct {
		end  func(et *engineTest, p *scriptPeer, cancel context.CancelFunc)
		want error
	}{
		"bye of the peer": {func(_ *engineTest, p *scriptPeer, _ context.CancelFunc) { p.tell(Bye{}) }, ErrBye},
		"link lost":       {func(_ *engineTest, p *scriptPeer, _ context.CancelFunc) { p.link.Close() }, ErrLinkLost},
		"context":         {func(_ *engineTest, _ *scriptPeer, cancel context.CancelFunc) { cancel() }, context.Canceled},
		"engine closed":   {func(et *engineTest, _ *scriptPeer, _ context.CancelFunc) { et.engine.Close() }, ErrClosed},
		"own bye":         {func(et *engineTest, _ *scriptPeer, _ context.CancelFunc) { et.engine.Bye() }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := &scriptPeer{T: t, served: make(chan error, 1)}
				p.engine, p.link = newMemLinks(0)
				go p.read()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go func() { p.served <- et.engine.Serve(ctx, p.engine, nil) }()
				p.tell(peerHello("a"))
				p.take()
				tt.end(et, p, cancel)
				p.expectServed(tt.want)
				<-p.link.Done()
				if messages := p.take(); tt.want == nil {
					only[Bye](t, messages)
				} else if len(messages) != 0 {
					t.Errorf("received %+v", messages)
				}
			})
		})
	}
}

func TestServeTwice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		et.connect().expectServed(ErrServing)
		p.tell(TextOffer{ID: repeatID("1"), Text: "hi"})
		p.expect(Ack{ID: repeatID("1")})
	})
}

func TestClosedEngine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		et.engine.Close()
		et.engine.Close()
		et.engine.AddSource(newTestSource("a", nil))
		et.engine.Bye()
		et.connect().expectServed(ErrClosed)
		et.expectEvents()
	})
}

// An event function may wait for a goroutine that is calling a command.
func TestCommandsDoNotWaitForEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var engine *Engine
		called := make(chan struct{})
		engine = NewEngine(Config{Sink: newMemSink(), OnEvent: func(event Event) {
			if _, ok := event.(OwnItem); ok {
				<-called
			}
		}})
		defer engine.Close()
		if _, err := engine.AddText("hi"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for range 100 {
			engine.Remove("nothing")
		}
		close(called)
	})
}

func TestVersionErrorText(t *testing.T) {
	var err error = &VersionError{Version: 3}
	if version, ok := errors.AsType[*VersionError](err); !ok || version.Version != 3 || err.Error() == "" {
		t.Errorf("error %v", err)
	}
}
