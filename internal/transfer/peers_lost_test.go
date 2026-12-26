package transfer

import (
	"testing"
	"testing/synctest"
)

// Requirement "Failure of an item" when the link is lost before the peer got the
// `fail`. The peer knows its own failures.
func TestFailWasLost(t *testing.T) {
	for name, tt := range map[string]struct {
		fail   func(et *engineTest, p *scriptPeer, id string)
		reason string
		want   []Message
	}{
		"of this side": {
			func(et *engineTest, p *scriptPeer, _ string) {
				et.sink.failWrites(0, ErrSpace)
				p.send(1, testBytes(10), 10)
			},
			ReasonSpace, []Message{Fail{ID: repeatID("1"), Reason: ReasonSpace}},
		},
		"of the peer": {
			func(_ *engineTest, p *scriptPeer, id string) { p.tell(Fail{ID: id, Reason: ReasonRead, Stream: 1}) },
			ReasonRead, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				offer := fileOffer("1", "a", testBytes(10))
				offerAndPull(et, p, 1, offer)
				tt.fail(et, p, offer.ID)
				if events := et.takeEvents(); events[len(events)-1] != receivedFailed("1", tt.reason) {
					t.Fatalf("events %+v", events)
				}
				for range 2 {
					p.lose()
					p = et.handshake()
					p.take()
					p.tell(offer, OffersEnd{})
					p.expect(tt.want...)
					et.expectEvents()
				}
				// The user can still pull it, and a success ends the failure.
				et.sink.repair()
				et.engine.Pull(offer.ID)
				p.expect(Pull{Items: []PullItem{{ID: offer.ID, Stream: 1}}})
				complete(et, p, 1, offer, testBytes(10), testBytes(10))
			})
		})
	}
}

// A peer repeats its `fail` on each new link. Only news are reported.
func TestFailIsRepeated(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		item := offerOwn(et, p, newTestSource("a", testBytes(10)))[0]
		p.tell(Fail{ID: item.ID, Reason: ReasonSpace})
		et.expectEvents(ownFailed(item, ReasonSpace))
		p.lose()
		p = et.handshake()
		p.tell(Fail{ID: item.ID, Reason: ReasonSpace})
		et.expectEvents()
		p.tell(Fail{ID: item.ID, Reason: ReasonInUse})
		et.expectEvents(ownFailed(item, ReasonInUse))
	})
}

// Requirement "Declined items after a reconnect".
func TestScenarioDeclineWasLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, func(cfg *Config) { cfg.AutoDownload = true })
		offer := fileOffer("1", "a", testBytes(10))
		p := et.handshake()
		p.tell(offer)
		et.takeEvents()
		p.lose()
		et.engine.Dismiss(offer.ID)
		et.expectEvents(received("1", StateInterrupted), received("1", StateDismissed))
		for range 2 {
			p = et.handshake()
			p.take()
			p.tell(offer, OffersEnd{})
			p.expect(Decline{ID: offer.ID})
			et.expectEvents()
			p.lose()
		}
	})
}
