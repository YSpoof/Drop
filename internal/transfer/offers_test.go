package transfer

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// testSource is a Source in memory.
type testSource struct {
	content Content
	data    []byte
	failAt  int64 // reading fails here with err, when err is set
	err     error
}

func newTestSource(name string, data []byte) *testSource {
	c := contentOf(name, data)
	c.DeviceID = ""
	return &testSource{content: c, data: data}
}

func (s *testSource) Content() Content { return s.content }

func (s *testSource) Open(offset int64) (io.ReadCloser, error) {
	if s.err == nil {
		return io.NopCloser(bytes.NewReader(s.data[offset:])), nil
	}
	if s.failAt <= offset {
		return nil, s.err
	}
	return io.NopCloser(io.MultiReader(bytes.NewReader(s.data[offset:s.failAt]), failingReader{s.err})), nil
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

// Requirement "File offers", scenarios "Single file" and "Empty file".
func TestScenarioFileOffers(t *testing.T) {
	for name, tt := range map[string]struct {
		size int
		head string
	}{
		"report.pdf": {100_000, hashOf(testBytes(100_000)[:65_536])},
		"empty.txt":  {0, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(path, testBytes(tt.size), 0o600); err != nil {
				t.Fatal(err)
			}
			setMTime(t, path)
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				p.take()
				addedID := et.engine.AddFile(path)
				item := only[OwnItem](t, et.takeEvents())
				if want := (OwnItem{ID: item.ID, AddedID: addedID, Kind: KindFile, Name: name, Size: int64(tt.size)}); item != want {
					t.Errorf("event %+v, want %+v", item, want)
				}
				p.expect(FileOffer{ID: item.ID, Name: name, Size: int64(tt.size), MTime: oldMTime, Head: tt.head})
			})
		})
	}
}

func TestAddedProblem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		for _, path := range []string{t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
			addedID := et.engine.AddFile(path)
			et.expectEvents(AddedProblem{AddedID: addedID, Path: path, Reason: ReasonRead})
		}
	})
}

// Requirement "Item identifiers", scenario "Both sides offer".
func TestScenarioBothSidesOffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		own := et.addSource(newTestSource("own", testBytes(10)))
		p := et.handshake()
		p.tell(fileOffer("1", "theirs", testBytes(10)))
		offer := only[OfferReceived](t, et.takeEvents())
		if !isID(own.ID) || own.ID == offer.ID {
			t.Errorf("own item %q, offer %q", own.ID, offer.ID)
		}
		// An offer with a used identifier is ignored.
		p.take()
		again, stolen := fileOffer("1", "again", nil), fileOffer("2", "stolen", nil)
		stolen.ID = own.ID
		p.tell(again, stolen)
		p.expect()
		et.expectEvents()
	})
}

// Requirement "Text items".
func TestScenarioTextIsDelivered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const text = "https://example.com"
		et := newEngineTest(t)
		p := et.handshake()
		p.take()

		addedID, err := et.engine.AddText(text + "\x1b\x00")
		if err != nil {
			t.Fatal(err)
		}
		item := only[OwnItem](t, et.takeEvents())
		if want := (OwnItem{ID: item.ID, AddedID: addedID, Kind: KindText, Text: text}); item != want {
			t.Errorf("event %+v, want %+v", item, want)
		}
		p.expect(TextOffer{ID: item.ID, Text: text})
		p.tell(Ack{ID: item.ID})
		et.expectEvents(OwnState{ID: item.ID, AddedID: addedID, State: StateDelivered})

		id := repeatID("1")
		p.tell(TextOffer{ID: id, Text: text})
		p.expect(Ack{ID: id})
		et.expectEvents(OfferReceived{ID: id, Kind: KindText, Text: text}, ReceivedState{ID: id, State: StateDone})
		// Withdrawing a finished item has no effect.
		p.tell(Withdraw{ID: id})
		et.expectEvents()
	})
}

func TestScenarioTextTooLong(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		for _, text := range []string{strings.Repeat("a", 20_000), "", "\x00"} {
			if _, err := et.engine.AddText(text); !errors.Is(err, ErrTextSize) {
				t.Errorf("AddText with %d bytes: %v", len(text), err)
			}
		}
		et.expectEvents()
		p.expect()
	})
}

// Requirement "End of the first offers".
func TestScenarioNothingToOffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.connect()
		p.tell(peerHello("a"), OffersEnd{})
		if messages := p.take(); len(messages) != 2 || messages[1] != (OffersEnd{}) {
			t.Errorf("received %+v", messages)
		}
		// Later offers come without another offersEnd.
		item := et.addSource(newTestSource("a", nil))
		if offer := only[FileOffer](t, p.take()); offer.ID != item.ID {
			t.Errorf("received %+v", offer)
		}
	})
}

// Files that were added before the link count, also when they are still read.
func TestOffersEndAfterAddedFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		reading := make(chan struct{})
		et.engine.add("", func() (*ownItem, error) {
			<-reading
			source := newTestSource("slow", nil)
			return &ownItem{source: source, content: source.content}, nil
		})
		p := et.handshake()
		p.expect()
		close(reading)
		messages := p.take()
		if len(messages) != 2 || len(pick[FileOffer](messages)) != 1 || messages[1] != (OffersEnd{}) {
			t.Errorf("received %+v", messages)
		}
	})
}

// Requirement "Withdrawing an offer".
func TestScenarioWithdrawnBeforeAPull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		offer := fileOffer("1", "a.bin", testBytes(10))
		et.sink.hold(contentFrom(offer), testBytes(4))
		p.tell(offer)
		et.expectEvents(OfferReceived{ID: offer.ID, Kind: KindFile, Name: "a.bin", Size: 10, Held: 4})
		p.tell(Withdraw{ID: offer.ID})
		et.expectEvents(OfferRemoved{ID: offer.ID})
		if held := et.sink.Held(contentFrom(offer)); held != 0 {
			t.Errorf("%d bytes held after the withdraw", held)
		}

		// The other direction.
		p.take()
		item := et.addSource(newTestSource("b.bin", nil))
		p.take()
		et.engine.Remove(item.ID)
		et.expectEvents(OwnItemRemoved{ID: item.ID, AddedID: item.AddedID})
		p.expect(Withdraw{ID: item.ID})
		p.tell(Ack{ID: item.ID})
		et.expectEvents()
	})
}

func TestRemove(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		reading := make(chan struct{})
		addedID := et.engine.add("", func() (*ownItem, error) {
			<-reading
			return &ownItem{text: "removed while it was read"}, nil
		})
		et.engine.Remove(addedID)
		synctest.Wait()
		close(reading)
		et.expectEvents()

		item := et.addSource(newTestSource("a", nil))
		et.engine.Remove(item.AddedID)
		et.expectEvents(OwnItemRemoved{ID: item.ID, AddedID: item.AddedID})
		p := et.handshake()
		p.expect(OffersEnd{})

	})
}

// Requirement "Withdrawing an offer": the peer learns of every removed item that
// was offered on its link, whatever became of it.
func TestScenarioRemovedAfterItWasOffered(t *testing.T) {
	for state, answer := range map[State]func(id string) []Message{
		StateSent:      func(string) []Message { return nil },
		StateDelivered: func(id string) []Message { return []Message{Ack{ID: id}} },
		StateDeclined:  func(id string) []Message { return []Message{Decline{ID: id}} },
		StateFailed:    func(id string) []Message { return []Message{Fail{ID: id, Reason: ReasonSpace, Stream: 1}} },
	} {
		t.Run(string(state), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				item := offerOwn(et, p, newTestSource("a", testBytes(10)))[0]
				p.pull(item.ID, 0, 1)
				p.expectStream(p.takeFrames(), 1, testBytes(10))
				p.tell(answer(item.ID)...)
				if events := pick[OwnState](et.takeEvents()); events[len(events)-1].State != state {
					t.Fatalf("events %+v, want %s at the end", events, state)
				}
				et.engine.Remove(item.ID)
				et.expectEvents(OwnItemRemoved{ID: item.ID, AddedID: item.AddedID})
				p.expect(Withdraw{ID: item.ID})

				p.pull(item.ID, 0, 2)
				p.expect()
				et.expectEvents()
				if frames := p.takeFrames(); len(frames) != 0 {
					t.Errorf("received %d frames of a removed item", len(frames))
				}
			})
		})
	}
	t.Run("delivered text", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et := newEngineTest(t)
			p := et.handshake()
			if _, err := et.engine.AddText("hi"); err != nil {
				t.Fatal(err)
			}
			item := only[OwnItem](t, et.takeEvents())
			p.take()
			p.tell(Ack{ID: item.ID})
			synctest.Wait()
			et.engine.Remove(item.ID)
			p.expect(Withdraw{ID: item.ID})
		})
	})
}

// A returned peer does not get the answered items again, so it learns nothing of
// their end. A restarted one gets them.
func TestRemovedItemThatThisLinkDidNotOffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		items := offerOwn(et, p, newTestSource("a", nil), newTestSource("b", nil), newTestSource("c", nil))
		p.tell(Ack{ID: items[0].ID}, Decline{ID: items[1].ID}, Ack{ID: items[2].ID})
		synctest.Wait()
		p.lose()

		p = et.handshake()
		p.expect(OffersEnd{})
		et.engine.Remove(items[0].ID)
		et.engine.Remove(items[1].ID)
		p.expect()
		p.lose()

		p = et.handshakeWith(peerHello("b"))
		if offer := only[FileOffer](t, p.take()[:1]); offer.ID != items[2].ID {
			t.Errorf("received %+v", offer)
		}
		p.tell(Ack{ID: items[2].ID})
		synctest.Wait()
		et.engine.Remove(items[2].ID)
		p.expect(Withdraw{ID: items[2].ID})
	})
}

// Requirement "Rejected names" at the engine; names_test.go has all rules.
func TestRejectedName(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		p.tell(fileOffer("1", "../../.bashrc", nil), fileOffer("2", ".zshenv", nil))
		p.expect(Fail{ID: repeatID("1"), Reason: ReasonName})
		if offer := only[OfferReceived](t, et.takeEvents()); offer.Name != "_zshenv" {
			t.Errorf("shown as %q", offer.Name)
		}
	})
}

// An offer whose file is stored is answered in the order of the offers.
func TestOfferOfAStoredFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		offer := fileOffer("1", "a.bin", testBytes(10))
		c := contentFrom(offer)
		et.sink.stored[c] = StoredFile{Name: "a (1).bin", Size: 10}
		p.tell(offer)
		p.expect(Ack{ID: offer.ID})
		et.expectEvents(
			OfferReceived{ID: offer.ID, Kind: KindFile, Name: "a.bin", Size: 10},
			ReceivedState{ID: offer.ID, State: StateDone, SavedAs: "a (1).bin"})
	})
}

func TestOffersPauseWithAFullControlChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count = 200
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		p.engine.ctrl.hold()
		for range count {
			if _, err := et.engine.AddText(strings.Repeat("a", MaxTextSize)); err != nil {
				t.Fatal(err)
			}
		}
		et.takeEvents()
		if got := p.engine.ControlBuffered(); got <= busyControlBuffer || got > busyControlBuffer+MaxControlSize {
			t.Errorf("%d bytes buffered", got)
		}
		// Other messages do not wait.
		before := p.engine.ControlBuffered()
		p.tell(TextOffer{ID: repeatID("1"), Text: "hi"})
		synctest.Wait()
		if p.engine.ControlBuffered() == before {
			t.Error("the ack waits behind the offers")
		}
		p.engine.ctrl.release()
		time.Sleep(time.Second) // the clock of the bubble, for the pauses
		if got := len(pick[TextOffer](p.take())); got != count {
			t.Errorf("received %d offers, want %d", got, count)
		}
	})
}

// Requirement "Own names that are too long" for a single file.
func TestOwnNameTooLong(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		long := strings.Repeat("a", maxNameBytes+1)
		addedID := et.engine.AddSource(newTestSource(long, nil))
		et.expectEvents(AddedProblem{AddedID: addedID, Path: long, Reason: ReasonName})
		p.expect()

		longest := et.addSource(newTestSource(long[1:], nil))
		if offer := only[FileOffer](t, p.take()); offer.ID != longest.ID || offer.Name != long[1:] {
			t.Errorf("received %+v", offer)
		}
	})
}
