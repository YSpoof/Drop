package transfer

import (
	"testing"
	"testing/synctest"
)

// Requirement "Changed and removed files in a folder", scenario "Edited after
// it was sent", for a file whose ack was lost with the link: whether the change
// comes before or after the new link, the returned peer can still acknowledge
// the old item.
func TestFolderFileChangesAfterItsAckWasLost(t *testing.T) {
	edit := func(f *folderPeer) { write(f.T, f.path("a.jpg"), "longer content") }
	for name, test := range map[string]struct {
		change  func(f *folderPeer)
		offline bool
		offers  []string // on the new link
	}{
		"edited before the new link":  {edit, true, []string{"a.jpg", "a.jpg"}},
		"edited on the new link":      {edit, false, []string{"a.jpg", "a.jpg"}},
		"removed before the new link": {func(f *folderPeer) { remove(f.T, f.path("a.jpg")) }, true, []string{"a.jpg"}},
		"removed on the new link":     {func(f *folderPeer) { remove(f.T, f.path("a.jpg")) }, false, []string{"a.jpg"}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := addFolder(t, "a.jpg")
				old := f.items["a.jpg"]
				f.sendFile("a.jpg", 1)
				f.peer.lose()
				f.expectEvents(ownState(old, StateOffered))
				if test.offline {
					test.change(f)
					f.takeItems()
				}
				f.peer = f.handshake()
				if !test.offline {
					test.change(f)
				}
				events := f.takeItems()
				if removed := pick[OwnItemRemoved](events); len(removed) != 0 {
					t.Errorf("events %+v", events)
				}
				messages := f.peer.take()
				expectNames(t, messages, test.offers...)
				if offer := pick[FileOffer](messages)[0]; offer.ID != old.ID {
					t.Errorf("offered first: %+v, want the item %s", offer, old.ID)
				}
				if withdrawn := pick[Withdraw](messages); len(withdrawn) != 0 {
					t.Errorf("received %+v", withdrawn)
				}
				f.peer.tell(Ack{ID: old.ID})
				f.expectEvents(ownState(old, StateDelivered))
			})
		})
	}
}

// What tells that the peer does not have the old item ends the rule above: the
// item is withdrawn when its file changes.
func TestFolderFileChangesAfterThePeerLostIt(t *testing.T) {
	for name, step := range map[string]func(f *folderPeer, id string){
		"stopped":  func(f *folderPeer, id string) { f.peer.tell(Stop{ID: id}) },
		"failed":   func(f *folderPeer, id string) { f.peer.tell(Fail{ID: id, Reason: ReasonSpace, Stream: 1}) },
		"declined": func(f *folderPeer, id string) { f.peer.tell(Decline{ID: id}) },
		"a new peer": func(f *folderPeer, _ string) {
			f.relink(Hello{V: ProtocolVersion, DeviceID: "third-device", SessionID: repeatID("d")})
		},
		"another peer returns": func(f *folderPeer, _ string) { f.relink(otherDevice()) },
		"pulled again": func(f *folderPeer, id string) {
			f.relink(peerHello("a"))
			f.peer.pull(id, 0, 1)
			f.peer.tell(Stop{ID: id})
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := addFolder(t, "a.jpg")
				old := f.items["a.jpg"]
				f.relink(otherDevice())
				f.relink(peerHello("a"))
				f.sendFile("a.jpg", 1)
				step(f, old.ID)
				f.takeEvents()
				f.peer.take()
				write(t, f.path("a.jpg"), "longer content")
				if removed := only[OwnItemRemoved](t, pick[OwnItemRemoved](f.takeItems())); removed.ID != old.ID {
					t.Errorf("event %+v", removed)
				}
				expectNames(t, f.peer.take(), "a.jpg")
			})
		})
	}
}

// relink replaces the link by one with this peer, whose first offers it drops.
func (f *folderPeer) relink(peer Hello) {
	f.Helper()
	f.peer.lose()
	f.peer = f.handshakeWith(peer)
	f.peer.take()
}

// A file is edited without a link after it was sent to one peer. Another one
// that returns gets only the new version, because the old item cannot be pulled.
func TestFolderOldVersionIsNotForAnotherPeer(t *testing.T) {
	for name, answer := range map[string]func(f *folderPeer, id string){
		"the ack was lost": func(*folderPeer, string) {},
		"delivered":        func(f *folderPeer, id string) { f.peer.tell(Ack{ID: id}) },
		"failed after the edit": func(f *folderPeer, id string) {
			write(f.T, f.path("a.jpg"), "second version")
			f.takeItems()
			f.peer.tell(Fail{ID: id, Reason: ReasonSpace, Stream: 1})
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := addFolder(t, "a.jpg")
				old := f.items["a.jpg"]
				f.relink(otherDevice())
				f.relink(peerHello("a"))
				f.sendFile("a.jpg", 1)
				answer(f, old.ID)
				synctest.Wait()
				f.peer.lose()
				write(t, f.path("a.jpg"), "the last version")
				f.takeItems()

				f.peer = f.handshakeWith(otherDevice())
				messages := f.peer.take()
				expectNames(t, messages, "a.jpg")
				if offer := pick[FileOffer](messages)[0]; offer.ID != f.items["a.jpg"].ID {
					t.Errorf("received %+v, want the item %s", offer, f.items["a.jpg"].ID)
				}
				f.expectEvents(OwnItemRemoved{ID: old.ID, AddedID: f.addedID})
			})
		})
	}
}

// An answer of an earlier peer still counts when it returns after the file was
// sent to another one.
func TestAnswerIsKeptWhileAnotherPeerGetsTheFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "a.jpg")
		item := f.items["a.jpg"]
		f.peer.tell(Decline{ID: item.ID})
		f.expectEvents(ownState(item, StateDeclined))
		f.relink(otherDevice())
		f.sendFile("a.jpg", 1)
		f.peer.lose()
		f.expectEvents(ownState(item, StateOffered))
		f.peer = f.handshake()
		f.peer.expect(OffersEnd{})
		f.expectEvents(ownState(item, StateDeclined))
	})
}
