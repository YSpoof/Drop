package transfer

import (
	"testing"
	"testing/synctest"
	"time"
)

// Requirement "Offers to a returned peer" for a file that was sent completely
// and edited before its ack was lost with the link.
func TestFolderLostAckOfAnEditedFile(t *testing.T) {
	setUp := func(t *testing.T) (f *folderPeer, old OwnItem) {
		f = addFolder(t, "a.jpg")
		old = f.items["a.jpg"]
		f.sendFile("a.jpg", 1)
		write(t, f.path("a.jpg"), "longer content")
		f.expectOffers("a.jpg")
		f.peer.lose()
		f.takeEvents()
		f.peer = f.handshake()
		expectNames(t, f.peer.take(), "a.jpg", "a.jpg")
		f.expectEvents()
		return f, old
	}
	t.Run("the peer has it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, old := setUp(t)
			f.peer.tell(Ack{ID: old.ID})
			f.expectEvents(ownState(old, StateDelivered))
			f.peer.expect()
		})
	})
	t.Run("the peer does not have it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, old := setUp(t)
			f.peer.pull(old.ID, 0, 1)
			f.peer.expect(Fail{ID: old.ID, Reason: ReasonChanged, Stream: 1}, Withdraw{ID: old.ID})
			events := f.takeEvents()
			if last := events[len(events)-1]; last != (OwnItemRemoved{ID: old.ID, AddedID: f.addedID}) {
				t.Errorf("events %+v", events)
			}
			f.expectOffers() // the new version is offered already
			f.sendFile("a.jpg", 2)
		})
	})
}

// waitStale returns when the engine knows that the file of a sent item changed
// or is gone.
func (f *folderPeer) waitStale(item OwnItem) {
	f.Helper()
	for range noticeTime / watchTick {
		stale := false
		f.inLoop(func(e *Engine) { stale = e.own[item.ID].stale })
		if stale {
			return
		}
		time.Sleep(watchTick)
	}
	f.Fatal("the change was not found")
}

// A user removes the old version of a sent file from the list. What the file is
// doing at that moment makes no difference.
func TestFolderOldVersionRemovedEarly(t *testing.T) {
	setUp := func(t *testing.T) (f *folderPeer, old OwnItem) {
		f = addFolder(t, "a.jpg")
		old = f.items["a.jpg"]
		f.sendFile("a.jpg", 1)
		f.peer.tell(Ack{ID: old.ID})
		f.expectEvents(ownState(old, StateDelivered))
		return f, old
	}
	for name, step := range map[string]func(f *folderPeer, old OwnItem){
		"the new version settles": func(f *folderPeer, old OwnItem) {
			write(f.T, f.path("a.jpg"), "longer content")
			f.waitStale(old)
			f.engine.Remove(old.ID)
		},
		"the new version is being read": func(f *folderPeer, old OwnItem) {
			reading := make(chan struct{})
			f.inLoop(func(e *Engine) { e.lookup <- func() { <-reading } })
			write(f.T, f.path("a.jpg"), "longer content")
			time.Sleep(noticeTime)
			f.engine.Remove(old.ID)
			synctest.Wait()
			close(reading)
		},
		"the file is gone": func(f *folderPeer, old OwnItem) {
			remove(f.T, f.path("a.jpg"))
			f.waitStale(old)
			f.engine.Remove(old.ID)
			synctest.Wait()
			write(f.T, f.path("a.jpg"), "a new file")
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, old := setUp(t)
				step(f, old)
				f.takeItems()
				messages := f.peer.take()
				expectNames(t, messages, "a.jpg")
				if len(messages) != 2 || messages[0] != (Withdraw{ID: old.ID}) {
					t.Errorf("received %+v", messages)
				}
			})
		})
	}
}

// The first version is delivered, the second one offered, and the third one
// settles. The first one leaves the list, and then the user removes the second
// one, which stands for the file.
func TestFolderChangedFileRemovedAfterAnOldVersion(t *testing.T) {
	for name, removeFirst := range map[string]func(f *folderPeer, first OwnItem){
		"another peer": func(f *folderPeer, _ OwnItem) {
			f.peer.lose()
			f.peer = f.handshakeWith(otherDevice())
		},
		"the user": func(f *folderPeer, first OwnItem) { f.engine.Remove(first.ID) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := addFolder(t, "a.jpg")
				first := f.items["a.jpg"]
				f.sendFile("a.jpg", 1)
				f.peer.tell(Ack{ID: first.ID})
				write(t, f.path("a.jpg"), "longer content")
				f.expectOffers("a.jpg")
				second := f.items["a.jpg"]
				write(t, f.path("a.jpg"), "third version")
				removed := false
				for range noticeTime / watchTick {
					if removed = len(pick[OwnItemRemoved](f.takeEvents())) > 0; removed {
						break
					}
					time.Sleep(watchTick)
				}
				if !removed {
					t.Fatal("the change was not found")
				}
				removeFirst(f, first)
				f.expectEvents(OwnItemRemoved{ID: first.ID, AddedID: f.addedID})
				f.peer.take()
				f.engine.Remove(second.ID)
				f.expectOffers()
			})
		})
	}
}
