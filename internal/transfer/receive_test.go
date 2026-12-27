package transfer

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// offerAndPull offers files to the engine, whose user pulls them in this
// order. It checks the pull and drops the events.
func offerAndPull(et *engineTest, p *scriptPeer, firstStream uint32, offers ...FileOffer) {
	et.Helper()
	var ids []string
	var want Pull
	p.take()
	for i, offer := range offers {
		p.tell(offer)
		ids = append(ids, offer.ID)
		want.Items = append(want.Items, PullItem{
			ID: offer.ID, Offset: et.sink.Held(contentFrom(offer)), Stream: firstStream + uint32(i),
		})
	}
	synctest.Wait()
	et.engine.Pull(ids...)
	p.expect(want)
	et.takeEvents()
}

func received(id string, state State) ReceivedState {
	return ReceivedState{ID: repeatID(id), State: state}
}

func receivedFailed(id, reason string) ReceivedState {
	return ReceivedState{ID: repeatID(id), State: StateFailed, Reason: reason}
}

func (et *engineTest) expectFile(name string, want []byte) {
	et.Helper()
	if got, ok := et.sink.file(name); !ok || !bytes.Equal(got, want) {
		et.Errorf("file %q has %d bytes (exists %v), want %d", name, len(got), ok, len(want))
	}
}

// lastCredit returns the last credit among messages, and checks that each one
// is higher than the one before.
func lastCredit(t *testing.T, messages []Message) int64 {
	t.Helper()
	var last int64
	for _, credit := range pick[Credit](messages) {
		if credit.Bytes <= last {
			t.Errorf("credit %d after %d", credit.Bytes, last)
		}
		last = credit.Bytes
	}
	return last
}

// Requirement "Stream numbers".
func TestScenarioSameItemTwice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(10)
		offerAndPull(et, p, 1, fileOffer("1", "a", data), fileOffer("2", "b", data), fileOffer("3", "c", data))
		et.engine.Pull(repeatID("3")) // it has an open stream
		p.expect()
		et.engine.Stop(repeatID("3"))
		et.engine.Pull(repeatID("3"))
		p.expect(Stop{ID: repeatID("3")}, Pull{Items: []PullItem{{ID: repeatID("3"), Stream: 4}}})
	})
}

func TestScenarioNewLink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		var offers []FileOffer
		for i := range 12 {
			offers = append(offers, fileOffer(fmt.Sprintf("%x", i), fmt.Sprint(i), testBytes(10)))
		}
		offerAndPull(et, p, 1, offers...)
		p.link.Close()
		p.expectServed(ErrLinkLost)
		offerAndPull(et, et.handshake(), 1, fileOffer("e", "new", testBytes(10)))
	})
}

// Requirement "Frames of closed streams".
func TestScenarioLateFramesOfAStoppedItem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		first, second := testBytes(1000), bytes.Repeat([]byte("b"), 1000)
		offerAndPull(et, p, 1, fileOffer("1", "a", first), fileOffer("2", "b", second))
		et.engine.Stop(repeatID("1"))
		p.take()
		p.send(1, first, 300)
		p.end(1)
		p.send(2, second, 300)
		p.end(2)
		messages := p.take()
		if got := lastCredit(t, messages); got != 2000 {
			t.Errorf("last credit %d, want 2000", got)
		}
		if acks := pick[Ack](messages); !slices.Equal(acks, []Ack{{ID: repeatID("2")}}) {
			t.Errorf("acks %+v", acks)
		}
		et.expectFile("b", second)
		if et.sink.fileCount() != 1 {
			t.Error("the stopped item was stored")
		}
	})
}

func TestScenarioUnknownStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		p.send(99, testBytes(1000), 1000)
		p.end(99)
		p.link.SendFrame(t.Context(), []byte{1, 2, 3}) // too short for a frame
		p.expect(Credit{Bytes: 1000})
		et.expectEvents()
	})
}

// Requirement "Credit".
func TestScenarioCreditOfAResumedItem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(5_000_000 + 2*CreditStep)
		offer := fileOffer("1", "a", data)
		et.sink.hold(contentFrom(offer), data[:5_000_000])
		offerAndPull(et, p, 1, offer)
		p.send(1, data[5_000_000:][:CreditStep], CreditStep/8)
		if got := lastCredit(t, p.take()); got != 1_048_576 {
			t.Errorf("last credit %d, want 1048576", got)
		}
	})
}

func TestScenarioCreditOfTwoItems(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		offerAndPull(et, p, 1, fileOffer("1", "a", testBytes(300)), fileOffer("2", "b", testBytes(1000)))
		p.send(1, testBytes(300), 300)
		p.end(1)
		et.engine.Stop(repeatID("2"))
		p.send(2, testBytes(200), 100)
		if got := lastCredit(t, p.take()); got != 500 {
			t.Errorf("last credit %d, want 500", got)
		}
	})
}

func TestScenarioBytesNotStoredYet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const part = 128 << 10
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(4 << 20)
		offerAndPull(et, p, 1, fileOffer("1", "a", data))
		et.sink.writes.close()
		p.send(1, data, part)
		p.end(1)
		p.expect()
		et.sink.writes.pass(CreditStep / part)
		p.expect(Credit{Bytes: CreditStep})
		et.sink.writes.open()
		if got := lastCredit(t, p.take()); got != 4<<20 {
			t.Errorf("last credit %d, want all", got)
		}
		et.expectFile("a", data)
	})
}

// Requirement "Window overrun".
func TestScenarioSenderIgnoresTheWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const total = 20 << 20
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(total)
		offerAndPull(et, p, 1, fileOffer("1", "a", data))
		et.sink.writes.close()
		p.send(1, data, 200_000)
		messages := p.take()
		if fails := pick[Fail](messages); !slices.Equal(fails, []Fail{{ID: repeatID("1"), Reason: ReasonProtocol, Stream: 1}}) {
			t.Errorf("received %+v", fails)
		}
		held := make(chan int64, 1)
		et.engine.do(func() { held <- et.engine.conn.arrived - et.engine.conn.disposed })
		if got := <-held; got > Window || got <= Window-200_000 {
			t.Errorf("the receiver holds %d bytes", got)
		}
		if got := total - lastCredit(t, messages); got >= Window+CreditStep {
			t.Errorf("%d bytes without a credit", got)
		}
		et.expectEvents(received("1", StateReceiving), receivedFailed("1", ReasonProtocol))
		et.sink.writes.open()
		if got := lastCredit(t, p.take()); got != total {
			t.Errorf("last credit %d, want all", got)
		}
	})
}

// Requirement "Completion".
func TestScenarioCompleteFile(t *testing.T) {
	for name, size := range map[string]int{"file": 1000, "empty file": 0} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				data := testBytes(size)
				offerAndPull(et, p, 1, fileOffer("1", "a", data))
				p.send(1, data, 1000)
				p.take()
				et.takeEvents()
				p.end(1)
				p.expect(Ack{ID: repeatID("1")})
				et.expectEvents(ReceivedState{ID: repeatID("1"), State: StateDone, SavedAs: "a"})
				et.expectFile("a", data)
				et.engine.Pull(repeatID("1")) // finished
				p.expect()
			})
		})
	}
}

func TestScenarioMissingBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		offer := fileOffer("1", "a", testBytes(1000))
		offerAndPull(et, p, 1, offer)
		p.send(1, testBytes(900), 900)
		p.take()
		p.end(1)
		p.expect(Fail{ID: offer.ID, Reason: ReasonSize, Stream: 1})
		et.expectEvents(received("1", StateReceiving), receivedFailed("1", ReasonSize))
		if et.sink.fileCount() != 0 || et.sink.Held(contentFrom(offer)) != 0 {
			t.Error("an item without all its bytes was kept")
		}
	})
}

// Requirement "Size limit of a received item".
func TestScenarioSenderSendsTooMuch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		offer := fileOffer("1", "a", testBytes(1000))
		offerAndPull(et, p, 1, offer)
		p.send(1, testBytes(1200), 400)
		p.end(1)
		messages := p.take()
		if fails := pick[Fail](messages); !slices.Equal(fails, []Fail{{ID: offer.ID, Reason: ReasonSize, Stream: 1}}) {
			t.Errorf("received %+v", messages)
		}
		if got := lastCredit(t, messages); got != 1200 {
			t.Errorf("last credit %d, want 1200", got)
		}
		if et.sink.fileCount() != 0 || et.sink.Held(contentFrom(offer)) != 0 {
			t.Error("an item with too many bytes was kept")
		}
	})
}

// Content that follows the end of its stream is dropped.
func TestFramesAfterTheEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		offerAndPull(et, p, 1, fileOffer("1", "a", testBytes(10)))
		et.sink.finishes.close()
		p.send(1, testBytes(10), 10)
		p.end(1)
		p.send(1, testBytes(5), 5)
		p.end(1)
		if got := lastCredit(t, p.take()); got != 15 {
			t.Errorf("last credit %d, want 15", got)
		}
		et.sink.finishes.open()
		p.expect(Ack{ID: repeatID("1")})
		et.expectFile("a", testBytes(10))
	})
}

// Requirement "Resume point": the receiver side.
func TestScenarioResumePoint(t *testing.T) {
	data := testBytes(5_100_000)
	for name, tt := range map[string]struct {
		held   int
		change bool // of the first bytes
		offset int64
	}{
		"resumed item":        {held: 5_000_000, offset: 5_000_000},
		"changed first bytes": {held: 5_000_000, change: true},
		"all bytes held":      {held: len(data), offset: int64(len(data))},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				p.take()
				data := bytes.Clone(data)
				et.sink.hold(contentFrom(fileOffer("1", "a", data)), data[:tt.held])
				if tt.change {
					data[0]++
				}
				offer := fileOffer("1", "a", data)
				p.tell(offer)
				if event := only[OfferReceived](t, et.takeEvents()); event.Held != tt.offset {
					t.Errorf("%d bytes held, want %d", event.Held, tt.offset)
				}
				et.engine.Pull(offer.ID)
				p.expect(Pull{Items: []PullItem{{ID: offer.ID, Offset: tt.offset, Stream: 1}}})
				p.send(1, data[tt.offset:], 200_000)
				p.end(1)
				p.take()
				et.expectFile("a", data)
			})
		})
	}
}

// Requirement "Stop by the receiver", scenario "Continue later", on a real
// disk.
func TestScenarioContinueLater(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		const stored = 30 << 20
		sink := openSink(t, dir)
		et := newEngineTest(t, func(cfg *Config) { cfg.Sink = sink })
		p := et.handshake()
		data := testBytes(stored + 1<<20)
		offer := fileOffer("1", "a", data)
		offerAndPull(et, p, 1, offer)
		for part := range slices.Chunk(data[:stored], Window) {
			p.send(1, part, 250_000)
			synctest.Wait() // for the credit
		}
		if got := lastCredit(t, p.take()); got != stored {
			t.Fatalf("last credit %d", got)
		}
		et.engine.Stop(offer.ID)
		p.expect(Stop{ID: offer.ID})
		if events := et.takeEvents(); events[len(events)-1] != received("1", StateAvailable) {
			t.Errorf("events %+v", events)
		}
		et.engine.Pull(offer.ID)
		p.expect(Pull{Items: []PullItem{{ID: offer.ID, Offset: stored, Stream: 2}}})
		p.send(2, data[stored:], 250_000)
		p.end(2)
		p.take()
		expectContent(t, sink, "a", data)
	})
}

// An item that is stopped before its pull was sent needs no message.
func TestStopBeforeThePull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		offerAndPull(et, p, 1, fileOffer("1", "a", testBytes(10)))
		p.tell(fileOffer("2", "b", testBytes(10)))
		et.takeEvents()
		et.sink.writes.close() // the opening of b waits behind this write
		p.send(1, testBytes(5), 5)
		synctest.Wait()
		et.engine.Pull(repeatID("2"))
		et.engine.Stop(repeatID("2"))
		et.expectEvents(received("1", StateReceiving), received("2", StatePulled), received("2", StateAvailable))
		et.sink.writes.open()
		p.expect(Credit{Bytes: 5})
		if got := et.sink.openItems(); got != 1 {
			t.Errorf("%d items open, want 1", got)
		}
		et.engine.Pull(repeatID("2"))
		p.expect(Pull{Items: []PullItem{{ID: repeatID("2"), Stream: 2}}})
	})
}

// Requirement "Failure of an item", scenario "Disk full".
func TestScenarioDiskFull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		const part = smallContent
		data := testBytes(10 * part)
		offer := fileOffer("1", "a", data)
		offerAndPull(et, p, 1, offer)
		et.sink.failWrites(6*part, fmt.Errorf("%w: quota", ErrSpace))
		et.sink.writes.close()
		p.send(1, data, part) // all frames wait when the disk gets full
		p.end(1)
		et.sink.writes.open()
		messages := p.take()
		if fails := pick[Fail](messages); !slices.Equal(fails, []Fail{{ID: offer.ID, Reason: ReasonSpace, Stream: 1}}) {
			t.Errorf("received %+v", messages)
		}
		if got := lastCredit(t, messages); got != 10*part {
			t.Errorf("last credit %d, want %d", got, 10*part)
		}
		et.expectEvents(received("1", StateReceiving), receivedFailed("1", ReasonSpace))

		et.sink.failWrites(0, nil)
		et.engine.Pull(offer.ID)
		p.expect(Pull{Items: []PullItem{{ID: offer.ID, Offset: 6 * part, Stream: 2}}})
		p.send(2, data[6*part:], part)
		p.end(2)
		p.take()
		et.expectFile("a", data)
	})
}

// Requirement "Failure of an item", scenario "Source cannot be read", at the
// receiver.
func TestFailOfTheSender(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		offer := fileOffer("1", "a", testBytes(1000))
		offerAndPull(et, p, 1, offer)
		p.send(1, testBytes(400), 400)
		p.take()
		p.tell(Fail{ID: offer.ID, Reason: ReasonRead, Stream: 1})
		et.expectEvents(received("1", StateReceiving), receivedFailed("1", ReasonRead))
		p.expect()
		et.engine.Pull(offer.ID)
		p.expect(Pull{Items: []PullItem{{ID: offer.ID, Offset: 400, Stream: 2}}})
	})
}

// Requirement "Stream of a failure".
func TestScenarioFailureOfAnEarlierPull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(10)
		offers := []FileOffer{fileOffer("1", "a", data), fileOffer("2", "b", data), fileOffer("3", "c", data), fileOffer("4", "d", data)}
		offerAndPull(et, p, 1, offers...)
		et.engine.Stop(offers[2].ID)
		et.engine.Pull(offers[2].ID)
		p.expect(Stop{ID: offers[2].ID}, Pull{Items: []PullItem{{ID: offers[2].ID, Stream: 5}}})
		et.takeEvents()
		p.tell(
			Fail{ID: offers[2].ID, Reason: ReasonRead, Stream: 3},
			Fail{ID: offers[2].ID, Reason: ReasonRead},            // a sender must name the stream
			Fail{ID: offers[2].ID, Reason: ReasonRead, Stream: 1}) // the stream of another item
		et.expectEvents()
		p.send(5, data, 10)
		p.end(5)
		p.expect(Credit{Bytes: 10}, Ack{ID: offers[2].ID})
	})
}

// Requirement "Partial files in use" at the engine.
func TestItemInUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		offer := fileOffer("1", "a", testBytes(10))
		p.tell(offer)
		et.takeEvents()
		et.sink.failOpen(ErrInUse)
		et.engine.Pull(offer.ID)
		p.expect(Fail{ID: offer.ID, Reason: ReasonInUse})
		et.expectEvents(received("1", StatePulled), receivedFailed("1", ReasonInUse))

		// Another program can also take the lock before the first frame.
		et.sink.failOpen(nil)
		et.sink.failWrites(0, ErrInUse)
		et.engine.Pull(offer.ID)
		p.expect(Pull{Items: []PullItem{{ID: offer.ID, Stream: 1}}})
		p.send(1, testBytes(10), 10)
		p.expect(Credit{Bytes: 10}, Fail{ID: offer.ID, Reason: ReasonInUse, Stream: 1})
	})
}

// Requirement "Withdrawing an offer", scenario "Withdrawn during the
// transfer", at the receiver. TestScenarioWithdrawnDuringTheTransfer has both
// sides.
func TestWithdrawOfAPulledItem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		offer := fileOffer("1", "a", testBytes(1000))
		offerAndPull(et, p, 1, offer)
		p.send(1, testBytes(400), 400)
		p.take()
		p.tell(Withdraw{ID: offer.ID})
		et.expectEvents(received("1", StateReceiving), OfferRemoved{ID: offer.ID})
		p.send(1, testBytes(100), 100) // was on its way
		p.expect(Credit{Bytes: 500})
		if et.sink.openItems() != 0 || et.sink.Held(contentFrom(offer)) != 0 {
			t.Error("the bytes of a withdrawn item were kept")
		}
	})
}

// Requirement "Withdrawing an offer": a finished item stays finished.
func TestWithdrawOfAFinishedItem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(10)
		offer := fileOffer("1", "a", data)
		offerAndPull(et, p, 1, offer)
		p.send(1, data, 10)
		p.end(1)
		et.expectEvents(received("1", StateReceiving), ReceivedState{ID: offer.ID, State: StateDone, SavedAs: "a"})
		p.take()

		p.tell(Withdraw{ID: offer.ID})
		p.expect()
		et.expectEvents()
		et.expectFile("a", data)
		et.inLoop(func(e *Engine) {
			if item := e.received[offer.ID]; item == nil || item.state != StateDone || !item.finished {
				t.Errorf("the item is %+v", item)
			}
		})
	})
}

// Requirement "Finishing an item": nothing cancels the final step.
func TestFinalStepIsNotCancelled(t *testing.T) {
	for name, interrupt := range map[string]func(et *engineTest, p *scriptPeer){
		"stop":     func(et *engineTest, _ *scriptPeer) { et.engine.Stop(repeatID("1")) },
		"dismiss":  func(et *engineTest, _ *scriptPeer) { et.engine.Dismiss(repeatID("1")) },
		"withdraw": func(_ *engineTest, p *scriptPeer) { p.tell(Withdraw{ID: repeatID("1")}) },
		"fail":     func(_ *engineTest, p *scriptPeer) { p.tell(Fail{ID: repeatID("1"), Reason: ReasonRead, Stream: 1}) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				data := testBytes(1000)
				offerAndPull(et, p, 1, fileOffer("1", "a", data))
				et.sink.finishes.close()
				p.send(1, data, 1000)
				p.end(1)
				p.take()
				et.takeEvents()
				interrupt(et, p)
				p.expect()
				et.expectEvents()
				et.sink.finishes.open()
				p.expect(Ack{ID: repeatID("1")})
				et.expectEvents(ReceivedState{ID: repeatID("1"), State: StateDone, SavedAs: "a"})
				et.expectFile("a", data)
			})
		})
	}
}

// Requirement "Finishing an item", scenarios "Link lost during the final move"
// and "Final step fails after a reconnect".
func TestScenarioLinkLostDuringTheFinalStep(t *testing.T) {
	id := repeatID("1")
	for name, tt := range map[string]struct {
		err    error
		answer Message
		state  ReceivedState
	}{
		"stored": {nil, Ack{ID: id}, ReceivedState{ID: id, State: StateDone, SavedAs: "a"}},
		"failed": {ErrWrite, Fail{ID: id, Reason: ReasonWrite}, receivedFailed("1", ReasonWrite)},
	} {
		for _, reoffer := range []bool{true, false} {
			t.Run(fmt.Sprint(name, " offered again ", reoffer), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					et := newEngineTest(t)
					p := et.handshake()
					data := testBytes(1000)
					offer := fileOffer("1", "a", data)
					offerAndPull(et, p, 1, offer)
					et.sink.failFinish(tt.err)
					et.sink.finishes.close()
					p.send(1, data, 1000)
					p.end(1)
					et.takeEvents()
					p.link.Close()
					p.expectServed(ErrLinkLost)

					p = et.handshake()
					p.take()
					if reoffer {
						p.tell(offer)
					}
					p.expect()
					et.expectEvents()
					et.sink.finishes.open()
					if reoffer {
						p.expect(tt.answer)
					} else {
						p.expect()
					}
					et.expectEvents(tt.state)
				})
			})
		}
	}
}

// A withdraw that the final step ignored counts when this step fails.
func TestFinalStepOfAWithdrawnItemFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		offer := fileOffer("1", "a", testBytes(10))
		offerAndPull(et, p, 1, offer)
		et.sink.failFinish(ErrWrite)
		et.sink.finishes.close()
		p.send(1, testBytes(10), 10)
		p.end(1)
		synctest.Wait()
		p.tell(Withdraw{ID: offer.ID})
		p.take()
		et.takeEvents()
		et.sink.finishes.open()
		p.expect()
		et.expectEvents(OfferRemoved{ID: offer.ID})
		if et.sink.Held(contentFrom(offer)) != 0 {
			t.Error("the bytes of a withdrawn item were kept")
		}
	})
}

// A lost link interrupts the pulled items and keeps their bytes.
func TestReceivingOnALostLink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(1000)
		a, b, c := fileOffer("1", "a", data), fileOffer("2", "b", data), fileOffer("3", "c", data)
		offerAndPull(et, p, 1, a, b)
		p.tell(c)
		p.send(1, data[:400], 400)
		et.takeEvents()
		p.link.Close()
		p.expectServed(ErrLinkLost)
		et.expectEvents(received("1", StateInterrupted), received("2", StateInterrupted))
		if held := et.sink.Held(contentFrom(a)); held != 400 || et.sink.openItems() != 0 {
			t.Errorf("%d bytes held, %d items open", held, et.sink.openItems())
		}
	})
}

// Closing the engine keeps the bytes and completes a final step.
func TestCloseWhileReceiving(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(1000)
		a, b := fileOffer("1", "a", data), fileOffer("2", "b", data)
		offerAndPull(et, p, 1, a, b)
		p.send(1, data[:400], 400)
		synctest.Wait()
		et.sink.finishes.close()
		p.send(2, data, 1000)
		p.end(2)
		et.takeEvents()
		closed := make(chan struct{})
		go func() {
			et.engine.Close()
			close(closed)
		}()
		p.expectServed(ErrClosed)
		et.sink.finishes.open()
		<-closed
		et.expectEvents(received("1", StateInterrupted), ReceivedState{ID: b.ID, State: StateDone, SavedAs: "b"})
		if held := et.sink.Held(contentFrom(a)); held != 400 || et.sink.openItems() != 0 {
			t.Errorf("%d bytes held, %d items open", held, et.sink.openItems())
		}
	})
}

// Requirement "Control message size", scenario "Pulling many items".
func TestScenarioPullingManyItems(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count = 5000
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		var ids []string
		for i := range count {
			offer := fileOffer("1", fmt.Sprint(i), nil)
			offer.ID = fmt.Sprintf("%032x", i)
			ids = append(ids, offer.ID)
			p.tell(offer)
		}
		synctest.Wait()
		et.engine.Pull(ids...)
		var pulled []string
		messages := p.take()
		for _, pull := range pick[Pull](messages) {
			for _, item := range pull.Items {
				pulled = append(pulled, item.ID)
				if item.Stream != uint32(len(pulled)) {
					t.Fatalf("stream %d for item %d", item.Stream, len(pulled))
				}
			}
		}
		if len(messages) < 2 || len(messages) > 20 || !reflect.DeepEqual(pulled, ids) {
			t.Errorf("%d items in %d messages", len(pulled), len(messages))
		}
	})
}

func TestProgressOfAReceivedItem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(1000)
		offer := fileOffer("1", "a", data)
		et.sink.hold(contentFrom(offer), data[:300])
		offerAndPull(et, p, 1, offer)
		p.send(1, data[300:900], 100)
		et.expectEvents(received("1", StateReceiving))
		time.Sleep(progressInterval) // the clock of the bubble
		et.expectEvents(Progress{ID: offer.ID, Bytes: 900, Size: 1000})
		time.Sleep(time.Minute)
		et.expectEvents()
	})
}
