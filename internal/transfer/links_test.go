package transfer

import (
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

// linkLog is an engine whose log has all events, also those of its links.
type linkLog struct {
	*engineTest
	mu  sync.Mutex
	all []Event
}

func newLinkLog(t *testing.T, change ...func(*Config)) *linkLog {
	l := &linkLog{}
	l.engineTest = newEngineTest(t, append(change, func(cfg *Config) {
		cfg.OnEvent = func(event Event) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.all = append(l.all, event)
		}
	})...)
	return l
}

func (l *linkLog) take() []Event {
	synctest.Wait()
	l.mu.Lock()
	defer l.mu.Unlock()
	events := l.all
	l.all = nil
	return events
}

func (l *linkLog) expect(want ...Event) {
	l.Helper()
	if got := l.take(); !slices.Equal(got, want) {
		l.Errorf("events %+v, want %+v", got, want)
	}
}

// The link ends during a transfer in each direction. Its end is reported before
// the items change, and the next link before the download continues.
func TestLinkEvents(t *testing.T) {
	for name, tt := range map[string]struct {
		end   func(l *linkLog, p *scriptPeer)
		after ReceivedState
	}{
		"loss":    {func(_ *linkLog, p *scriptPeer) { p.lose() }, received("1", StateInterrupted)},
		"bye":     {func(_ *linkLog, p *scriptPeer) { p.tell(Bye{}); p.expectServed(ErrBye) }, sessionEnded("1")},
		"own bye": {func(l *linkLog, p *scriptPeer) { l.engine.Bye(); p.expectServed(nil) }, sessionEnded("1")},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := newLinkLog(t)
				p := l.handshake()
				l.expect(LinkOpened{DeviceID: peerDevice})
				offer := fileOffer("1", "a", testBytes(1000))
				offerAndPull(l.engineTest, p, 1, offer)
				p.send(1, testBytes(400), 400)
				l.take()
				l.engine.AddSource(newTestSource("own", testBytes(2*Window)))
				own := only[OwnItem](t, l.take())
				p.pull(own.ID, 0, 1)
				l.expect(ownState(own, StateQueued), ownState(own, StateSending))

				tt.end(l, p)
				l.expect(LinkEnded{}, ownState(own, StateOffered), tt.after)

				p = l.connect()
				p.tell(peerHello("a"), offer, fileOffer("2", "b", nil), OffersEnd{})
				l.expect(LinkOpened{DeviceID: peerDevice}, received("1", StatePulled), shown(fileOffer("2", "b", nil)), OffersEnded{})
			})
		})
	}
}

// Each LinkOpened has one LinkEnded, and a link without a handshake has neither.
func TestLinkEventsArePairs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLinkLog(t)
		p := l.connect()
		p.tellRaw(`{"type":"hello","v":3}`)
		p.expectServed(&VersionError{Version: 3})
		l.connect().lose()
		l.expect()

		// The link ends while opened runs.
		p = l.connect(func(p *scriptPeer) { p.onOpen = l.engine.Bye })
		p.tell(otherDevice())
		p.expectServed(nil)
		l.expect(LinkOpened{DeviceID: "other-device"}, LinkEnded{})

		p = l.handshake()
		l.connect().expectServed(ErrServing)
		l.engine.Close()
		p.expectServed(ErrClosed)
		l.expect(LinkOpened{DeviceID: peerDevice}, LinkEnded{})
	})
}

// slowSink is a sink whose lookups pass a gate.
type slowSink struct {
	*memSink
	finds *gate
}

func (s slowSink) Find(c Content) (StoredFile, bool) {
	s.finds.wait()
	return s.memSink.Find(c)
}

// newSlowLog returns an engine whose lookup worker waits until finds is open.
func newSlowLog(t *testing.T) (l *linkLog, finds *gate) {
	finds = &gate{}
	l = newLinkLog(t, func(cfg *Config) { cfg.Sink = slowSink{cfg.Sink.(*memSink), finds} })
	finds.close()
	t.Cleanup(finds.open)
	return l, finds
}

// offersEnd arrives while the lookup worker still has the offers before it.
func TestOffersEndedAfterTheLookups(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, finds := newSlowLog(t)
		p := l.handshake()
		l.expect(LinkOpened{DeviceID: peerDevice})
		first, last, later := fileOffer("1", "a", nil), fileOffer("2", "b", nil), fileOffer("3", "c", nil)
		p.tell(first, last, OffersEnd{}, later)
		l.expect()
		finds.pass(1)
		l.expect(shown(first))
		finds.open()
		l.expect(shown(last), OffersEnded{}, shown(later))
		p.tell(OffersEnd{}) // against the protocol
		l.expect()
		p.lose()
		l.expect(LinkEnded{})

		// A peer without items has first offers too, on each link.
		l.handshakeWith(otherDevice()).tell(OffersEnd{})
		l.expect(LinkOpened{DeviceID: "other-device"}, OfferRemoved{ID: first.ID}, OfferRemoved{ID: last.ID},
			OfferRemoved{ID: later.ID}, OffersEnded{})
	})
}

// A returned peer offers one of its items again. The others are removed first:
// an interrupted one, a failed one, and one whose final step still runs.
func TestOffersEndedAfterTheRemovals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLinkLog(t)
		p := l.handshake()
		data := testBytes(1000)
		offers := []FileOffer{
			fileOffer("1", "interrupted", data), fileOffer("2", "failed", data),
			fileOffer("3", "finishing", data), fileOffer("4", "kept", data),
		}
		offerAndPull(l.engineTest, p, 1, offers...)
		p.send(1, data[:400], 400)
		p.tell(Fail{ID: offers[1].ID, Reason: ReasonRead, Stream: 2})
		l.sink.failFinish(ErrWrite)
		l.sink.finishes.close()
		p.send(3, data, 1000)
		p.end(3)
		synctest.Wait()
		p.lose()
		l.take()

		p = l.handshake()
		p.tell(offers[3], OffersEnd{})
		l.expect(LinkOpened{DeviceID: peerDevice}, received("4", StatePulled))
		l.sink.finishes.open()
		l.expect(receivedFailed("3", ReasonWrite),
			OfferRemoved{ID: offers[0].ID}, OfferRemoved{ID: offers[1].ID}, OfferRemoved{ID: offers[2].ID}, OffersEnded{})
	})
}

// A link that ends before offersEnd has arrived, or before the lookup of an
// offer before it, has no OffersEnded.
func TestOffersEndedNeedsTheLink(t *testing.T) {
	offer := fileOffer("1", "a", nil)
	// The next link of the same peer has one.
	expectNext := func(l *linkLog, removed ...Event) {
		l.Helper()
		l.handshake().tell(offer, OffersEnd{})
		l.expect(slices.Concat([]Event{LinkOpened{DeviceID: peerDevice}}, removed, []Event{shown(offer), OffersEnded{}})...)
	}
	t.Run("before offersEnd", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			l := newLinkLog(t)
			p := l.handshake()
			p.tell(offer)
			l.expect(LinkOpened{DeviceID: peerDevice}, shown(offer))
			p.lose()
			l.expect(LinkEnded{})
			expectNext(l, OfferRemoved{ID: offer.ID})
		})
	})
	t.Run("before the lookup", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			l, finds := newSlowLog(t)
			p := l.handshake()
			p.tell(offer, OffersEnd{})
			synctest.Wait()
			p.lose()
			finds.open()
			l.expect(LinkOpened{DeviceID: peerDevice}, LinkEnded{})
			expectNext(l)
		})
	})
}
