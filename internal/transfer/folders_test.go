package transfer

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// noticeTime is enough for a poll and the settle time after it.
const noticeTime = pollInterval + settleTime + 2*watchTick

// pollFolders makes the engine poll its folders. The clock and the ticks are
// those of the bubble, where fsnotify does not work: it waits for the system,
// so the time of the bubble would stand still.
func pollFolders(cfg *Config) {
	cfg.watch = func(c *WatcherConfig) { c.Poll = true }
}

// folderPeer is an engine that offers the folder "photos" to a scripted peer.
type folderPeer struct {
	*engineTest
	peer    *scriptPeer
	root    string
	addedID string
	items   map[string]OwnItem // the listed items by name, the newest version
}

// addFolder starts an engine with a link and a folder that has settled.
func addFolder(t *testing.T, names ...string) *folderPeer {
	t.Helper()
	f := &folderPeer{engineTest: newEngineTest(t, pollFolders), root: tree(t, names...), items: map[string]OwnItem{}}
	f.peer = f.handshake()
	f.peer.expect(OffersEnd{})
	f.addedID = f.engine.AddFolder(f.root)
	f.expectOffers(names...)
	return f
}

func (f *folderPeer) path(name string) string { return filepath.Join(f.root, name) }

// takeItems returns the events after the notice time, and keeps the new items.
func (f *folderPeer) takeItems() []Event {
	time.Sleep(noticeTime)
	events := f.takeEvents()
	for _, item := range pick[OwnItem](events) {
		f.items[strings.TrimPrefix(item.Name, "photos/")] = item
	}
	return events
}

// expectOffers checks that the peer gets one offer for each of the files and
// nothing else.
func (f *folderPeer) expectOffers(names ...string) {
	f.Helper()
	f.takeItems()
	messages := f.peer.take()
	expectNames(f.T, messages, names...)
	if len(messages) != len(names) {
		f.Fatalf("received %+v", messages)
	}
}

// expectNames compares the names of the offers, below "photos".
func expectNames(t *testing.T, messages []Message, names ...string) {
	t.Helper()
	var got, want []string
	for _, offer := range pick[FileOffer](messages) {
		got = append(got, offer.Name)
	}
	for _, name := range names {
		want = append(want, "photos/"+name)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("offers of %q, want %q", got, want)
	}
}

// sendFile makes the peer pull a file and take all of it.
func (f *folderPeer) sendFile(name string, stream uint32) {
	f.Helper()
	f.peer.pull(f.items[name].ID, 0, stream)
	if _, ended := joinStream(f.peer.takeFrames(), stream); !ended {
		f.Fatalf("%s was not sent", name)
	}
	f.takeEvents()
}

// Requirement "Folders of native clients", scenario "Existing content".
func TestScenarioFolderExistingContent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, pollFolders)
		p := et.handshake()
		p.take()
		root := tree(t, "a.jpg", "trip/b.jpg", ".git/config")
		setMTime(t, filepath.Join(root, "a.jpg"))
		addedID := et.engine.AddFolder(root)
		time.Sleep(settleTime - time.Millisecond)
		p.expect()
		time.Sleep(noticeTime)
		items := pick[OwnItem](et.takeEvents())
		if len(items) != 2 {
			t.Fatalf("items %+v", items)
		}
		a, b := items[0], items[1]
		if want := (OwnItem{ID: a.ID, AddedID: addedID, Kind: KindFile, Name: "photos/a.jpg", Size: 5}); a != want {
			t.Errorf("item %+v, want %+v", a, want)
		}
		if b.AddedID != addedID || b.Name != "photos/trip/b.jpg" || b.ID == a.ID {
			t.Errorf("item %+v", b)
		}
		offers := p.take()
		if want := (FileOffer{ID: a.ID, Name: "photos/a.jpg", Size: 5, MTime: oldMTime, Head: hashOf([]byte("a.jpg"))}); offers[0] != want {
			t.Errorf("received %+v, want %+v", offers[0], want)
		}
		expectNames(t, offers, "a.jpg", "trip/b.jpg")

		p.pull(b.ID, 0, 1)
		p.expectStream(p.takeFrames(), 1, []byte("trip/b.jpg"))
	})
}

// Requirement "Folders of native clients", scenario "New subfolder".
func TestScenarioFolderNewSubfolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "a.jpg")
		write(t, f.path("new/c.jpg"), "c")
		f.expectOffers("new/c.jpg")
	})
}

// Requirement "Changed and removed files in a folder", scenario "Edited after
// the offer".
func TestScenarioFolderFileEditedAfterTheOffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "a.jpg", "b.jpg")
		old := f.items["a.jpg"]
		write(t, f.path("a.jpg"), "longer content")
		events := f.takeItems()
		again := f.items["a.jpg"]
		if again.ID == old.ID || again.AddedID != f.addedID || again.Size != 14 {
			t.Errorf("offered again as %+v, before %+v", again, old)
		}
		if want := []Event{OwnItemRemoved{ID: old.ID, AddedID: f.addedID}, again}; !slices.Equal(events, want) {
			t.Errorf("events %+v, want %+v", events, want)
		}
		messages := f.peer.take()
		if len(messages) != 2 || messages[0] != (Withdraw{ID: old.ID}) {
			t.Fatalf("received %+v", messages)
		}
		if offer := only[FileOffer](t, messages[1:]); offer.ID != again.ID || offer.Size != 14 {
			t.Errorf("received %+v", offer)
		}
	})
}

// Requirement "Changed and removed files in a folder", scenario "Edited after
// it was sent". The old item stays for the peer that may have it, and leaves the
// list when another one would get it.
func TestScenarioFolderFileEditedAfterItWasSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "delivered", "sent")
		delivered, sent := f.items["delivered"], f.items["sent"]
		f.sendFile("delivered", 1)
		f.peer.tell(Ack{ID: delivered.ID})
		f.sendFile("sent", 2)
		write(t, f.path("delivered"), "longer content")
		write(t, f.path("sent"), "longer content")
		f.expectOffers("delivered", "sent")
		f.peer.lose()
		f.takeEvents()

		f.peer = f.handshake()
		messages := f.peer.take()
		expectNames(t, messages, "delivered", "sent", "sent")
		for i, offer := range pick[FileOffer](messages) {
			if old := i == 0; old != (offer.ID == sent.ID) || old != (offer.Size == sent.Size) {
				t.Errorf("offer %d is %+v", i, offer)
			}
		}
		f.expectEvents()
		f.peer.lose()

		f.peer = f.handshakeWith(otherDevice())
		expectNames(t, f.peer.take(), "delivered", "sent")
		f.expectEvents(OwnItemRemoved{ID: delivered.ID, AddedID: f.addedID}, OwnItemRemoved{ID: sent.ID, AddedID: f.addedID})
	})
}

// Requirement "Changed and removed files in a folder", scenario "Removed file",
// and a removed one that was sent.
func TestScenarioFolderFileRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "a.jpg", "b.jpg", "sent.jpg")
		f.sendFile("sent.jpg", 1)
		remove(t, f.path("a.jpg"))
		remove(t, f.path("sent.jpg"))
		if event := only[OwnItemRemoved](t, f.takeItems()); event.ID != f.items["a.jpg"].ID {
			t.Errorf("event %+v", event)
		}
		f.peer.expect(Withdraw{ID: f.items["a.jpg"].ID})
	})
}

// Requirement "Folders of native clients": changes made without a link.
func TestFolderChangesWithoutALink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "changes", "goes", "stays")
		stays := f.items["stays"]
		f.peer.lose()
		write(t, f.path("changes"), "longer content")
		remove(t, f.path("goes"))
		write(t, f.path("sub/comes"), "c")
		f.takeItems()

		f.peer = f.handshake()
		messages := f.peer.take()
		expectNames(t, messages, "changes", "stays", "sub/comes")
		if messages[len(messages)-1] != (OffersEnd{}) {
			t.Errorf("received %+v", messages)
		}
		for _, offer := range pick[FileOffer](messages) {
			if offer.Name == stays.Name && offer.ID != stays.ID || offer.Name == "photos/changes" && offer.Size != 14 {
				t.Errorf("received %+v", offer)
			}
		}
	})
}

// Requirement "Removing own items", scenario "Folder removed".
func TestScenarioFolderRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "a.jpg", "b.jpg", "delivered.jpg")
		f.sendFile("delivered.jpg", 1)
		f.peer.tell(Ack{ID: f.items["delivered.jpg"].ID})
		f.takeEvents()
		f.engine.Remove(f.addedID)
		if removed := pick[OwnItemRemoved](f.takeEvents()); len(removed) != 3 {
			t.Errorf("events %+v", removed)
		}
		f.peer.expect(Withdraw{ID: f.items["a.jpg"].ID}, Withdraw{ID: f.items["b.jpg"].ID}, Withdraw{ID: f.items["delivered.jpg"].ID})
		write(t, f.path("c.jpg"), "c")
		f.expectOffers()
	})
}

// A folder that is removed before or while its files are read.
func TestFolderRemovedEarly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, pollFolders)
		root := tree(t, "a", "b")
		et.engine.Remove(et.engine.AddFolder(root))
		addedID := et.engine.AddFolder(root)
		reading := make(chan struct{})
		et.inLoop(func(e *Engine) { e.lookup <- func() { <-reading } })
		time.Sleep(noticeTime) // the files wait for the lookup worker
		et.engine.Remove(addedID)
		synctest.Wait()
		close(reading)
		et.expectEvents()
	})
}

// Requirement "Removing own items", scenario "One file of a folder removed".
func TestScenarioFolderOneFileRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "a.jpg", "b.jpg")
		f.engine.Remove(f.items["a.jpg"].ID)
		f.peer.expect(Withdraw{ID: f.items["a.jpg"].ID})
		write(t, f.path("a.jpg"), "longer content")
		f.expectOffers()
		remove(t, f.path("a.jpg"))
		f.expectOffers()
		write(t, f.path("a.jpg"), "a new file")
		write(t, f.path("c.jpg"), "c")
		f.expectOffers("c.jpg")
	})
}

// A user removes a file from the list just when it was withdrawn for a change.
func TestFolderChangedFileRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "a.jpg", "b.jpg")
		old := f.items["a.jpg"]
		write(t, f.path("a.jpg"), "longer content")
		var events []Event
		for len(events) == 0 {
			time.Sleep(watchTick)
			events = f.takeEvents()
		}
		if removed := only[OwnItemRemoved](t, events); removed.ID != old.ID {
			t.Fatalf("event %+v", removed)
		}
		f.peer.take()
		f.engine.Remove(old.ID)
		f.expectOffers()
		write(t, f.path("a.jpg"), "third version")
		write(t, f.path("b.jpg"), "longer content")
		f.takeItems()
		expectNames(t, f.peer.take(), "b.jpg")
	})
}

// A user removes the delivered old version of a file from the list.
func TestFolderOldVersionRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "a.jpg")
		old := f.items["a.jpg"]
		f.sendFile("a.jpg", 1)
		f.peer.tell(Ack{ID: old.ID})
		write(t, f.path("a.jpg"), "longer content")
		f.expectOffers("a.jpg")
		f.engine.Remove(old.ID)
		f.expectEvents(OwnItemRemoved{ID: old.ID, AddedID: f.addedID})
		f.peer.expect(Withdraw{ID: old.ID})

		write(t, f.path("a.jpg"), "third version")
		newer := f.items["a.jpg"].ID
		f.takeItems()
		messages := f.peer.take()
		expectNames(t, messages, "a.jpg")
		if messages[0] != (Withdraw{ID: newer}) {
			t.Errorf("received %+v", messages)
		}
	})
}

// Requirement "Own names that are too long", scenario "Deep folder".
func TestScenarioFolderDeep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, pollFolders)
		p := et.handshake()
		p.take()
		names := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}
		segment := strings.Repeat("d", 250)
		deep := strings.Join([]string{segment, segment, segment, segment}, "/") + "/"
		deep += strings.Repeat("x", 1100-len("photos/")-len(deep))
		root := tree(t, append(names, deep)...)
		addedID := et.engine.AddFolder(root)
		time.Sleep(noticeTime)
		events := et.takeEvents()
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatal(err)
		}
		want := AddedProblem{AddedID: addedID, Path: filepath.Join(resolved, deep), Reason: ReasonName}
		if problems := pick[AddedProblem](events); len(problems) != 1 || problems[0] != want {
			t.Errorf("problems %+v, want %+v", problems, want)
		}
		if len(pick[OwnItem](events)) != len(names) || len(events) != len(names)+1 {
			t.Errorf("events %+v", events)
		}
		expectNames(t, p.take(), names...)
	})
}

// Requirement "End of the first offers", scenario "Restarted sender with a
// folder", while another file keeps changing.
func TestScenarioOffersEndAfterTheFolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count = 2000
		et := newEngineTest(t, pollFolders)
		names := make([]string, count)
		for i := range names {
			names[i] = fmt.Sprintf("%d/%d", i%20, i)
		}
		root := tree(t, append(names, "growing")...)
		et.engine.AddFolder(root)
		p := et.handshake()
		p.expect()
		for content := "x"; len(content) < 20; content += "x" {
			write(t, filepath.Join(root, "growing"), content)
			time.Sleep(settleTime / 2)
		}
		messages := p.take()
		if len(messages) != count+1 || messages[count] != (OffersEnd{}) {
			t.Fatalf("%d messages, want %d offers and then offersEnd", len(messages), count)
		}
		expectNames(t, messages, names...)

		// The last file follows without another offersEnd.
		time.Sleep(noticeTime)
		messages = p.take()
		expectNames(t, messages, "growing")
		only[FileOffer](t, messages)
	})
}

// Requirement "End of the first offers": no folder can hold it back forever.
func TestOffersEndWithoutTheFolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, pollFolders)
		removed := et.engine.AddFolder(tree(t, "a"))
		et.engine.AddFolder(tree(t))
		p := et.handshake()
		et.engine.Remove(removed)
		p.expect()
		time.Sleep(noticeTime)
		p.expect(OffersEnd{})
		p.lose()

		// A new link does not wait again, and a folder that comes later does not
		// count.
		p = et.handshake()
		et.engine.AddFolder(tree(t, "b"))
		p.expect(OffersEnd{})
		time.Sleep(noticeTime)
		only[FileOffer](t, p.take())
	})
}

// Requirement "End of the first offers" for a single file that changed while it
// was sent on the link before.
func TestOffersEndAfterAChangedFile(t *testing.T) {
	for name, writes := range map[string]int{"settles": 0, "keeps changing": 10} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				p.take()
				var path string
				item, _ := changeWhileSent(et, p, func(name string) {
					path = name
					write(t, path, "")
				})
				p.lose()
				et.takeEvents()
				p = et.handshake()
				p.expect()
				for size := range writes {
					write(t, path, strings.Repeat("x", size+1))
					time.Sleep(settleTime / 2)
				}
				if writes > 0 {
					p.expect(OffersEnd{})
				}
				time.Sleep(noticeTime)
				again := only[OwnItem](t, et.takeEvents())
				if again.AddedID != item.AddedID || again.Size != int64(writes) {
					t.Errorf("offered again as %+v, before %+v", again, item)
				}
				messages := p.take()
				if offer := only[FileOffer](t, messages[:1]); offer.ID != again.ID {
					t.Errorf("received %+v", offer)
				}
				if writes == 0 {
					only[OffersEnd](t, messages[1:])
				} else if len(messages) != 1 {
					t.Errorf("received %+v", messages)
				}
			})
		})
	}
}

// Requirement "Received files in a watched folder", scenario "Download
// directory is watched", for a folder that is added before the file arrives and
// for one that is added later.
func TestScenarioFolderIsTheDownloadDirectory(t *testing.T) {
	for name, before := range map[string]bool{"added before": true, "added later": false} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				root := tree(t)
				// The client may spell the directory through a symbolic link.
				alias := filepath.Join(t.TempDir(), "downloads")
				symlink(t, root, alias)
				sink := openSink(t, alias)
				et := newEngineTest(t, pollFolders, func(cfg *Config) { cfg.Sink = sink })
				p := et.handshake()
				p.take()
				if before {
					et.engine.AddFolder(root)
					time.Sleep(noticeTime)
				}
				data := []byte("received")
				offerAndPull(et, p, 1, fileOffer("1", "sub/a.jpg", data))
				p.send(1, data, 10)
				p.end(1)
				p.expect(Credit{Bytes: 8}, Ack{ID: repeatID("1")})
				if !before {
					time.Sleep(noticeTime)
					et.engine.AddFolder(root)
				}
				time.Sleep(noticeTime)
				p.expect()

				write(t, filepath.Join(root, "sub/a.jpg"), "edited by the user")
				time.Sleep(noticeTime)
				expectNames(t, p.take(), "sub/a.jpg")
			})
		})
	}
}

// lateSink stores files and returns from the final step only after a delay. The
// engine knows nothing about its type.
type lateSink struct {
	*FileSink
	delay time.Duration
}

func (s lateSink) Finish(id string) (StoredFile, error) {
	file, err := s.FileSink.Finish(id)
	time.Sleep(s.delay)
	return file, err
}

// Requirement "Received files in a watched folder" when the file settles before
// its final step has ended.
func TestFolderSeesAReceivedFileEarly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := tree(t)
		sink := lateSink{openSink(t, root), 3*noticeTime + watchTick/2} // between two ticks
		et := newEngineTest(t, pollFolders, func(cfg *Config) { cfg.Sink = sink })
		p := et.handshake()
		p.take()
		et.engine.AddFolder(root)
		data := []byte("received")
		offerAndPull(et, p, 1, fileOffer("1", "a.jpg", data))
		p.send(1, data, 10)
		p.end(1)
		time.Sleep(2 * noticeTime)
		if len(pick[Ack](p.take())) != 0 {
			t.Fatal("the final step has ended")
		}
		time.Sleep(3 * noticeTime)
		p.expect(Ack{ID: repeatID("1")})
		if items := pick[OwnItem](et.takeEvents()); len(items) != 0 {
			t.Errorf("offered back: %+v", items)
		}
	})
}

// Requirement "Received files in a watched folder" with two engines that watch
// their download directories.
func TestFoldersOfBothEnginesAreDownloadDirectories(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var engines [2]*engineTest
		var roots [2]string
		for i := range engines {
			roots[i] = tree(t)
			sink := openSink(t, roots[i])
			engines[i] = newEngineTest(t, pollFolders, func(cfg *Config) {
				cfg.DeviceID, cfg.Sink, cfg.AutoDownload = fmt.Sprint(i), sink, true
			})
			engines[i].engine.AddFolder(roots[i])
		}
		startPair(t, engines[0], engines[1])
		time.Sleep(noticeTime)
		write(t, filepath.Join(roots[0], "a.jpg"), "from the first")
		write(t, filepath.Join(roots[1], "b.jpg"), "from the second")
		time.Sleep(10 * noticeTime)

		for i, want := range [][]string{{"a.jpg", "photos/b.jpg"}, {"b.jpg", "photos/a.jpg"}} {
			if got := filesBelow(t, roots[i]); !slices.Equal(got, want) {
				t.Errorf("engine %d has %q, want %q", i, got, want)
			}
			events := engines[i].takeEvents()
			if len(pick[OwnItem](events)) != 1 || len(pick[OfferReceived](events)) != 1 {
				t.Errorf("events of engine %d: %+v", i, events)
			}
		}
	})
}

// filesBelow returns the sorted names of the files that a watcher would see.
func filesBelow(t *testing.T, root string) []string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && hidden(entry.Name()):
			return filepath.SkipDir
		case !entry.IsDir():
			name, _ := filepath.Rel(root, path)
			names = append(names, filepath.ToSlash(name))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// Requirement "Removing own items" during the transfer of a file of the folder.
func TestFolderRemovedDuringATransfer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "small")
		write(t, f.path("big"), string(testBytes(2*Window)))
		f.expectOffers("big")
		text := f.addText("still offered")
		f.peer.take()
		f.peer.pull(f.items["big"].ID, 0, 1)
		sent := contentBytes(f.peer.takeFrames())
		if sent == 0 || sent > Window {
			t.Fatalf("%d bytes sent", sent)
		}
		f.takeEvents()
		f.engine.Remove(f.addedID)
		f.peer.expect(Withdraw{ID: f.items["small"].ID}, Withdraw{ID: f.items["big"].ID})
		f.peer.tell(Credit{Bytes: sent})
		if frames := f.peer.takeFrames(); len(frames) != 0 {
			t.Errorf("%d frames after the removal", len(frames))
		}
		f.expectEvents(OwnItemRemoved{ID: f.items["small"].ID, AddedID: f.addedID},
			OwnItemRemoved{ID: f.items["big"].ID, AddedID: f.addedID})
		f.peer.tell(Ack{ID: text.ID})
		f.expectEvents(ownState(text, StateDelivered))
	})
}

func (et *engineTest) addText(text string) OwnItem {
	et.Helper()
	if _, err := et.engine.AddText(text); err != nil {
		et.Fatal(err)
	}
	return only[OwnItem](et.T, et.takeEvents())
}

// Requirement "File changed since its offer" for a file of a folder. The second
// file is back as it was before the watcher looks, so the watcher sees no
// change.
func TestFolderFileChangesWhileItIsSent(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, path string) (undo func()){
		"grows": func(t *testing.T, path string) func() {
			write(t, path, string(testBytes(2*Window+1)))
			return func() {}
		},
		"moved away and back": func(t *testing.T, path string) func() {
			away := filepath.Join(t.TempDir(), "away")
			rename(t, path, away)
			return func() { rename(t, away, path) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := addFolder(t)
				write(t, f.path("big"), string(testBytes(2*Window)))
				f.expectOffers("big")
				item := f.items["big"]
				f.peer.pull(item.ID, 0, 1)
				sent := contentBytes(f.peer.takeFrames())
				undo := change(t, f.path("big"))
				f.peer.tell(Credit{Bytes: sent})
				f.peer.expect(Fail{ID: item.ID, Reason: ReasonChanged, Stream: 1}, Withdraw{ID: item.ID})
				undo()
				f.takeEvents()
				f.expectOffers("big")
				if f.items["big"].ID == item.ID {
					t.Error("offered again with the same identifier")
				}
			})
		})
	}
}

// Two engines on the real clock with fsnotify. The clock of their watchers runs
// faster, so that nothing waits long for the settle time. No goroutine is left.
//
// That no received file goes back needs no waiting time. The files z1 and z2
// come after the received ones: when z1 has arrived, the watcher of its sender
// has seen every file that was there before it, so these files settle before z2
// and would arrive before it. This holds for the received files before z1. A slow
// machine can only hide a file that goes back, and never makes the test fail.
func TestFoldersWithEventsOfTheSystem(t *testing.T) {
	start := time.Now()
	fast := func(c *WatcherConfig) {
		ticker := time.NewTicker(5 * time.Millisecond)
		t.Cleanup(ticker.Stop)
		c.Ticks = ticker.C
		c.Now = func() time.Time { return start.Add(20 * time.Since(start)) }
	}
	roots := [2]string{tree(t, "first"), tree(t)}
	p := newRealPair(t, 0, [2]Sink{openSink(t, roots[0]), openSink(t, roots[1])}, func(cfg *Config) { cfg.watch = fast })
	for i, root := range roots {
		p.engines[i].AddFolder(root)
	}
	// A file appears with all its content, or it could settle while it is empty.
	put := func(engine int, name string) {
		complete := filepath.Join(t.TempDir(), "complete")
		write(t, complete, name)
		path := filepath.Join(roots[engine], name)
		mkdir(t, filepath.Dir(path))
		rename(t, complete, path)
	}
	p.wait(t, 1, 1)
	put(1, "sub/second")
	p.wait(t, 0, 1)
	put(0, "third")
	p.wait(t, 1, 1)
	for _, name := range []string{"z1", "z2"} {
		put(0, name)
		put(1, name)
		p.wait(t, 0, 1)
		p.wait(t, 1, 1)
	}
	p.close()
	for i := range p.done {
		if len(p.done[i]) != 0 {
			t.Errorf("engine %d received more: %+v", i, <-p.done[i])
		}
	}
	if got, want := filesBelow(t, roots[0]), []string{"first", "photos/sub/second", "photos/z1", "photos/z2", "third", "z1", "z2"}; !slices.Equal(got, want) {
		t.Errorf("the first engine has %q, want %q", got, want)
	}
	if got, want := filesBelow(t, roots[1]), []string{"photos/first", "photos/third", "photos/z1", "photos/z2", "sub/second", "z1", "z2"}; !slices.Equal(got, want) {
		t.Errorf("the second engine has %q, want %q", got, want)
	}
}

// Close while the first scan runs, which it waits for, while files settle, and
// with a link.
func TestCloseWithFolders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, wait := range []time.Duration{0, settleTime, noticeTime} {
			scanning, release := make(chan struct{}, 2), make(chan struct{})
			et := newEngineTest(t, pollFolders, func(cfg *Config) {
				if wait > 0 {
					return
				}
				cfg.watch = func(c *WatcherConfig) {
					c.Poll = true
					c.lstat = func(name string) (fs.FileInfo, error) {
						scanning <- struct{}{}
						<-release
						return os.Lstat(name)
					}
				}
			})
			et.handshake()
			et.engine.AddFolder(tree(t, "a", "b/c"))
			et.engine.AddFolder(tree(t, "d"))
			time.Sleep(wait)
			closed := make(chan struct{})
			if wait == 0 {
				<-scanning
				<-scanning
			}
			go func() {
				et.engine.Close()
				close(closed)
			}()
			synctest.Wait()
			if isClosed(closed) != (wait > 0) {
				t.Errorf("after %v: closed is %v", wait, isClosed(closed))
			}
			close(release)
			<-closed
			et.takeEvents()
			time.Sleep(noticeTime)
			et.expectEvents()
		}
	})
}
