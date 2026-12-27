package transfer

import (
	"testing"
	"testing/synctest"
)

// pullAgain gives the engine an item that the peer has acknowledged and pulls
// again, on stream 2. Its content is on the way.
func pullAgain(t *testing.T) (et *engineTest, p *scriptPeer, item OwnItem) {
	t.Helper()
	et = newEngineTest(t)
	p = et.handshake()
	item = offerOwn(et, p, newTestSource("a", testBytes(10)))[0]
	deliver(et, p, item, 1)
	p.pull(item.ID, 0, 2)
	et.expectEvents(ownState(item, StateQueued), ownState(item, StateSending), ownState(item, StateSent))
	p.take()
	return et, p, item
}

// An item that the peer has acknowledged stays delivered when a later pull of
// it ends without an ack.
func TestSecondPullEndsEarly(t *testing.T) {
	for name, end := range map[string]func(p *scriptPeer, id string){
		"stopped":                 func(p *scriptPeer, id string) { p.tell(Stop{ID: id}) },
		"failed at the receiver":  func(p *scriptPeer, id string) { p.tell(Fail{ID: id, Reason: ReasonSpace, Stream: 2}) },
		"failed without a stream": func(p *scriptPeer, id string) { p.tell(Fail{ID: id, Reason: ReasonInUse}) },
		"changed at the receiver": func(p *scriptPeer, id string) { p.tell(Fail{ID: id, Reason: ReasonChanged, Stream: 2}) },
		"declined":                func(p *scriptPeer, id string) { p.tell(Decline{ID: id}) },
		"link lost":               func(p *scriptPeer, _ string) { p.lose() },
		"session ended":           func(p *scriptPeer, _ string) { p.tell(Bye{}); p.expectServed(ErrBye) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et, p, item := pullAgain(t)
				end(p, item.ID)
				et.expectEvents(ownState(item, StateDelivered))
				p.link.Close()
				synctest.Wait()
				et.expectEvents()

				// The returned peer does not get it, and a restarted one does.
				p = et.handshake()
				p.expect(OffersEnd{})
				et.expectEvents()
				p.lose()
				p = et.handshakeWith(peerHello("b"))
				if offer := only[FileOffer](t, pick[FileOffer](p.take())); offer.ID != item.ID {
					t.Errorf("offered %+v", offer)
				}
				et.expectEvents(ownState(item, StateOffered))
				p.pull(item.ID, 0, 1)
				p.tell(Stop{ID: item.ID})
				if states := pick[OwnState](et.takeEvents()); states[len(states)-1] != ownState(item, StateOffered) {
					t.Errorf("states %+v, want the item offered to the restarted peer", states)
				}
			})
		})
	}
}

// The peer can pull it once more after that.
func TestSecondPullStoppedThenAcknowledged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et, p, item := pullAgain(t)
		p.tell(Stop{ID: item.ID}, Stop{ID: item.ID})
		et.expectEvents(ownState(item, StateDelivered))
		p.takeFrames()
		deliver(et, p, item, 3)
		// Without a pull, nothing changes what the peer has.
		p.tell(Fail{ID: item.ID, Reason: ReasonSpace}, Decline{ID: item.ID}, Ack{ID: item.ID})
		et.expectEvents()
	})
}

// The errors of this side end the second pull too. Only a changed file leaves
// the list, see TestPullOfADeliveredItemThatChanged.
func TestSecondPullFailsAtTheSender(t *testing.T) {
	t.Run("read", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et := newEngineTest(t)
			p := et.handshake()
			source := newTestSource("a", testBytes(10))
			item := offerOwn(et, p, source)[0]
			deliver(et, p, item, 1)
			source.failAt, source.err = 0, ErrRead
			p.pull(item.ID, 0, 2)
			p.expect(Fail{ID: item.ID, Reason: ReasonRead, Stream: 2})
			et.expectEvents(ownState(item, StateQueued), ownState(item, StateSending), ownState(item, StateDelivered))
		})
	})
	t.Run("protocol", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et, p, item := pullAgain(t)
			p.pull(item.ID, 0, 3) // stream 2 is still open
			p.expect(Fail{ID: item.ID, Reason: ReasonProtocol, Stream: 3})
			et.expectEvents(ownState(item, StateDelivered))
			p.pull(item.ID, 0, 3)
			p.expect(Fail{ID: item.ID, Reason: ReasonProtocol, Stream: 3})
			et.expectEvents()
		})
	})
}

// A queued second pull leaves the queue when it ends.
func TestSecondPullStoppedInTheQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		items := offerOwn(et, p, newTestSource("a", testBytes(10)), newTestSource("big", testBytes(2*Window)))
		deliver(et, p, items[0], 1)
		p.pull(items[1].ID, 0, 2)
		p.pull(items[0].ID, 0, 3)
		et.expectEvents(ownState(items[1], StateQueued), ownState(items[1], StateSending), ownState(items[0], StateQueued))
		p.tell(Stop{ID: items[0].ID}, Stop{ID: items[1].ID})
		et.expectEvents(ownState(items[0], StateDelivered), ownState(items[1], StateOffered))
	})
}

// Requirement "Stop by the receiver": an item that was never acknowledged is
// offered again.
func TestFirstPullStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		item := offerOwn(et, p, newTestSource("a", testBytes(10)))[0]
		p.pull(item.ID, 0, 1)
		p.takeFrames()
		et.takeEvents()
		p.tell(Stop{ID: item.ID})
		et.expectEvents(ownState(item, StateOffered))
		p.lose()
		if offer := only[FileOffer](t, pick[FileOffer](et.handshake().take())); offer.ID != item.ID {
			t.Errorf("offered %+v", offer)
		}
	})
}

// Requirement "Changed and removed files in a folder", scenario "Edited after
// it was sent", for a file whose second pull ended early.
func TestFolderFileChangesAfterASecondPull(t *testing.T) {
	for name, end := range map[string]func(f *folderPeer, id string){
		"stopped":   func(f *folderPeer, id string) { f.peer.tell(Stop{ID: id}) },
		"link lost": func(f *folderPeer, _ string) { f.peer.lose(); f.peer = f.handshake(); f.peer.expect(OffersEnd{}) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := addFolder(t, "a.jpg")
				old := f.items["a.jpg"]
				f.sendFile("a.jpg", 1)
				f.peer.tell(Ack{ID: old.ID})
				synctest.Wait()
				f.peer.pull(old.ID, 0, 2)
				f.peer.takeFrames()
				end(f, old.ID)
				f.takeEvents()
				write(t, f.path("a.jpg"), "longer content")
				if removed := pick[OwnItemRemoved](f.takeItems()); len(removed) != 0 {
					t.Errorf("events %+v", removed)
				}
				f.expectOffers("a.jpg")
			})
		})
	}
}
