package transfer

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// offerOwn adds items to an engine with a link and returns their events. The
// peer has taken the offers.
func offerOwn(et *engineTest, p *scriptPeer, sources ...Source) []OwnItem {
	et.Helper()
	for _, source := range sources {
		et.engine.AddSource(source)
	}
	items := pick[OwnItem](et.takeEvents())
	if len(items) != len(sources) {
		et.Fatalf("%d items added, want %d", len(items), len(sources))
	}
	p.take()
	return items
}

func ownState(item OwnItem, state State) OwnState {
	return OwnState{ID: item.ID, AddedID: item.AddedID, State: state}
}

func ownFailed(item OwnItem, reason string) OwnState {
	return OwnState{ID: item.ID, AddedID: item.AddedID, State: StateFailed, Reason: reason}
}

// Requirement "Pull".
func TestScenarioOfferWithoutAPull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		offerOwn(et, p, newTestSource("a", testBytes(10)))
		time.Sleep(time.Hour) // the clock of the bubble
		if frames := p.takeFrames(); len(frames) != 0 {
			t.Errorf("received %d frames without a pull", len(frames))
		}
	})
}

func TestPulledItem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(200_000)
		item := offerOwn(et, p, newTestSource("a", data))[0]
		p.pull(item.ID, 0, 7)
		frames := p.takeFrames()
		p.expectStream(frames, 7, data)
		for _, f := range frames {
			if len(f.content)+FrameHeaderSize > p.engine.FrameSize() {
				t.Errorf("a frame with %d content bytes", len(f.content))
			}
		}
		et.expectEvents(ownState(item, StateQueued), ownState(item, StateSending), ownState(item, StateSent))
		p.tell(Credit{Bytes: 200_000})
		et.expectEvents() // delivered only after the ack
		p.tell(Ack{ID: item.ID})
		et.expectEvents(ownState(item, StateDelivered))
		p.expect()
	})
}

func TestScenarioPullOfAWithdrawnItem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		item := offerOwn(et, p, newTestSource("a", testBytes(10)))[0]
		et.engine.Remove(item.ID)
		p.expect(Withdraw{ID: item.ID})
		p.pull(item.ID, 0, 1)
		p.expect()
		if frames := p.takeFrames(); len(frames) != 0 {
			t.Errorf("received %d frames of a withdrawn item", len(frames))
		}
	})
}

// deliver makes the peer pull an item of 10 bytes and acknowledge it.
func deliver(et *engineTest, p *scriptPeer, item OwnItem, stream uint32) {
	et.Helper()
	p.pull(item.ID, 0, stream)
	p.expectStream(p.takeFrames(), stream, testBytes(10))
	p.tell(Ack{ID: item.ID})
	et.expectEvents(ownState(item, StateQueued), ownState(item, StateSending), ownState(item, StateSent), ownState(item, StateDelivered))
	p.expect()
}

// A peer that has an item can pull it again.
func TestPullOfADeliveredItem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		item := offerOwn(et, p, newTestSource("a", testBytes(10)))[0]
		deliver(et, p, item, 1)
		deliver(et, p, item, 2)
	})
}

// Requirement "File changed since its offer" for an item that the peer has and
// pulls again.
func TestPullOfADeliveredItemThatChanged(t *testing.T) {
	for name, change := range map[string]func(path string) error{
		"changed": func(path string) error { return os.WriteFile(path, testBytes(11), 0o600) },
		"gone":    os.Remove,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				p.take()
				path := filepath.Join(t.TempDir(), "a")
				if err := os.WriteFile(path, testBytes(10), 0o600); err != nil {
					t.Fatal(err)
				}
				setMTime(t, path)
				et.engine.AddFile(path)
				item := only[OwnItem](t, et.takeEvents())
				p.take()
				deliver(et, p, item, 1)

				if err := change(path); err != nil {
					t.Fatal(err)
				}
				p.pull(item.ID, 0, 2)
				p.expect(Fail{ID: item.ID, Reason: ReasonChanged, Stream: 2}, Withdraw{ID: item.ID})
				et.expectEvents(ownState(item, StateQueued), ownState(item, StateSending),
					ownFailed(item, ReasonChanged), OwnItemRemoved{ID: item.ID, AddedID: item.AddedID})
				if frames := p.takeFrames(); len(frames) != 0 {
					t.Errorf("received %d frames of a changed file", len(frames))
				}
			})
		})
	}
	// The watcher has found the change, and the new version is offered already.
	t.Run("in a folder", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := addFolder(t, "a.jpg")
			old := f.items["a.jpg"]
			f.sendFile("a.jpg", 1)
			f.peer.tell(Ack{ID: old.ID})
			write(t, f.path("a.jpg"), "longer content")
			f.expectOffers("a.jpg")
			f.peer.pull(old.ID, 0, 2)
			f.peer.expect(Fail{ID: old.ID, Reason: ReasonChanged, Stream: 2}, Withdraw{ID: old.ID})
			f.expectOffers()
			f.sendFile("a.jpg", 3)
		})
	})
}

func TestPullAgainstTheProtocol(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		items := offerOwn(et, p, newTestSource("a", testBytes(10)), newTestSource("b", testBytes(10)))
		a, b := items[0], items[1]
		refused := func(item OwnItem, offset int64, stream uint32) {
			t.Helper()
			p.pull(item.ID, offset, stream)
			p.expect(Fail{ID: item.ID, Reason: ReasonProtocol, Stream: stream})
			et.expectEvents(ownFailed(item, ReasonProtocol))
		}
		refused(a, 11, 4)
		refused(a, 0, 4) // not higher than the last one
		refused(a, 0, 3)
		if frames := p.takeFrames(); len(frames) != 0 {
			t.Errorf("received %d frames", len(frames))
		}
		p.pull(a.ID, 10, 5)
		p.expectStream(p.takeFrames(), 5, nil)
		et.takeEvents()
		refused(a, 0, 6) // stream 5 is still open

		// The number of an ignored item counts, and a text cannot be pulled.
		p.pull(repeatID("9"), 0, 8)
		refused(b, 0, 8)
		if _, err := et.engine.AddText("hi"); err != nil {
			t.Fatal(err)
		}
		text := only[OwnItem](t, et.takeEvents())
		p.take()
		p.pull(text.ID, 0, 9)
		p.expect()
	})
}

// Requirement "Resume point": the sender side of "Resumed item" and "All bytes
// held".
func TestScenarioResumedItemIsSentFromItsOffset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(5_100_000)
		item := offerOwn(et, p, newTestSource("a", data))[0]
		p.pull(item.ID, 5_000_000, 4)
		p.expectStream(p.takeFrames(), 4, data[5_000_000:])
		p.tell(Stop{ID: item.ID})
		p.pull(item.ID, int64(len(data)), 5)
		if frames := p.takeFrames(); len(frames) != 1 || len(frames[0].content) != 0 || frames[0].stream != 5 {
			t.Errorf("received %d frames for a complete item, want the end", len(frames))
		}
	})
}

// Requirement "Order of sending".
func TestScenarioPullOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(100_000)
		items := offerOwn(et, p, newTestSource("a", data), newTestSource("b", data), newTestSource("c", data))
		p.tell(
			Pull{Items: []PullItem{{ID: items[1].ID, Stream: 1}, {ID: items[0].ID, Stream: 2}}},
			Pull{Items: []PullItem{{ID: items[2].ID, Stream: 3}}})
		frames := p.takeFrames()
		if !slices.IsSortedFunc(frames, func(a, b testFrame) int { return int(a.stream) - int(b.stream) }) {
			t.Error("the frames of two streams are mixed")
		}
		for stream := range uint32(3) {
			if got, ended := joinStream(frames, stream+1); !ended || !slices.Equal(got, data) {
				t.Errorf("stream %d is not complete", stream+1)
			}
		}
	})
}

// The peer acknowledges each file. One round trip for each would take 50
// seconds. This is the time on the clock of the bubble, the pure waiting for
// the link; TestManySmallFiles measures two engines on a real clock.
func TestScenarioManySmallFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count = 1000
		et := newEngineTest(t)
		p := et.handshake()
		sources := make([]Source, count)
		for i := range sources {
			sources[i] = newTestSource(fmt.Sprint(i), testBytes(1024))
		}
		items := offerOwn(et, p, sources...)
		const trip = 25 * time.Millisecond
		for _, pipe := range []*memPipe{p.engine.ctrl, p.engine.data, p.link.ctrl} {
			pipe.setDelay(trip)
		}
		start := time.Now()
		var pulls []PullItem
		for i, item := range items {
			pulls = append(pulls, PullItem{ID: item.ID, Stream: uint32(i + 1)})
		}
		for _, pull := range SplitPull(pulls) {
			p.tell(pull)
		}
		time.Sleep(2 * trip)
		if frames := p.takeFrames(); len(frames) != 2*count {
			t.Errorf("%d frames after one round trip, want %d", len(frames), 2*count)
		}
		for _, item := range items {
			p.tell(Ack{ID: item.ID})
		}
		time.Sleep(trip)
		delivered := 0
		for _, state := range pick[OwnState](et.takeEvents()) {
			if state.State == StateDelivered {
				delivered++
			}
		}
		if delivered != count || time.Since(start) >= 2*time.Second {
			t.Errorf("%d files delivered in %v", delivered, time.Since(start))
		}
	})
}

// Requirement "Send window", scenarios "Slow receiver" and "Several files in
// the window".
func TestScenarioWindow(t *testing.T) {
	const part = 2 << 20
	for name, sizes := range map[string][]int{
		"slow receiver": {3 * Window},
		"several files": slices.Repeat([]int{part}, 10),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				var sources []Source
				var total int64
				for i, size := range sizes {
					sources = append(sources, newTestSource(fmt.Sprint(i), testBytes(size)))
					total += int64(size)
				}
				for i, item := range offerOwn(et, p, sources...) {
					p.pull(item.ID, 0, uint32(i+1))
				}
				frameContent := int64(p.engine.FrameSize() - FrameHeaderSize)
				got := contentBytes(p.takeFrames())
				if got > Window || got <= Window-frameContent {
					t.Fatalf("%d bytes sent without a credit", got)
				}
				// A credit frees as much as it says, once.
				var credited int64
				for got < total {
					credited += CreditStep
					p.tell(Credit{Bytes: credited}, Credit{Bytes: credited}, Credit{Bytes: credited - 1}, Credit{Bytes: total + 1})
					got += contentBytes(p.takeFrames())
					if got > min(total, credited+Window) || got <= min(total, credited+Window)-frameContent {
						t.Fatalf("%d bytes sent with a credit of %d", got, credited)
					}
				}
			})
		})
	}
}

// pullTwo pulls an item that fills the window and a small one after it.
func pullTwo(et *engineTest, p *scriptPeer, big Source) (first, second OwnItem, sent int64) {
	et.Helper()
	items := offerOwn(et, p, big, newTestSource("small", testBytes(100)))
	p.pull(items[0].ID, 0, 1)
	p.pull(items[1].ID, 0, 2)
	sent = contentBytes(p.takeFrames())
	et.takeEvents()
	return items[0], items[1], sent
}

func TestScenarioStopWithAFullWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		first, second, sent := pullTwo(et, p, newTestSource("big", testBytes(2*Window)))
		p.tell(Stop{ID: first.ID})
		if frames := p.takeFrames(); contentBytes(frames) > Window-sent {
			t.Errorf("%d bytes sent into a full window", contentBytes(frames))
		}
		p.tell(Credit{Bytes: sent})
		et.expectEvents(ownState(first, StateOffered), ownState(second, StateSending), ownState(second, StateSent))
		p.expect()
	})
}

// Requirement "Send window", scenario "Sender ends an item with a full window".
func TestScenarioSenderEndsAnItemWithAFullWindow(t *testing.T) {
	const size = 2 * Window
	frameContent := int64(DefaultFrameSize - FrameHeaderSize)
	full := Window / frameContent * frameContent // what fits in whole frames

	t.Run("withdraw", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et := newEngineTest(t)
			p := et.handshake()
			items := offerOwn(et, p, newTestSource("big", testBytes(size)), newTestSource("next", testBytes(size)))
			p.pull(items[0].ID, 0, 1)
			p.pull(items[1].ID, 0, 2)
			if got := contentBytes(p.takeFrames()); got != full {
				t.Fatalf("%d bytes sent, want %d", got, full)
			}
			et.engine.Remove(items[0].ID)
			p.expect(Withdraw{ID: items[0].ID})
			if frames := p.takeFrames(); len(frames) != 0 {
				t.Errorf("%d frames sent without a credit", len(frames))
			}
			p.tell(Credit{Bytes: 2 * frameContent})
			if frames := p.takeFrames(); len(frames) != 2 || frames[0].stream != 2 {
				t.Errorf("%d frames sent after the credit, want 2 of stream 2", len(frames))
			}
		})
	})
	t.Run("fail", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et := newEngineTest(t)
			p := et.handshake()
			broken := newTestSource("big", testBytes(size))
			broken.failAt, broken.err = full, ErrRead
			items := offerOwn(et, p, broken, newTestSource("next", testBytes(size)))
			p.pull(items[0].ID, 0, 1)
			p.pull(items[1].ID, 0, 2)
			frames := p.takeFrames()
			if got, ended := joinStream(frames, 1); int64(len(got)) != full || ended || contentBytes(frames) != full {
				t.Errorf("%d bytes sent (ended %v), want %d", contentBytes(frames), ended, full)
			}
			p.expect(Fail{ID: items[0].ID, Reason: ReasonRead, Stream: 1})
			p.tell(Credit{Bytes: frameContent})
			if frames := p.takeFrames(); len(frames) != 1 || frames[0].stream != 2 {
				t.Errorf("%d frames sent after the credit, want 1 of stream 2", len(frames))
			}
		})
	})
}

// A frame that was granted and then not sent, because its stream ended while
// the link was full, gives its bytes back to the window.
func TestUnsentFrameLeavesTheWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		p.engine.data.hold()
		p.engine.high, p.engine.low = 100_000, 0
		items := offerOwn(et, p, newTestSource("big", testBytes(Window)), newTestSource("next", testBytes(2*Window)))
		p.pull(items[0].ID, 0, 1)
		synctest.Wait()
		p.tell(Stop{ID: items[0].ID})
		p.pull(items[1].ID, 0, 2)
		synctest.Wait()
		p.engine.data.release()
		if got := contentBytes(p.takeFrames()); got > Window || got <= Window-DefaultFrameSize {
			t.Errorf("%d bytes sent, want a full window", got)
		}
	})
}

// Requirement "Progress of a sent item", scenario "Second item of a link".
func TestScenarioSecondItemOfALink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mib = 1 << 20
		et := newEngineTest(t)
		p := et.handshake()
		items := offerOwn(et, p, newTestSource("a", testBytes(3*mib)), newTestSource("b", testBytes(20*mib)))
		p.pull(items[0].ID, 0, 1)
		p.pull(items[1].ID, 10*mib, 2)
		et.takeEvents()
		progress := func(want ...Progress) {
			t.Helper()
			time.Sleep(progressInterval) // the clock of the bubble
			got := pick[Progress](et.takeEvents())
			slices.SortFunc(got, func(a, b Progress) int { return int(a.Size - b.Size) })
			if !slices.Equal(got, want) {
				t.Errorf("progress %+v, want %+v", got, want)
			}
		}
		a := Progress{ID: items[0].ID, Own: true, Bytes: 3 * mib, Size: 3 * mib}
		b := Progress{ID: items[1].ID, Own: true, Bytes: 11 * mib, Size: 20 * mib}
		p.tell(Credit{Bytes: 4 * mib})
		progress(a, b) // the second one includes its offset
		// Several credits within the interval make one event.
		p.tell(Credit{Bytes: 5 * mib}, Credit{Bytes: 6 * mib})
		a.Bytes, b.Bytes = 3*mib, 13*mib
		progress(b)
		p.tell(Credit{Bytes: 7 * mib}, Ack{ID: items[0].ID}, Stop{ID: items[1].ID})
		progress()
	})
}

// Requirement "Failure of an item", scenario "Source cannot be read".
func TestScenarioSourceCannotBeRead(t *testing.T) {
	for name, failAt := range map[string]int64{"at the start": 0, "later": 150_000} {
		for _, tt := range []struct {
			err    error
			reason string
		}{{ErrRead, ReasonRead}, {fmt.Errorf("%w: a", ErrChanged), ReasonChanged}} {
			t.Run(name+" "+tt.reason, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					et := newEngineTest(t)
					p := et.handshake()
					broken := newTestSource("a", testBytes(200_000))
					broken.failAt, broken.err = failAt, tt.err
					data := testBytes(100)
					items := offerOwn(et, p, broken, newTestSource("b", data))
					p.pull(items[0].ID, 0, 1)
					p.pull(items[1].ID, 0, 2)
					frames := p.takeFrames()
					if _, ended := joinStream(frames, 1); ended {
						t.Error("the failed stream has an end")
					}
					if got, ended := joinStream(frames, 2); !ended || !slices.Equal(got, data) {
						t.Error("the next item is not complete")
					}
					want := []Message{Fail{ID: items[0].ID, Reason: tt.reason, Stream: 1}}
					if tt.reason == ReasonChanged {
						want = append(want, Withdraw{ID: items[0].ID})
					}
					p.expect(want...)
					states := pick[OwnState](et.takeEvents())
					if !slices.Contains(states, ownFailed(items[0], tt.reason)) || !slices.Contains(states, ownState(items[1], StateSent)) {
						t.Errorf("events %+v", states)
					}
				})
			})
		}
	}
}

// An incoming fail ends the stream it names. It can also come without one.
func TestFailOfTheReceiver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		item := offerOwn(et, p, newTestSource("a", testBytes(10)))[0]
		p.pull(item.ID, 0, 2)
		et.takeEvents()
		p.tell(Fail{ID: item.ID, Reason: ReasonSpace, Stream: 1})
		et.expectEvents()
		p.tell(Fail{ID: item.ID, Reason: "somethingNew", Stream: 2})
		et.expectEvents(ownFailed(item, ReasonUnknown))
		p.pull(item.ID, 0, 3)
		p.expectStream(p.takeFrames()[2:], 3, testBytes(10))
		et.takeEvents()
		p.tell(Fail{ID: item.ID, Reason: ReasonInUse})
		et.expectEvents(ownFailed(item, ReasonInUse))
	})
}

// A lost link leads the pulled items back to the start, also while a frame
// waits for the link or the window.
func TestSendingOnALostLink(t *testing.T) {
	for name, high := range map[string]int{"full link": 100_000, "full window": 3 * Window} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				p.engine.high = high
				p.engine.data.hold()
				items := offerOwn(et, p, newTestSource("a", testBytes(2*Window)), newTestSource("b", testBytes(10)))
				p.pull(items[0].ID, 0, 1)
				p.pull(items[1].ID, 0, 2)
				et.takeEvents()
				p.link.Close()
				p.expectServed(ErrLinkLost)
				et.expectEvents(ownState(items[0], StateOffered), ownState(items[1], StateOffered))

				// The next link has its own streams and its own window.
				p = et.handshake()
				p.take()
				p.pull(items[1].ID, 0, 1)
				p.expectStream(p.takeFrames(), 1, testBytes(10))
			})
		})
	}
}
