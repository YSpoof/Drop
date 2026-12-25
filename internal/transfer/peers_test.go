package transfer

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
)

// otherDevice is the hello of a peer that is not the usual one.
func otherDevice() Hello {
	return Hello{V: ProtocolVersion, DeviceID: "other-device", SessionID: repeatID("f")}
}

func sessionEnded(id string) ReceivedState { return receivedFailed(id, ReasonSessionEnded) }

// Requirement "Recognizing a peer".
func TestScenarioRecognizingAPeer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		for i, tt := range []struct {
			peer Hello
			want string
		}{
			{peerHello("a"), PeerNew},
			{peerHello("a"), PeerReturned},
			{otherDevice(), PeerNew},
			{peerHello("a"), PeerReturned},
			{peerHello("b"), PeerRestarted},
			{peerHello("b"), PeerReturned},
			{otherDevice(), PeerReturned},
		} {
			p := &scriptPeer{T: t}
			p.engine, p.link = newMemLinks(0)
			go p.read()
			got, ended := make(chan string, 1), make(chan error, 1)
			go func() {
				ended <- et.engine.Serve(t.Context(), p.engine, func(peer Hello) { got <- et.engine.Recognize(peer) })
			}()
			p.tell(tt.peer)
			if kind := <-got; kind != tt.want {
				t.Errorf("link %d: %s, want %s", i, kind, tt.want)
			}
			if i%2 == 0 {
				p.link.Close()
			} else {
				p.tell(Bye{})
			}
			<-ended
			et.engine.EndSession() // also after an earlier session has ended
		}
	})
}

// Requirements "Offers to a returned peer" and "Offers to a restarted or new
// peer".
func TestScenarioOffersOnTheNextLink(t *testing.T) {
	setUp := func(t *testing.T) (et *engineTest, items []OwnItem) {
		et = newEngineTest(t)
		p := et.handshake()
		var sources []Source
		for _, name := range []string{"a", "b", "c", "d", "e"} {
			sources = append(sources, newTestSource(name, testBytes(10)))
		}
		items = offerOwn(et, p, sources...)
		p.tell(Ack{ID: items[0].ID}, Decline{ID: items[2].ID}, Fail{ID: items[3].ID, Reason: ReasonSpace})
		et.takeEvents()
		p.lose()
		et.expectEvents()
		return et, items
	}
	expectOffers := func(p *scriptPeer, want ...OwnItem) {
		p.Helper()
		messages := p.take()
		offers := pick[FileOffer](messages)
		if !slices.EqualFunc(offers, want, func(o FileOffer, item OwnItem) bool { return o.ID == item.ID }) {
			p.Errorf("offers %+v, want %+v", offers, want)
		}
		if messages[len(messages)-1] != (OffersEnd{}) {
			p.Errorf("no offersEnd after the offers")
		}
	}
	offeredAgain := func(et *engineTest, items ...OwnItem) {
		et.Helper()
		var want []Event
		for _, item := range items {
			want = append(want, ownState(item, StateOffered))
		}
		et.expectEvents(want...)
	}

	t.Run("returned", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et, items := setUp(t)
			expectOffers(et.handshake(), items[1], items[3], items[4])
			et.expectEvents()
		})
	})
	t.Run("restarted", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et, items := setUp(t)
			p := et.handshakeWith(peerHello("b"))
			expectOffers(p, items...)
			offeredAgain(et, items[0], items[2], items[3])
			// Its earlier answers do not count anymore.
			p.lose()
			expectOffers(et.handshakeWith(peerHello("b")), items...)
		})
	})
	t.Run("another device", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et, items := setUp(t)
			p := et.handshakeWith(otherDevice())
			expectOffers(p, items...)
			offeredAgain(et, items[0], items[2], items[3])
			p.lose()
			// The first one returns and has kept its answers.
			expectOffers(et.handshake(), items[1], items[3], items[4])
			et.expectEvents(ownState(items[0], StateDelivered), ownState(items[2], StateDeclined))
		})
	})
}

// Requirement "Own items at the end of a session", scenario "Peer ends the
// session".
func TestScenarioPeerEndsTheSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		big := testBytes(2 * Window)
		items := offerOwn(et, p, newTestSource("a", big), newTestSource("b", big), newTestSource("c", big), newTestSource("d", big))
		p.tell(Ack{ID: items[3].ID})
		p.tell(Pull{Items: []PullItem{{ID: items[0].ID, Stream: 1}, {ID: items[1].ID, Stream: 2}, {ID: items[2].ID, Stream: 3}}})
		et.takeEvents()
		p.tell(Bye{})
		p.expectServed(ErrBye)
		et.engine.EndSession()
		et.expectEvents(ownState(items[0], StateOffered), ownState(items[1], StateOffered), ownState(items[2], StateOffered))
		if offers := pick[FileOffer](et.handshake().take()); len(offers) != 3 {
			t.Errorf("%d offers in the next session, want 3", len(offers))
		}
	})
}

// interrupted gives the engine a download that lost its link after 400 of 1000
// bytes.
func interrupted(et *engineTest) (offer FileOffer, data []byte) {
	et.Helper()
	p := et.handshake()
	data = testBytes(1000)
	offer = fileOffer("1", "a", data)
	offerAndPull(et, p, 1, offer)
	p.send(1, data[:400], 400)
	p.take()
	p.lose()
	et.expectEvents(received("1", StateReceiving), received("1", StateInterrupted))
	return offer, data
}

// complete sends the rest of an item and checks the stored file.
func complete(et *engineTest, p *scriptPeer, stream uint32, offer FileOffer, rest, data []byte) {
	et.Helper()
	p.send(stream, rest, 400)
	p.end(stream)
	if acks := pick[Ack](p.take()); !slices.Equal(acks, []Ack{{ID: offer.ID}}) {
		et.Errorf("acks %+v", acks)
	}
	et.expectFile(offer.Name, data)
}

// Requirement "Interrupted items".
func TestScenarioDownloadContinues(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		offer, data := interrupted(et)
		// Another device in between changes nothing.
		other := et.handshakeWith(otherDevice())
		other.tell(OffersEnd{})
		other.take()
		other.lose()
		et.expectEvents()

		p := et.handshake()
		p.take()
		p.tell(offer, OffersEnd{})
		p.expect(pullOf(400, 1, "1"))
		et.expectEvents(received("1", StatePulled))
		complete(et, p, 1, offer, data[400:], data)
	})
}

func TestScenarioInterruptedBySenderRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		first, data := interrupted(et)
		p := et.handshakeWith(peerHello("b"))
		p.take()
		offer := fileOffer("2", "a", data)
		p.tell(offer, OffersEnd{})
		p.expect(pullOf(400, 1, "2"))
		event := shown(offer)
		event.Held, event.Replaces = 400, first.ID
		et.expectEvents(event, received("2", StatePulled))
		complete(et, p, 1, offer, data[400:], data)
	})
}

func TestScenarioStoppedWhileOffline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, func(cfg *Config) { cfg.AutoDownload = true })
		p := et.handshake()
		p.take()
		offer := fileOffer("1", "a", testBytes(10))
		p.tell(offer)
		p.expect(pullOf(0, 1, "1"))
		p.lose()
		et.engine.Stop(offer.ID)
		synctest.Wait()
		et.takeEvents()
		p = et.handshake()
		p.take()
		p.tell(offer, OffersEnd{})
		p.expect()
		et.expectEvents(OfferRemoved{ID: offer.ID}, shown(offer))
	})
}

// An item that the user stops between the opening of the link and its offer.
func TestStoppedBeforeTheOffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		offer, _ := interrupted(et)
		p := et.handshake()
		p.take()
		et.engine.Stop(offer.ID)
		et.expectEvents(received("1", StateAvailable))
		p.tell(offer, OffersEnd{})
		p.expect()
		et.expectEvents()
		et.engine.Pull(offer.ID)
		p.expect(pullOf(400, 1, "1"))
		p.lose()
		et.takeEvents()

		p = et.handshake()
		et.engine.Stop(offer.ID)
		et.expectEvents(received("1", StateAvailable))
		p.tell(OffersEnd{}) // it is gone
		et.expectEvents(OfferRemoved{ID: offer.ID})
	})
}

// Requirement "Interrupted items", scenario "Joined again after the end", and
// "Received items at the end of a session", scenario "Reconnecting given up".
func TestScenarioReconnectingGivenUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type lastEvent struct{}
		et := newEngineTest(t)
		offer, data := interrupted(et)
		et.engine.EndSession()
		et.engine.Emit(lastEvent{})
		et.expectEvents(sessionEnded("1"), lastEvent{})
		if held := et.sink.Held(contentFrom(offer)); held != 400 {
			t.Errorf("%d bytes held", held)
		}
		et.engine.EndSession()
		et.expectEvents()

		p := et.handshake()
		p.take()
		p.tell(offer)
		p.expect(pullOf(400, 1, "1"))
		complete(et, p, 1, offer, data[400:], data)
	})
}

// Requirement "Received items at the end of a session", scenario "Own end". The
// bye of the peer has the same result.
func TestScenarioOwnEnd(t *testing.T) {
	for name, end := range map[string]func(et *engineTest, p *scriptPeer) error{
		"own end": func(et *engineTest, _ *scriptPeer) error { et.engine.Bye(); return nil },
		"bye":     func(_ *engineTest, p *scriptPeer) error { p.tell(Bye{}); return ErrBye },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				data := testBytes(1000)
				offerAndPull(et, p, 1, fileOffer("1", "a", data), fileOffer("2", "b", data), fileOffer("3", "c", data))
				available := fileOffer("4", "d", data)
				p.tell(available)
				et.expectEvents(shown(available))
				p.send(1, data[:400], 400)
				p.take()
				et.expectEvents(received("1", StateReceiving))
				p.expectServed(end(et, p))
				et.engine.EndSession()
				et.expectEvents(sessionEnded("1"), sessionEnded("2"), sessionEnded("3"))
				if messages := p.take(); len(pick[Fail](messages)) != 0 {
					t.Errorf("received %+v", messages)
				}
				et.engine.Pull(available.ID) // still in the list
				et.expectEvents(received("4", StatePulled))
				et.engine.EndSession()
				et.expectEvents(sessionEnded("4"))
			})
		})
	}
}

// Requirement "Interrupted items that are gone".
func TestScenarioFileDeletedWhileOffline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		offer, _ := interrupted(et)
		p := et.handshake()
		p.take()
		et.expectEvents()
		p.tell(OffersEnd{})
		et.expectEvents(OfferRemoved{ID: offer.ID})
		if held := et.sink.Held(contentFrom(offer)); held != 400 {
			t.Errorf("%d bytes held, want all that was stored", held)
		}
	})
}

// Requirement "Interrupted items that are gone", scenario "Failed file that is
// gone".
func TestScenarioFailedFileThatIsGone(t *testing.T) {
	setUp := func(t *testing.T) (et *engineTest, offer FileOffer, data []byte) {
		et = newEngineTest(t)
		p := et.handshake()
		data = testBytes(1000)
		offer = fileOffer("1", "a", data)
		offerAndPull(et, p, 1, offer)
		p.send(1, data[:400], 400)
		p.take()
		p.tell(Fail{ID: offer.ID, Reason: ReasonRead, Stream: 1})
		et.expectEvents(received("1", StateReceiving), receivedFailed("1", ReasonRead))
		p.lose()
		return et, offer, data
	}
	t.Run("removed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et, offer, _ := setUp(t)
			p := et.handshake()
			et.expectEvents()
			p.tell(OffersEnd{})
			et.expectEvents(OfferRemoved{ID: offer.ID})
			if held := et.sink.Held(contentFrom(offer)); held != 400 {
				t.Errorf("%d bytes held, want all that was stored", held)
			}
		})
	})
	t.Run("offered by a restarted sender", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et, first, data := setUp(t)
			offer := fileOffer("2", "a", data)
			event := shown(offer)
			event.Held = 400
			et.handshakeWith(peerHello("b")).tell(offer, OffersEnd{})
			et.expectEvents(event, OfferRemoved{ID: first.ID})
		})
	})
	t.Run("fails after offersEnd", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			et := newEngineTest(t)
			p := et.handshake()
			offer := fileOffer("1", "a", testBytes(1000))
			offerAndPull(et, p, 1, offer)
			et.sink.failFinish(ErrWrite)
			et.sink.finishes.close()
			p.send(1, testBytes(1000), 1000)
			p.end(1)
			et.takeEvents()
			p.lose()
			et.handshake().tell(OffersEnd{})
			et.expectEvents()
			et.sink.finishes.open()
			et.expectEvents(receivedFailed("1", ReasonWrite), OfferRemoved{ID: offer.ID})
		})
	})
}

// Held counts the bytes that were still on their way to the disk when the link
// was lost, and those of a final step that fails.
func TestHeldAfterAQuickReconnect(t *testing.T) {
	for name, size := range map[string]int{"interrupted": 800, "final step": 1000} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				data := testBytes(1000)
				first, again := fileOffer("1", "a", data), fileOffer("2", "a", data)
				offerAndPull(et, p, 1, first)
				p.send(1, data[:400], 400)
				synctest.Wait()
				et.sink.writes.close()
				et.sink.failFinish(ErrWrite)
				p.send(1, data[400:size], 1000)
				if size == len(data) {
					p.end(1)
				}
				synctest.Wait()
				p.lose()
				et.takeEvents()
				et.handshakeWith(peerHello("b")).tell(again)
				et.expectEvents()
				et.sink.writes.open()
				if offers := pick[OfferReceived](et.takeEvents()); len(offers) != 1 || offers[0].Held != int64(size) {
					t.Errorf("offers %+v, want one with %d bytes held", offers, size)
				}
			})
		})
	}
}

// offersEnd waits for the lookups of the offers before it.
func TestOffersEndDoesNotOvertakeAnOffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		first, data := interrupted(et)
		p := et.handshakeWith(peerHello("b"))
		p.take()
		slow := make(chan struct{})
		et.engine.do(func() { et.engine.lookup <- func() { <-slow } })
		synctest.Wait()
		offer := fileOffer("2", "a", data)
		p.tell(offer, OffersEnd{})
		et.expectEvents()
		close(slow)
		event := shown(offer)
		event.Held, event.Replaces = 400, first.ID
		et.expectEvents(event, received("2", StatePulled))
	})
}

// Requirement "Available offers".
func TestScenarioWithdrawnWhileOffline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		gone, kept := fileOffer("1", "a", testBytes(10)), fileOffer("2", "b", testBytes(10))
		p.tell(gone, kept)
		et.expectEvents(shown(gone), shown(kept))
		p.lose()
		et.expectEvents()
		p = et.handshake()
		et.expectEvents(OfferRemoved{ID: gone.ID}, OfferRemoved{ID: kept.ID})
		p.tell(kept, OffersEnd{})
		et.expectEvents(shown(kept))
	})
}

// Requirement "Pull without a link".
func TestScenarioPulledWhileReconnecting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		available, failed, gone := fileOffer("1", "a", testBytes(10)), fileOffer("2", "b", testBytes(10)), fileOffer("3", "c", testBytes(10))
		p.tell(available, gone)
		offerAndPull(et, p, 1, failed)
		p.tell(Fail{ID: failed.ID, Reason: ReasonRead, Stream: 1})
		p.take()
		p.lose()
		et.takeEvents()
		et.engine.Pull(failed.ID, available.ID, gone.ID, available.ID)
		et.expectEvents(received("2", StatePulled), received("1", StatePulled), received("3", StatePulled))

		// Another peer gets no pull, also not for the same content.
		other := et.handshakeWith(otherDevice())
		other.take()
		same := available
		same.ID = repeatID("4")
		other.tell(same, OffersEnd{})
		other.expect()
		et.expectEvents(shown(same))
		other.lose()

		p = et.handshake()
		p.take()
		et.takeEvents()
		p.tell(available, failed, OffersEnd{})
		p.expect(pullOf(0, 1, "1"), pullOf(0, 2, "2"))
		et.expectEvents(received("1", StatePulled), received("2", StatePulled), OfferRemoved{ID: gone.ID})
	})
}

// A link without the hello of the peer is not open yet.
func TestPullBeforeTheHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		offer := fileOffer("1", "a", testBytes(10))
		p.tell(offer)
		et.takeEvents()
		p.lose()
		p = et.connect()
		et.takeEvents()
		et.engine.Pull(offer.ID)
		et.expectEvents(received("1", StatePulled))
		p.tell(peerHello("a"), offer)
		if pull := only[Pull](t, pick[Pull](p.take())); pull.Items[0].ID != offer.ID {
			t.Errorf("received %+v", pull)
		}
	})
}

// Requirement "Item in the place of an earlier one", scenario "Interrupted item
// of a restarted sender", for the other items that wait for their sender.
func TestScenarioItemInThePlace(t *testing.T) {
	for name, tt := range map[string]struct {
		prepare func(et *engineTest)
		hello   Hello
	}{
		"session ended":              {func(et *engineTest) { et.engine.EndSession() }, peerHello("b")},
		"pulled without a link":      {func(et *engineTest) { et.engine.Stop(repeatID("1")); et.engine.Pull(repeatID("1")) }, peerHello("b")},
		"removed and added offline":  {func(*engineTest) {}, peerHello("a")},
		"stopped, so not in a place": {func(et *engineTest) { et.engine.Stop(repeatID("1")) }, peerHello("b")},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				first, data := interrupted(et)
				tt.prepare(et)
				et.takeEvents()
				p := et.handshakeWith(tt.hello)
				p.take()
				offer := fileOffer("2", "a", data)
				p.tell(offer, OffersEnd{})
				event := shown(offer)
				event.Held = 400
				if name == "stopped, so not in a place" {
					p.expect()
					et.expectEvents(OfferRemoved{ID: first.ID}, event)
					return
				}
				event.Replaces = first.ID
				p.expect(pullOf(400, 1, "2"))
				et.expectEvents(event, received("2", StatePulled))
			})
		})
	}
}

// Requirement "Finishing an item": a restarted sender offers the content under
// another identifier while the final step runs.
func TestFinalStepAndARestartedSender(t *testing.T) {
	for name, failure := range map[string]error{"stored": nil, "failed": ErrWrite} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := newEngineTest(t)
				p := et.handshake()
				data := testBytes(1000)
				offerAndPull(et, p, 1, fileOffer("1", "a", data))
				et.sink.failFinish(failure)
				et.sink.finishes.close()
				p.send(1, data, 1000)
				p.end(1)
				synctest.Wait()
				p.lose()
				p = et.handshakeWith(peerHello("b"))
				p.take()
				et.takeEvents()
				offer := fileOffer("2", "a", data)
				p.tell(offer, OffersEnd{})
				p.expect()
				et.expectEvents()
				et.sink.finishes.open()
				if failure == nil {
					p.expect(Ack{ID: offer.ID})
					et.expectEvents(ReceivedState{ID: repeatID("1"), State: StateDone, SavedAs: "a"})
					return
				}
				p.expect()
				event := shown(offer)
				event.Held = 1000
				et.expectEvents(receivedFailed("1", ReasonWrite), event, OfferRemoved{ID: repeatID("1")})
			})
		})
	}
}

// finished gives the engine a finished file "a" with the identifier 1.
func finished(et *engineTest) (offer FileOffer, data []byte) {
	et.Helper()
	p := et.handshake()
	data = testBytes(1000)
	offer = fileOffer("1", "a", data)
	offerAndPull(et, p, 1, offer)
	complete(et, p, 1, offer, data, data)
	p.lose()
	et.takeEvents()
	return offer, data
}

// Requirement "Items already stored".
func TestScenarioLostAcknowledgement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		offer, _ := finished(et)
		p := et.handshake()
		p.take()
		p.tell(offer)
		p.expect(Ack{ID: offer.ID})
		et.expectEvents()
		if et.sink.fileCount() != 1 {
			t.Error("the file exists twice")
		}
	})
}

func TestScenarioStoredBeforeTheSenderRestarted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		_, data := finished(et)
		p := et.handshakeWith(peerHello("b"))
		p.take()
		offer := fileOffer("2", "a", data)
		p.tell(offer)
		p.expect(Ack{ID: offer.ID})
		et.expectEvents() // it is listed already
		p.lose()
		// The new identifier counts as finished too.
		p = et.handshakeWith(peerHello("b"))
		p.take()
		p.tell(offer)
		p.expect(Ack{ID: offer.ID})
		et.expectEvents()
		p.lose()

		// The user has deleted the file.
		et.sink.forget(contentFrom(offer))
		p = et.handshakeWith(peerHello("c"))
		p.take()
		again := fileOffer("3", "a", data)
		p.tell(again)
		p.expect()
		et.expectEvents(shown(again))
	})
}

// Requirement "Content identity", scenario "Same file from another device".
func TestScenarioSameFileFromAnotherDevice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		_, data := finished(et)
		p := et.handshakeWith(otherDevice())
		p.take()
		offer := fileOffer("2", "a", data)
		p.tell(offer)
		p.expect()
		et.expectEvents(shown(offer))
	})
}

// An identifier never stands for other content.
func TestKnownIdentifierWithOtherContent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		offer, _ := interrupted(et)
		p := et.handshake()
		p.take()
		p.tell(fileOffer("1", "b", nil), offer)
		p.expect()
		et.expectEvents()
	})
}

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

// Requirement "Receiver without its earlier state", and "Files already in the
// download directory", scenario "Receiver restarted", with a real disk.
func TestScenarioReceiverRestarted(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		data := testBytes(1000)
		half, whole := fileOffer("1", "half", data), fileOffer("2", "whole", data)
		sink := openSink(t, dir)
		withSink := func(cfg *Config) { cfg.Sink = sink }
		et := newEngineTest(t, withSink)
		p := et.handshake()
		p.tell(half, whole)
		synctest.Wait()
		et.engine.Pull(half.ID, whole.ID)
		synctest.Wait()
		p.send(1, data[:400], 400)
		p.send(2, data, 400)
		p.end(2)
		p.take()
		et.engine.Close()
		p.expectServed(ErrClosed)
		if err := sink.Close(); err != nil && !errors.Is(err, ErrWrite) {
			t.Fatal(err)
		}

		sink = openSink(t, dir)
		et = newEngineTest(t, withSink)
		p = et.handshake()
		p.take()
		p.tell(half, whole, OffersEnd{})
		p.expect(Ack{ID: whole.ID})
		event := shown(half)
		event.Held = 400
		et.expectEvents(event, shown(whole), ReceivedState{ID: whole.ID, State: StateDone, SavedAs: "whole"})
		et.engine.Pull(half.ID)
		p.expect(pullOf(400, 1, "1"))
		p.send(1, data[400:], 400)
		p.end(1)
		p.take()
		expectFiles(t, sink, "half", "whole")
	})
}

// A stopped item that the sender does not offer anymore is forgotten.
func TestStoppedItemIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t)
		p := et.handshake()
		gone, kept := fileOffer("1", "a", testBytes(10)), fileOffer("2", "b", testBytes(10))
		offerAndPull(et, p, 1, gone, kept)
		et.engine.Stop(gone.ID, kept.ID)
		p.lose()
		et.handshake().tell(kept, OffersEnd{})
		synctest.Wait()
		et.inLoop(func(e *Engine) {
			if len(e.stopped) != 1 || !e.stopped[kept.ID] {
				t.Errorf("stopped items %v", e.stopped)
			}
		})
	})
}
