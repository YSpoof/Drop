package transfer

import (
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// inLoop runs f in the loop of the engine and waits for it.
func (et *engineTest) inLoop(f func(e *Engine)) {
	done := make(chan struct{})
	et.engine.do(func() {
		f(et.engine)
		close(done)
	})
	<-done
}

// A peer that does not read the control channel gets one credit for many.
func TestCreditsWithAnUnreadControlChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const frames = 1000
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		p.engine.ctrl.hold()
		et.inLoop(func(*Engine) { p.engine.backlog = busyControlBuffer - 1000 })
		p.send(99, make([]byte, frames), 1)
		synctest.Wait()
		if got := p.engine.ctrl.buffered(); got < 1000 || got > 1100 {
			t.Errorf("%d bytes of credits buffered", got)
		}
		et.inLoop(func(*Engine) { p.engine.backlog = 0 })
		p.engine.ctrl.release()
		time.Sleep(time.Second) // the clock of the bubble, for the pause
		if got := lastCredit(t, p.take()); got != frames {
			t.Errorf("last credit %d, want %d", got, frames)
		}
	})
}

// Other answers end the link when too many of them are not read.
func TestFloodWithAnUnreadControlChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		offer := fileOffer("1", "a", testBytes(10))
		offerAndPull(et, p, 1, offer)
		et.inLoop(func(*Engine) { p.engine.backlog = maxControlBuffer + 1 })
		p.link.ctrl.hold() // the first one ends the link, so both are sent before it arrives
		p.tell(fileOffer("2", "../a", nil), fileOffer("3", "../b", nil))
		p.link.ctrl.release()
		p.expectServed(ErrLinkLost)
		if got := p.engine.ctrl.buffered(); got > MaxControlSize {
			t.Errorf("%d bytes were queued behind the limit", got)
		}
		et.expectEvents(received("1", StateInterrupted))
		p = et.handshake()
		p.take()
		p.tell(offer)
		p.expect(pullOf(0, 1, "1"))
	})
}

// The queue for the disk depends on the bytes in it, not on the frames.
func TestSmallFramesWithASlowDisk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const size = 100_000
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(size)
		offerAndPull(et, p, 1, fileOffer("1", "a", data))
		et.sink.writes.close()
		p.send(1, data[:size/2], 1)
		p.send(1, data[size/2:size/2+smallContent], smallContent) // behind the small ones
		p.send(1, data[size/2+smallContent:], 3)
		synctest.Wait()
		et.inLoop(func(e *Engine) {
			if s := e.conn.streams[1]; s.queued > size/smallContent+2 || len(s.pending) >= smallContent {
				t.Errorf("%d jobs queued, %d bytes wait", s.queued, len(s.pending))
			}
		})
		p.end(1)
		et.sink.writes.open()
		if got := lastCredit(t, p.take()); got != size {
			t.Errorf("last credit %d, want %d", got, size)
		}
		et.expectFile("a", data)
		if et.sink.written > size/smallContent+3 {
			t.Errorf("%d writes", et.sink.written)
		}
	})
}

// The content that waits to be queued counts in the credit however its stream
// ends.
func TestSmallFramesOfAClosedStream(t *testing.T) {
	for name, tt := range map[string]struct {
		err error
		end func(et *engineTest, p *scriptPeer)
	}{
		"stop":     {nil, func(et *engineTest, _ *scriptPeer) { et.engine.Stop(repeatID("1")) }},
		"withdraw": {nil, func(_ *engineTest, p *scriptPeer) { p.tell(Withdraw{ID: repeatID("1")}) }},
		"no space": {ErrSpace, func(*engineTest, *scriptPeer) {}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				offerAndPull(et, p, 1, fileOffer("1", "a", testBytes(1000)))
				et.sink.failWrites(0, tt.err)
				et.sink.writes.close()
				p.send(1, testBytes(500), 1)
				synctest.Wait()
				tt.end(et, p)
				synctest.Wait()
				et.sink.writes.open()
				if got := lastCredit(t, p.take()); got != 500 {
					t.Errorf("last credit %d, want 500", got)
				}
			})
		})
	}
}

// A peer that pulls and stops items again and again, without a credit.
func TestPullsAndStopsWithoutACredit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const rounds = 500
		et := newEngineTest(t)
		p := et.handshake()
		items := offerOwn(et, p, newTestSource("one byte", testBytes(1)), newTestSource("two bytes", testBytes(2)),
			newTestSource("big", testBytes(2*Window)))
		stream := uint32(0)
		churn := func() {
			for range rounds {
				for _, item := range items[:2] {
					stream++
					p.pull(item.ID, 0, stream)
				}
				synctest.Wait()
				p.tell(Stop{ID: items[1].ID}, Stop{ID: items[0].ID})
			}
			synctest.Wait()
		}
		churn() // each one is sent
		et.inLoop(func(e *Engine) {
			if c := e.conn; c.sent != 3*rounds || len(c.ranges) > 3 {
				t.Errorf("%d ranges for %d bytes", len(c.ranges), c.sent)
			}
		})
		stream++
		p.pull(items[2].ID, 0, stream) // fills the window
		churn()
		et.inLoop(func(e *Engine) {
			if c := e.conn; len(c.pulled) != 0 || len(c.ranges) > 4 {
				t.Errorf("%d closed streams wait, %d ranges", len(c.pulled), len(c.ranges))
			}
		})
		// The count still fits.
		p.tell(Credit{Bytes: 3*rounds + 1000})
		time.Sleep(progressInterval) // the clock of the bubble
		if progress := pick[Progress](et.takeEvents()); len(progress) == 0 || progress[len(progress)-1].Bytes != 1000 {
			t.Errorf("progress %+v", progress)
		}
	})
}

// slowFind is a sink whose Find waits and counts.
type slowFind struct {
	*memSink
	finds gate
	count int
}

func (s *slowFind) Find(c Content) (StoredFile, bool) {
	s.count++
	s.finds.wait()
	return s.memSink.Find(c)
}

func TestQueuedLookups(t *testing.T) {
	setUp := func(t *testing.T) (*engineTest, *scriptPeer, *slowFind) {
		sink := &slowFind{memSink: newMemSink()}
		et := newEngineTest(t, func(cfg *Config) { cfg.Sink = sink })
		p := et.handshake()
		p.take()
		sink.finds.close()
		for i := range 100 {
			offer := fileOffer("1", "a", nil)
			offer.ID = fmt.Sprintf("%032x", i)
			p.tell(offer)
		}
		synctest.Wait()
		return et, p, sink
	}
	t.Run("close", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et, p, sink := setUp(t)
			loaded := false
			et.engine.add("", func() (*ownItem, error) { loaded = true; return &ownItem{text: "a"}, nil })
			closed := make(chan struct{})
			go func() {
				et.engine.Close()
				close(closed)
			}()
			p.expectServed(ErrClosed)
			sink.finds.open()
			<-closed
			if sink.count != 1 || loaded {
				t.Errorf("%d lookups, added file read: %v", sink.count, loaded)
			}
		})
	})
	t.Run("lost link", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et, p, sink := setUp(t)
			p.lose()
			p = et.handshake()
			offer := fileOffer("a", "b", nil)
			p.tell(offer)
			sink.finds.open()
			et.expectEvents(shown(offer))
			if sink.count != 2 {
				t.Errorf("%d lookups, want 2", sink.count)
			}
		})
	})
}

// A final step that fails while the engine closes still releases its item.
func TestFinalStepFailsDuringClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(1000)
		a, b := fileOffer("1", "a", data), fileOffer("2", "b", data)
		offerAndPull(et, p, 1, a, b)
		et.sink.failFinish(ErrWrite)
		et.sink.finishes.close()
		for stream := range uint32(2) {
			p.send(stream+1, data, 1000)
			p.end(stream + 1)
		}
		et.takeEvents()
		closed := make(chan struct{})
		go func() {
			et.engine.Close()
			close(closed)
		}()
		p.expectServed(ErrClosed)
		et.sink.finishes.open()
		<-closed
		et.expectEvents(receivedFailed("1", ReasonWrite), receivedFailed("2", ReasonWrite))
		if n := et.sink.openItems(); n != 0 || et.sink.Held(contentFrom(a)) != 1000 || et.sink.Held(contentFrom(b)) != 1000 {
			t.Errorf("%d items are still open", n)
		}
	})
}

// A peer cannot make the sink keep a file open for each pulled item.
func TestTooManyBegunStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, func(cfg *Config) { cfg.AutoDownload = true })
		p := et.handshake()
		for i := range maxBegun + 2 {
			offer := fileOffer("1", fmt.Sprint(i), testBytes(2))
			offer.ID = fmt.Sprintf("%032x", i+1)
			p.tell(offer)
		}
		p.take()
		for stream := range uint32(maxBegun + 1) {
			p.send(stream+1, testBytes(1), 1)
		}
		last := uint32(maxBegun + 1)
		want := []Fail{{ID: fmt.Sprintf("%032x", last), Reason: ReasonProtocol, Stream: last}}
		if fails := pick[Fail](p.take()); !slices.Equal(fails, want) {
			t.Errorf("received %+v, want %+v", fails, want)
		}
		// The end of one makes room for another.
		p.send(1, testBytes(2)[1:], 1)
		p.end(1)
		p.send(last+1, testBytes(2), 1)
		p.end(last + 1)
		messages := p.take()
		if len(pick[Fail](messages)) != 0 || len(pick[Ack](messages)) != 2 {
			t.Errorf("received %+v", messages)
		}
	})
}

// Small files that arrive faster than the disk takes them are finished one
// after the other, so they are not all open at the same time.
func TestSmallFilesWithASlowDisk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count = 100
		et := newEngineTest(t)
		p := et.handshake()
		var offers []FileOffer
		for i := range count {
			offer := fileOffer("1", fmt.Sprint(i), testBytes(10))
			offer.ID = fmt.Sprintf("%032x", i+1)
			offers = append(offers, offer)
		}
		offerAndPull(et, p, 1, offers...)
		et.sink.writes.close()
		for i := range uint32(count) {
			p.send(i+1, testBytes(10), 10)
			p.end(i + 1)
		}
		synctest.Wait()
		for i := range count {
			et.sink.writes.pass(1)
			synctest.Wait()
			if got := et.sink.fileCount(); got != i+1 {
				t.Fatalf("%d files finished after %d writes", got, i+1)
			}
		}
	})
}

// A peer can offer files that fail without an end. The engine forgets the
// oldest refusals.
func TestManyRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, func(cfg *Config) { cfg.AutoDownload = true })
		p := et.handshake()
		p.take()
		oldest, newest := fileOffer("1", "oldest", nil), fileOffer("2", "newest", nil)
		for i, offer := range []FileOffer{oldest, newest} {
			p.tell(offer)
			p.expect(pullOf(0, uint32(i+1), offer.ID[:1]))
			p.tell(Fail{ID: offer.ID, Reason: ReasonRead, Stream: uint32(i + 1)}, Withdraw{ID: offer.ID})
			synctest.Wait()
			if offer == oldest {
				et.inLoop(func(e *Engine) {
					for i := range maxRefused - 1 {
						e.refuse(Content{Name: fmt.Sprint(i)})
					}
				})
			}
		}
		et.inLoop(func(e *Engine) {
			if n := len(e.refused); n > maxRefused || n < maxRefused*9/10 {
				t.Errorf("%d refusals are kept", n)
			}
		})
		newest.ID, oldest.ID = repeatID("3"), repeatID("4")
		p.tell(newest, oldest)
		p.expect(pullOf(0, 3, "4"))
	})
}

// The lookup worker waits for the disk: after offersEnd for a final step, and
// for an offer until the earlier use of its content has ended. Neither holds up
// the end of a link or of the engine.
func TestWaitingLookups(t *testing.T) {
	data := testBytes(1000)
	first, again := fileOffer("1", "a", data), fileOffer("2", "a", data)
	for name, tt := range map[string]struct {
		stuck   func(et *engineTest, p *scriptPeer)
		waits   Message // for this one the lookup worker waits
		release func(et *engineTest)
		after   []Event // of the item of the lost link
	}{
		"final step": {func(et *engineTest, p *scriptPeer) {
			et.sink.failFinish(ErrWrite)
			et.sink.finishes.close()
			p.send(1, data, 1000)
			p.end(1)
		}, OffersEnd{}, func(et *engineTest) { et.sink.finishes.open() }, []Event{receivedFailed("1", ReasonWrite)}},
		"suspend": {func(et *engineTest, p *scriptPeer) {
			et.sink.writes.close()
			p.send(1, data[:400], 400)
		}, again, func(et *engineTest) { et.sink.writes.open() }, nil},
	} {
		setUp := func(t *testing.T) (*engineTest, *scriptPeer) {
			et := newEngineTest(t)
			p := et.handshake()
			offerAndPull(et, p, 1, first)
			tt.stuck(et, p)
			synctest.Wait()
			p.lose()
			p = et.handshakeWith(peerHello("b"))
			p.take()
			p.tell(tt.waits)
			et.takeEvents()
			// Another job behind it shows that the worker waits.
			et.engine.AddSource(newTestSource("own", nil))
			et.expectEvents()
			return et, p
		}
		t.Run(name+", close", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et, p := setUp(t)
				closed := make(chan struct{})
				go func() {
					et.engine.Close()
					close(closed)
				}()
				p.expectServed(ErrClosed)
				tt.release(et)
				<-closed
				et.expectEvents(tt.after...)
				if n := et.sink.openItems(); n != 0 {
					t.Errorf("%d items are still open", n)
				}
			})
		})
		t.Run(name+", lost link", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et, p := setUp(t)
				p.lose()
				only[OwnItem](t, et.takeEvents())
				tt.release(et)
				et.expectEvents(tt.after...)
			})
		})
	}
}
