package transfer

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func pullOf(offset int64, stream uint32, id string) Pull {
	return Pull{Items: []PullItem{{ID: repeatID(id), Offset: offset, Stream: stream}}}
}

// shown returns the event of a new file offer.
func shown(offer FileOffer) OfferReceived {
	return OfferReceived{ID: offer.ID, Kind: KindFile, Name: offer.Name, Size: offer.Size}
}

// Requirement "Declining an offer".
func TestScenarioOfferDismissed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		offer := fileOffer("1", "a", testBytes(1000))
		et.sink.hold(contentFrom(offer), testBytes(400))
		p.tell(offer)
		et.takeEvents()
		et.engine.Dismiss(offer.ID, offer.ID)
		p.expect(Decline{ID: offer.ID})
		et.expectEvents(received("1", StateDismissed))
		if et.sink.Held(contentFrom(offer)) != 0 {
			t.Error("the bytes of a declined item were kept")
		}
		et.engine.Pull(offer.ID)
		et.engine.SetAutoDownload(true)
		p.tell(Withdraw{ID: offer.ID})
		p.expect()
		et.expectEvents()

		// The other side.
		item := offerOwn(et, p, newTestSource("b", testBytes(10)))[0]
		p.tell(Decline{ID: item.ID})
		et.expectEvents(ownState(item, StateDeclined))
	})
}

func TestScenarioDismissedDuringTheTransfer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sender, receiver := newEngineTest(t), newEngineTest(t)
		data := testBytes(1000)
		big := sender.addSource(newTestSource("big", testBytes(3*Window)))
		small := sender.addSource(newTestSource("small", data))
		startPair(t, sender, receiver)
		receiver.sink.writes.close()
		receiver.engine.Pull(big.ID, small.ID)
		receiver.takeEvents()
		sender.takeEvents()

		receiver.engine.Dismiss(big.ID)
		receiver.expectEvents(ReceivedState{ID: big.ID, State: StateDismissed})
		sender.expectEvents(ownState(big, StateDeclined), ownState(small, StateSending))
		receiver.sink.writes.open()
		synctest.Wait()
		receiver.expectFile("small", data)
		if receiver.sink.fileCount() != 1 || receiver.sink.openItems() != 0 || len(receiver.sink.held) != 0 {
			t.Error("the dismissed item was kept")
		}
	})
}

// Requirement "Dismissing a finished item", scenario "List cleaned up".
func TestScenarioListCleanedUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(10)
		offerAndPull(et, p, 1, fileOffer("1", "a", data))
		p.send(1, data, 10)
		p.end(1)
		p.tell(TextOffer{ID: repeatID("2"), Text: "hi"})
		p.take()
		et.takeEvents()
		et.engine.Dismiss(repeatID("1"), repeatID("2"))
		et.expectEvents(received("1", StateDismissed), received("2", StateDismissed))
		p.expect()
		et.expectFile("a", data)
	})
}

// Requirement "Dismissing a finished item", scenario "Offered again".
func TestScenarioDismissedFileOfferedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		data := testBytes(10)
		offer, text := fileOffer("1", "a", data), TextOffer{ID: repeatID("2"), Text: "hi"}
		offerAndPull(et, p, 1, offer)
		p.send(1, data, 10)
		p.end(1)
		p.tell(text)
		p.take()
		p.lose()
		et.engine.Dismiss(offer.ID, text.ID)
		et.takeEvents()

		p = et.handshake()
		p.take()
		p.tell(offer, text)
		p.expect(Ack{ID: offer.ID}, Ack{ID: text.ID})
		et.expectEvents()
	})
}

// Requirement "Automatic download".
func TestScenarioAutomaticDownloadOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, func(cfg *Config) { cfg.AutoDownload = true })
		p := et.handshake()
		p.take()
		data := testBytes(10)
		p.tell(fileOffer("1", "a", data), fileOffer("2", "b", data), fileOffer("3", "c", data))
		p.expect(pullOf(0, 1, "1"), pullOf(0, 2, "2"), pullOf(0, 3, "3"))
	})
}

// Requirement "Automatic download", scenario "Failed item". It also holds for a
// stopped item, and on the next link.
func TestScenarioFailedItemIsNotPulledAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, func(cfg *Config) { cfg.AutoDownload = true })
		p := et.handshake()
		p.take()
		failed, stopped := fileOffer("1", "a", testBytes(10)), fileOffer("2", "b", testBytes(10))
		p.tell(failed, stopped)
		p.take()
		p.tell(Fail{ID: failed.ID, Reason: ReasonRead, Stream: 1})
		et.engine.Stop(stopped.ID)
		p.expect(Stop{ID: stopped.ID})
		et.engine.SetAutoDownload(true)
		p.expect()
		p.lose()
		et.takeEvents()

		p = et.handshake()
		p.take()
		p.tell(failed, stopped, OffersEnd{})
		p.expect()
		et.expectEvents(OfferRemoved{ID: stopped.ID}, shown(stopped))
		et.engine.SetAutoDownload(true)
		p.expect()
		et.engine.Pull(failed.ID, stopped.ID)
		p.expect(Pull{Items: []PullItem{{ID: failed.ID, Stream: 1}, {ID: stopped.ID, Stream: 2}}})
	})
}

// Requirement "Automatic download": it does not pull what the user stopped or
// declined, or what failed, also when a restarted sender offers it as a new item.
func TestRefusedContentIsNotPulledAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, func(cfg *Config) { cfg.AutoDownload = true })
		p := et.handshake()
		p.take()
		data := testBytes(10)
		p.tell(fileOffer("1", "stopped", data), fileOffer("2", "declined", data), fileOffer("3", "failed", data))
		synctest.Wait()
		et.engine.Stop(repeatID("1"))
		et.engine.Dismiss(repeatID("2"))
		p.tell(Fail{ID: repeatID("3"), Reason: ReasonRead, Stream: 3})
		synctest.Wait()
		p.lose()
		et.takeEvents()

		p = et.handshakeWith(peerHello("b"))
		p.take()
		stopped, declined, failed := fileOffer("4", "stopped", data), fileOffer("5", "declined", data), fileOffer("6", "failed", data)
		p.tell(stopped, declined, failed)
		p.expect()
		et.expectEvents(OfferRemoved{ID: repeatID("1")}, shown(stopped), shown(declined), shown(failed))
		et.engine.SetAutoDownload(true)
		p.expect()

		// A pull by the user ends that.
		et.engine.Pull(stopped.ID, declined.ID, failed.ID)
		p.take()
		p.tell(Withdraw{ID: stopped.ID}, Withdraw{ID: declined.ID}, Withdraw{ID: failed.ID})
		p.tell(fileOffer("7", "stopped", data), fileOffer("8", "declined", data), fileOffer("9", "failed", data))
		p.expect(pullOf(0, 4, "7"), pullOf(0, 5, "8"), pullOf(0, 6, "9"))
	})
}

// Two items have the same content, and the first one leaves the list. The bytes
// that are held stay for the second one.
func TestHeldBytesOfASecondItem(t *testing.T) {
	first := repeatID("1")
	for name, release := range map[string]func(et *engineTest, p *scriptPeer){
		"dismissed": func(et *engineTest, _ *scriptPeer) { et.engine.Dismiss(first) },
		"withdrawn": func(_ *engineTest, p *scriptPeer) { p.tell(Withdraw{ID: first}) },
		"dismissed before its pull was sent": func(et *engineTest, _ *scriptPeer) {
			busy := make(chan struct{})
			et.engine.do(func() { et.engine.receiver <- func() { <-busy } })
			et.engine.Pull(first)
			et.engine.Dismiss(first)
			synctest.Wait()
			close(busy)
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				data := testBytes(1000)
				offerAndPull(et, p, 1, fileOffer("1", "a", data))
				p.send(1, data[:400], 400)
				p.take()
				p.tell(Fail{ID: first, Reason: ReasonRead, Stream: 1})
				synctest.Wait()
				second := fileOffer("2", "a", data)
				offerAndPull(et, p, 2, second)
				p.send(2, data[400:600], 200)
				p.take()
				et.engine.Stop(second.ID)
				p.take()

				release(et, p)
				p.take()
				et.engine.Pull(second.ID)
				if pull := only[Pull](t, pick[Pull](p.take())); pull.Items[0].Offset != 600 {
					t.Errorf("pulled from %d, want 600", pull.Items[0].Offset)
				}
				et.engine.Dismiss(second.ID) // the last one
				synctest.Wait()
				if held := et.sink.Held(contentFrom(second)); held != 0 {
					t.Errorf("%d bytes held after both items are gone", held)
				}
			})
		})
	}
}

func TestSetAutoDownload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		p.take()
		p.tell(fileOffer("1", "a", testBytes(10)))
		p.expect()
		et.engine.SetAutoDownload(true)
		p.expect(pullOf(0, 1, "1"))
		et.engine.SetAutoDownload(false)
		synctest.Wait()
		p.tell(fileOffer("2", "b", testBytes(10)))
		p.expect()
	})
}

// A fail of the sender crosses a stop and a new pull of the item while the
// window is full.
func TestFailCrossesANewPull(t *testing.T) {
	t.Run("receiver", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et := newEngineTest(t)
			p := et.handshake()
			data := testBytes(2 * Window)
			offer := fileOffer("1", "a", data)
			offerAndPull(et, p, 1, offer)
			et.sink.writes.close()
			p.send(1, data[:Window], CreditStep/8)
			synctest.Wait()
			et.engine.Stop(offer.ID)
			et.engine.Pull(offer.ID)
			p.expect(Stop{ID: offer.ID})
			p.tell(Fail{ID: offer.ID, Reason: ReasonRead, Stream: 1})
			et.expectEvents(received("1", StateReceiving), received("1", StateAvailable), received("1", StatePulled))

			et.sink.writes.open()
			messages := p.take()
			pull := only[Pull](t, slices.DeleteFunc(messages, func(m Message) bool { _, ok := m.(Credit); return ok }))
			if pull.Items[0].Stream != 2 {
				t.Fatalf("received %+v", pull)
			}
			rest := data[pull.Items[0].Offset:]
			for part := range slices.Chunk(rest, Window) {
				p.send(2, part, CreditStep/8)
				synctest.Wait() // for the credit
			}
			p.end(2)
			synctest.Wait()
			et.expectFile("a", data)
		})
	})
	t.Run("sender", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et := newEngineTest(t)
			p := et.handshake()
			broken := newTestSource("a", testBytes(2*Window))
			frameContent := int64(DefaultFrameSize - FrameHeaderSize)
			broken.failAt, broken.err = Window/frameContent*frameContent, ErrRead
			item := offerOwn(et, p, broken)[0]
			p.pull(item.ID, 0, 1)
			p.expect(Fail{ID: item.ID, Reason: ReasonRead, Stream: 1})
			sent := contentBytes(p.takeFrames())
			et.takeEvents()
			// These were sent before the fail arrived.
			p.tell(Stop{ID: item.ID})
			p.pull(item.ID, 0, 2)
			et.expectEvents(ownState(item, StateQueued), ownState(item, StateSending))
			if frames := p.takeFrames(); len(frames) != 0 {
				t.Errorf("%d frames sent into a full window", len(frames))
			}
			p.tell(Credit{Bytes: sent})
			if frames := p.takeFrames(); len(frames) == 0 || frames[0].stream != 2 {
				t.Errorf("%d frames after the credit, want those of stream 2", len(frames))
			}
			p.expect(Fail{ID: item.ID, Reason: ReasonRead, Stream: 2})
		})
	})
}

// changeWhileSent changes a file of an engine when the first half of it is on
// its way. It returns the file, its item, and the messages about the change.
func changeWhileSent(et *engineTest, p *scriptPeer, change func(path string)) (item OwnItem, messages []Message) {
	et.Helper()
	path := filepath.Join(et.TempDir(), "a.bin")
	if err := os.WriteFile(path, testBytes(2*Window), 0o600); err != nil {
		et.Fatal(err)
	}
	setMTime(et.T, path)
	et.engine.AddFile(path)
	item = only[OwnItem](et.T, et.takeEvents())
	p.take()
	p.pull(item.ID, 0, 1)
	sent := contentBytes(p.takeFrames()) // up to the full window
	change(path)
	p.tell(Credit{Bytes: sent})
	messages = p.take()
	if _, ended := joinStream(p.takeFrames(), 1); ended {
		et.Error("the stream of a changed file has an end")
	}
	return item, messages
}

// Requirement "File changed since its offer".
func TestScenarioFileChangesWhileItIsSent(t *testing.T) {
	for name, size := range map[string]int{
		"File grows while it is sent": 2*Window + 1,
		"Same size, new content":      2 * Window,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				p.take()
				data := testBytes(size)
				data[size-1]++
				item, messages := changeWhileSent(et, p, func(path string) {
					if err := os.WriteFile(path, data, 0o600); err != nil {
						t.Fatal(err)
					}
				})
				if want := []Message{Fail{ID: item.ID, Reason: ReasonChanged, Stream: 1}, Withdraw{ID: item.ID}}; !slices.Equal(messages, want) {
					t.Errorf("received %+v, want %+v", messages, want)
				}
				et.expectEvents(ownState(item, StateQueued), ownState(item, StateSending),
					ownFailed(item, ReasonChanged), OwnItemRemoved{ID: item.ID, AddedID: item.AddedID})

				time.Sleep(3 * settleTime) // the clock of the bubble
				again := only[OwnItem](t, et.takeEvents())
				if again.ID == item.ID || again.AddedID != item.AddedID || again.Size != int64(size) {
					t.Errorf("offered again as %+v, before %+v", again, item)
				}
				if offer := only[FileOffer](t, p.take()); offer.ID != again.ID || offer.Size != int64(size) {
					t.Errorf("received %+v", offer)
				}
			})
		})
	}
}

func TestChangedFileThatDoesNotReturn(t *testing.T) {
	t.Run("deleted", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et := newEngineTest(t)
			p := et.handshake()
			p.take()
			var path string
			item, _ := changeWhileSent(et, p, func(name string) {
				path = name
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			})
			time.Sleep(3 * settleTime)
			events := et.takeEvents()
			want := []Event{OwnItemRemoved{ID: item.ID, AddedID: item.AddedID}, AddedProblem{AddedID: item.AddedID, Path: path, Reason: ReasonRead}}
			if !slices.Equal(events[len(events)-2:], want) {
				t.Errorf("events %+v, want %+v at the end", events, want)
			}
		})
	})
	for name, id := range map[string]func(OwnItem) string{
		"removed by the user": func(item OwnItem) string { return item.AddedID },
		// The user interface does not know yet that this item is gone.
		"replaced item removed by the user": func(item OwnItem) string { return item.ID },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				p.take()
				item, _ := changeWhileSent(et, p, func(path string) {
					if err := os.WriteFile(path, nil, 0o600); err != nil {
						t.Fatal(err)
					}
				})
				et.takeEvents()
				et.engine.Remove(id(item))
				time.Sleep(3 * settleTime)
				et.expectEvents()
				p.expect()
			})
		})
	}
	t.Run("engine closed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et := newEngineTest(t)
			p := et.handshake()
			p.take()
			changeWhileSent(et, p, func(path string) { os.Remove(path) })
			et.takeEvents()
			et.engine.Close()
			et.expectEvents()
		})
	})
	t.Run("other source", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et := newEngineTest(t)
			p := et.handshake()
			source := newTestSource("a", testBytes(10))
			source.err = ErrChanged
			item := offerOwn(et, p, source)[0]
			p.pull(item.ID, 0, 1)
			et.expectEvents(ownState(item, StateQueued), ownState(item, StateSending),
				ownFailed(item, ReasonChanged), OwnItemRemoved{ID: item.ID, AddedID: item.AddedID},
				AddedProblem{AddedID: item.AddedID, Path: "a", Reason: ReasonRead})
		})
	})
}

// Requirement "Automatic download": the failure of a file that changed at the
// sender is no refusal, because the sender offers it again.
func TestAutomaticDownloadOfAChangedFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, func(cfg *Config) { cfg.AutoDownload = true })
		p := et.handshake()
		p.take()
		// The file was moved away and back, so its content is the same.
		first, again := fileOffer("1", "a", testBytes(10)), fileOffer("2", "a", testBytes(10))
		p.tell(first)
		p.expect(pullOf(0, 1, "1"))
		p.tell(Fail{ID: first.ID, Reason: ReasonChanged, Stream: 1}, Withdraw{ID: first.ID}, again)
		p.expect(pullOf(0, 2, "2"))
	})
}
