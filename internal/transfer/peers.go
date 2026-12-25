package transfer

import "maps"

// Results of Recognize.
const (
	// PeerReturned is a peer that still has its state from an earlier link.
	PeerReturned = "returned"
	// PeerRestarted is a known device that has lost its state.
	PeerRestarted = "restarted"
	// PeerNew is a device without an earlier link to this engine.
	PeerNew = "new"
)

// Recognize compares a peer with the earlier links of the engine and returns
// PeerReturned, PeerRestarted or PeerNew. Only the opened function of Serve may
// call it, with the peer that it got.
func (e *Engine) Recognize(peer Hello) string {
	switch e.peers[peer.DeviceID] {
	case "":
		return PeerNew
	case peer.SessionID:
		return PeerReturned
	default:
		return PeerRestarted
	}
}

// Emit hands an event of the caller to OnEvent, after the events of all
// commands that were called before.
func (e *Engine) Emit(event Event) {
	e.do(func() { e.onEvent(event) })
}

// EndSession tells the engine that the session is over, for any reason, so the
// received items that wait for their peer fail with ReasonSessionEnded. They
// still continue when it returns in a later session. The caller calls it when
// Serve has returned, and then emits its own last event.
func (e *Engine) EndSession() {
	e.do(e.endSession)
}

func (e *Engine) endSession() {
	for _, item := range inOrder(e.received) {
		// One that waits and failed has this reason already.
		if item.waiting && item.state != StateFailed {
			e.setReceivedState(item, StateFailed, ReasonSessionEnded)
		}
	}
}

// openLink runs when the hello of the peer has arrived.
func (e *Engine) openLink(peer Hello) {
	c := e.conn
	c.greeted, c.peer = true, peer
	e.onEvent(LinkOpened{DeviceID: peer.DeviceID})
	if c.opened != nil {
		c.opened(peer)
	}
	// What opened has emitted is in the queue of the commands. The link goes on
	// behind it, unless the caller of Serve has given it up.
	e.do(func() {
		if e.conn == c && c.serving.Err() == nil {
			e.greet(peer)
		}
	})
}

// greet drops the offers of earlier links and begins with those of this one.
func (e *Engine) greet(peer Hello) {
	e.conn.open = true
	returned := e.Recognize(peer) == PeerReturned
	e.peers[peer.DeviceID] = peer.SessionID

	for _, item := range inOrder(e.received) {
		if item.state == StateAvailable {
			e.removeReceived(item)
		}
	}
	e.offerAll(returned)
}

// offerAll queues the first offers of a link and offersEnd after them. A
// returned peer gets the items that it has not answered, and any other one gets
// all. A stale item is only for a returned peer that may have it, whose ack was
// lost. No other peer could pull it, so it leaves the list.
func (e *Engine) offerAll(returned bool) {
	c := e.conn
	for _, item := range inOrder(e.own) {
		if !returned {
			delete(item.answers, c.peer.DeviceID)
		}
		if !returned || item.holder != c.peer.DeviceID {
			if item.stale {
				e.removeOwn(item)
				continue
			}
			item.holder = ""
		}
		state, answered := item.answers[c.peer.DeviceID]
		if !answered {
			c.offers = append(c.offers, item)
			state = StateOffered
			if returned && item.state == StateFailed {
				continue // It stays visible until the next pull.
			}
		}
		if item.state != state {
			e.setOwnState(item, state, "")
		}
	}
	c.awaited = maps.Clone(e.settling)
	e.endFirstOffers(c)
	e.sendOffers()
}

// endFirstOffers queues offersEnd behind the offers of everything that was
// added before the link opened. It waits until the first scans of the added
// folders and the single files that changed have settled: onSettled calls it
// again. Files that are still being read come first too, so offersEnd takes the
// way through the lookup worker.
func (e *Engine) endFirstOffers(c *connection) {
	if len(c.awaited) > 0 {
		return
	}
	e.lookup <- func() {
		e.hand(func() {
			c.offers = append(c.offers, nil)
			e.sendOffers()
		})
	}
}

// takeAgain takes the offer of an item that is known from an earlier link.
func (e *Engine) takeAgain(known, offer *receivedItem) {
	if known.content != offer.content || known.text != offer.text {
		return // An identifier never stands for other content.
	}
	known.conn, known.session = e.conn, e.conn.peer.SessionID
	switch {
	case known.finished:
		e.tell(Ack{ID: known.id})
	case known.stream != nil:
		// The final step of an earlier link still runs. Its result answers
		// this offer.
	case known.state == StateDismissed:
		e.tell(Decline{ID: known.id})
	case known.waiting:
		e.open([]*receivedItem{known})
	case known.state == StateFailed && known.failure != "":
		e.tell(Fail{ID: known.id, Reason: known.failure}) // the first one may be lost
	}
}

// finishedBefore reports whether this side finished the content of a new item
// before its sender restarted. That item is listed already, or dismissed.
func (e *Engine) finishedBefore(item *receivedItem) bool {
	for _, old := range e.alike[item.content] {
		if old.finished && old.session != item.session {
			return true
		}
	}
	return false
}

// replacedBy returns the listed item whose place a new one takes, or nil: one
// with the same content that waits for its sender under an earlier identifier.
func (e *Engine) replacedBy(item *receivedItem) *receivedItem {
	for _, old := range e.alike[item.content] {
		if old.waiting {
			return old
		}
	}
	return nil
}

// onOffersEnd removes the items that the peer offered earlier and not on this
// link, when the offers before it are looked up, and then reports OffersEnded.
// It also forgets the stopped items that are gone.
func (e *Engine) onOffersEnd() {
	c := e.conn
	if c.offersEnded {
		return
	}
	c.offersEnded = true
	// An item whose final step still runs is gone too when this step fails.
	var finishing []chan struct{}
	for _, item := range e.received {
		if item.stream != nil && item.conn != c {
			finishing = append(finishing, item.stream.finishing)
		}
	}
	e.lookup <- func() {
		await(c.ctx, finishing...)
		e.hand(func() {
			if e.conn != c {
				return
			}
			for _, item := range inOrder(e.received) {
				// An item that was stopped since the link opened is available.
				gone := item.waiting || item.state == StateAvailable || item.state == StateFailed
				if gone && item.conn != c && item.content.DeviceID == c.peer.DeviceID {
					e.removeReceived(item)
				}
			}
			maps.DeleteFunc(e.stopped, func(id string, _ bool) bool { return e.received[id] == nil })
			e.onEvent(OffersEnded{})
		})
	}
}
