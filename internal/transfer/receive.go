package transfer

import (
	"context"
	"errors"
	"maps"
	"slices"
)

const (
	// smallContent is the content of a frame that is not stored on its own
	// while its stream has frames in the queue. So the length of the queue
	// depends on the bytes in it and not on the number of frames.
	smallContent = 16 << 10
	// maxBegun is how many streams may have content and no end yet, because
	// each of them can keep a file open. A sender sends one stream after the
	// other, but the end of a failed one is a control message, which can come
	// after the first frames of the next streams.
	maxBegun = 32
	// maxRefused is how many refused contents are remembered. A peer can offer
	// files that fail without an end, and each content takes up to about 1 KiB,
	// so this is some 10 MiB at most. It is more files than a user refuses by
	// hand.
	maxRefused = 10_000
)

// inStream is one pull of a received item. The loop owns it. The receive
// worker reads conn, item and ctx, which do not change, and owns the last fields.
type inStream struct {
	conn   *connection
	item   *receivedItem
	ctx    context.Context // ends when the stream is closed
	cancel context.CancelFunc

	number uint32 // 0 until the pull is sent
	offset int64
	open   bool
	// arrived and stored count the content bytes of this stream.
	arrived, stored int64
	queued          int    // jobs of the receive worker that store content
	pending         []byte // small content that waits for them
	// finishing is nil until the final step begins, which nothing cancels: the
	// end-of-stream frame has arrived with all content before it. It is closed
	// when the loop has the result and the sink is done with the item.
	finishing chan struct{}

	inSink  bool  // Open succeeded
	failure error // of an earlier Write
}

// opening is the answer of the sink to a stream that is about to be pulled.
type opening struct {
	stream *inStream
	offset int64
	err    error
}

// Pull asks the peer for the content of items that are available or failed, in
// this order. Without a link it asks when the same peer offers them again. With
// one it ignores the items that are not offered on it.
func (e *Engine) Pull(ids ...string) {
	e.do(func() {
		var items []*receivedItem
		for _, id := range ids {
			if item := e.received[id]; item != nil {
				items = append(items, item)
			}
		}
		e.pull(items)
	})
}

// Stop ends the transfer of received items. What is stored of them stays for a
// later Pull. Stop and Dismiss ignore an item whose content has arrived
// completely: it is about to be finished.
func (e *Engine) Stop(ids ...string) {
	e.do(func() {
		for _, id := range ids {
			if item := e.received[id]; item != nil {
				e.stop(item)
			}
		}
	})
}

// Dismiss hides received items. The peer learns that the unfinished ones are
// not wanted, and what is stored of them is deleted. Finished files stay.
func (e *Engine) Dismiss(ids ...string) {
	e.do(func() {
		for _, id := range ids {
			if item := e.received[id]; item != nil {
				e.dismiss(item)
			}
		}
	})
}

// SetAutoDownload changes Config.AutoDownload. Switching it on pulls the
// available items, except those that the user refused or that failed before.
func (e *Engine) SetAutoDownload(on bool) {
	e.do(func() {
		e.autoDownload = on
		if !on {
			return
		}
		var items []*receivedItem
		for _, item := range inOrder(e.received) {
			if item.state == StateAvailable && !e.unwanted(item) {
				items = append(items, item)
			}
		}
		e.pull(items)
	})
}

// unwanted reports whether automatic download leaves an item to the user: it was
// stopped, or its content was stopped, declined or failed, maybe under another
// identifier.
func (e *Engine) unwanted(item *receivedItem) bool {
	_, refused := e.refused[item.content]
	return refused || e.stopped[item.id]
}

// refuse makes automatic download leave a content to the user. When there are
// maxRefused of them, the oldest tenth is forgotten.
func (e *Engine) refuse(c Content) {
	if len(e.refused) >= maxRefused {
		oldest := slices.Sorted(maps.Values(e.refused))[maxRefused/10]
		maps.DeleteFunc(e.refused, func(_ Content, order int) bool { return order < oldest })
	}
	e.refused[c] = e.nextOrder()
}

func (e *Engine) pull(items []*receivedItem) {
	linked := e.conn != nil && e.conn.open
	var offered []*receivedItem
	for _, item := range items {
		if item.state != StateAvailable && item.state != StateFailed || linked && item.conn != e.conn {
			continue
		}
		delete(e.stopped, item.id)
		delete(e.refused, item.content)
		if linked {
			offered = append(offered, item)
		} else {
			item.waiting = true
			e.setReceivedState(item, StatePulled, "")
		}
	}
	e.open(offered)
}

// open opens items of the current link in the sink, which gives their offsets,
// and then asks the peer for them.
func (e *Engine) open(items []*receivedItem) {
	var streams []*inStream
	for _, item := range items {
		if item.stream != nil {
			continue // named twice
		}
		s := &inStream{conn: e.conn, item: item, open: true}
		s.ctx, s.cancel = context.WithCancel(context.Background())
		item.stream, item.waiting, item.failure = s, false, ""
		streams = append(streams, s)
		e.setReceivedState(item, StatePulled, "")
	}
	if len(streams) == 0 {
		return
	}
	e.receiver <- func() {
		openings := make([]opening, len(streams))
		for i, s := range streams {
			o := opening{stream: s, err: s.ctx.Err()}
			if o.err == nil {
				o.offset, o.err = e.sink.Open(s.item.id, s.item.content)
				s.inSink = o.err == nil
			}
			openings[i] = o
		}
		e.hand(func() { e.onOpened(openings) })
	}
}

// onOpened sends the pull of the streams that are still wanted. Only now they
// get their numbers, so the numbers rise in the order of the pulls.
func (e *Engine) onOpened(openings []opening) {
	var pulls []PullItem
	for _, o := range openings {
		s := o.stream
		switch {
		case !s.open:
		case o.err != nil:
			e.failReceived(s, sinkReason(o.err))
		default:
			s.conn.lastStream++
			s.number, s.offset = s.conn.lastStream, o.offset
			s.conn.streams[s.number] = s
			pulls = append(pulls, PullItem{ID: s.item.id, Offset: s.offset, Stream: s.number})
		}
	}
	for _, m := range SplitPull(pulls) {
		e.tell(m)
	}
}

// onFrame takes a data frame. A frame that is dropped counts as disposed at
// once, any other when the receive worker is done with it.
func (e *Engine) onFrame(frame []byte) {
	number, content, ok := ParseFrame(frame)
	if !ok {
		return
	}
	c := e.conn
	n := int64(len(content))
	c.arrived += n
	s := c.streams[number]
	switch {
	case s == nil || s.finishing != nil:
		c.disposed += n
	case n == 0:
		e.onStreamEnd(s)
	case c.arrived-c.disposed > Window:
		c.disposed += n
		e.failReceived(s, ReasonProtocol)
	case s.offset+s.arrived+n > s.item.content.Size:
		c.disposed += n
		e.failReceived(s, ReasonSize)
	case s.arrived == 0 && len(c.begun) == maxBegun:
		c.disposed += n
		e.failReceived(s, ReasonProtocol)
	default:
		if s.arrived == 0 {
			c.begun[s] = true
			e.setReceivedState(s.item, StateReceiving, "")
		}
		s.arrived += n
		e.queue(s, content)
	}
	e.sendCredit(c)
}

// queue hands content to the receive worker, or keeps it while it is small and
// other content of the stream is on its way.
func (e *Engine) queue(s *inStream, content []byte) {
	if s.queued > 0 && len(content) < smallContent {
		s.pending = append(s.pending, content...)
		if len(s.pending) >= smallContent {
			e.queuePending(s)
		}
		return
	}
	e.queuePending(s)
	e.queueContent(s, content)
}

func (e *Engine) queuePending(s *inStream) {
	if len(s.pending) > 0 {
		e.queueContent(s, s.pending)
		s.pending = nil
	}
}

func (e *Engine) queueContent(s *inStream, content []byte) {
	s.queued++
	e.receiver <- func() {
		err := e.store(s, content)
		e.hand(func() { e.onStored(s, int64(len(content)), err) })
	}
}

// store runs in the receive worker.
func (e *Engine) store(s *inStream, content []byte) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.failure == nil { // otherwise there would be a gap
		s.failure = e.sink.Write(s.item.id, content)
	}
	return s.failure
}

func (e *Engine) onStored(s *inStream, n int64, err error) {
	s.queued--
	s.conn.disposed += n
	e.sendCredit(s.conn)
	switch {
	case !s.open:
	case err == nil:
		s.stored += n
		e.markProgress(s.item.id)
		if s.queued == 0 {
			e.queuePending(s)
		}
	case s.finishing == nil: // otherwise the final step has the error too
		e.failReceived(s, sinkReason(err))
	}
}

// onStreamEnd begins the final step: what is left to store, and then the
// finished file. The next items wait behind it, so that small ones do not keep
// many files open.
func (e *Engine) onStreamEnd(s *inStream) {
	if s.offset+s.arrived != s.item.content.Size {
		e.failReceived(s, ReasonSize)
		return
	}
	delete(s.conn.begun, s)
	e.queuePending(s)
	s.finishing = make(chan struct{})
	e.finishing[s.item.content] = s.finishing
	e.receiver <- func() {
		var file StoredFile
		err := s.failure
		if err == nil {
			file, err = e.sink.Finish(s.item.id)
		}
		e.hand(func() { e.onFinished(s, file, err) })
	}
}

// onFinished takes the result of the final step. The link of the stream may be
// gone, and the item may have been withdrawn or offered on a new link.
func (e *Engine) onFinished(s *inStream, file StoredFile, err error) {
	item := s.item
	if e.finishing[item.content] == s.finishing {
		delete(e.finishing, item.content)
	}
	switch {
	case err == nil:
		e.onFileStored(file)
		s.close()
		e.setDone(item, file.Name)
	case item.withdrawn:
		e.closeIn(s, true)
		e.removeReceived(item)
	default:
		if s.conn != e.conn {
			s.number = 0 // it means nothing on another link
		}
		e.failReceived(s, sinkReason(err))
	}
	e.receiver <- func() { close(s.finishing) } // when a failed item is suspended
	if e.closing {
		e.endReceiver()
	}
}

// sendCredit tells the peer how much was stored or dropped, after each
// CreditStep and when nothing is left in the queue.
func (e *Engine) sendCredit(c *connection) {
	if c == nil || c != e.conn || !c.open || c.disposed == c.reported {
		return
	}
	// The count only grows, so one credit after a pause stands for all before.
	if (c.disposed == c.arrived || c.disposed-c.reported >= CreditStep) && !e.controlBusy() {
		c.reported = c.disposed
		e.tell(Credit{Bytes: c.disposed})
	}
}

// close forgets the stream. Frames of it that still arrive or wait are dropped.
func (s *inStream) close() {
	s.open = false
	s.cancel()
	s.item.stream = nil
	delete(s.conn.streams, s.number)
	delete(s.conn.begun, s)
	s.conn.disposed += int64(len(s.pending))
	s.pending = nil
}

// closeIn closes a stream and ends its use of the sink. The receive worker
// does this after the opening of the item and before any later one.
func (e *Engine) closeIn(s *inStream, discard bool) {
	s.close()
	e.sendCredit(s.conn) // for the content that waited to be queued
	item, shared := s.item, discard && e.isShared(s.item)
	e.endUse(item.content, func() {
		switch {
		case !discard:
			// What cannot be kept is received again.
			_ = e.sink.Suspend(item.id)
		case s.inSink || !shared:
			_ = e.sink.Discard(item.id, item.content)
		}
	})
}

// endUse queues the last job of an item in the receive worker. A lookup of the
// same content waits for it.
func (e *Engine) endUse(c Content, job func()) {
	ended := make(chan struct{})
	e.ending[c] = ended
	e.receiver <- func() {
		job()
		close(ended)
		e.hand(func() {
			if e.ending[c] == ended {
				delete(e.ending, c)
			}
		})
	}
}

// isShared reports whether another unfinished item has the same content. The
// sink cannot tell whose bytes it holds when an item is not open, so they stay
// for the other one.
func (e *Engine) isShared(item *receivedItem) bool {
	return slices.ContainsFunc(e.alike[item.content], func(other *receivedItem) bool {
		return other != item && !other.finished && other.state != StateDismissed
	})
}

// failReceived ends a stream with an error of this side.
func (e *Engine) failReceived(s *inStream, reason string) {
	if s.item.conn == e.conn {
		e.tell(Fail{ID: s.item.id, Reason: reason, Stream: s.number})
	}
	e.closeIn(s, reason == ReasonSize)
	e.refuse(s.item.content)
	s.item.failure = reason
	e.setReceivedState(s.item, StateFailed, reason)
}

func (e *Engine) setReceivedState(item *receivedItem, state State, reason string) {
	item.state = state
	e.onEvent(ReceivedState{ID: item.id, State: state, Reason: reason})
}

// setDone marks an item as finished and tells the peer.
func (e *Engine) setDone(item *receivedItem, savedAs string) {
	if item.conn == e.conn {
		e.tell(Ack{ID: item.id})
	}
	item.state, item.finished = StateDone, true
	e.onEvent(ReceivedState{ID: item.id, State: StateDone, SavedAs: savedAs})
}

func (e *Engine) removeReceived(item *receivedItem) {
	e.forget(item)
	e.onEvent(OfferRemoved{ID: item.id})
}

func (e *Engine) forget(item *receivedItem) {
	delete(e.received, item.id)
	alike := slices.DeleteFunc(e.alike[item.content], func(other *receivedItem) bool { return other == item })
	if len(alike) > 0 {
		e.alike[item.content] = alike
	} else {
		delete(e.alike, item.content)
	}
}

func (e *Engine) stop(item *receivedItem) {
	s := item.stream
	switch {
	case s == nil && !item.waiting, s != nil && s.finishing != nil:
		return
	case s != nil:
		if s.number != 0 {
			e.tell(Stop{ID: item.id})
		}
		e.closeIn(s, false)
	}
	item.waiting = false
	e.stopped[item.id] = true
	e.refuse(item.content)
	e.setReceivedState(item, StateAvailable, "")
}

func (e *Engine) dismiss(item *receivedItem) {
	if item.state == "" || item.state == StateDismissed || item.stream != nil && item.stream.finishing != nil {
		return
	}
	item.waiting = false
	if !item.finished {
		if item.conn == e.conn {
			e.tell(Decline{ID: item.id})
		}
		e.release(item)
		e.refuse(item.content)
	}
	e.setReceivedState(item, StateDismissed, "")
}

// release closes the stream of an item, if one is open, and deletes what is
// stored of it. What cannot be deleted expires.
func (e *Engine) release(item *receivedItem) {
	switch {
	case item.stream != nil:
		e.closeIn(item.stream, true)
	case !e.isShared(item):
		e.endUse(item.content, func() { _ = e.sink.Discard(item.id, item.content) })
	}
}

func (e *Engine) onWithdraw(m Withdraw) {
	item := e.received[m.ID]
	if item == nil || item.conn != e.conn || item.finished || item.state == StateDismissed {
		return
	}
	if item.stream != nil && item.stream.finishing != nil {
		item.withdrawn = true // counts when the final step fails
		return
	}
	e.release(item)
	if item.state == "" {
		e.forget(item) // not shown yet
		return
	}
	e.removeReceived(item)
}

// onReceivedFail takes the failure of a received item at the peer. A failure
// of an earlier pull can arrive after a stop and a new pull.
func (e *Engine) onReceivedFail(m Fail) {
	s := e.conn.streams[m.Stream]
	if s == nil || s.item.id != m.ID || s.finishing != nil {
		return
	}
	reason := knownReason(m.Reason)
	e.closeIn(s, reason == ReasonSize)
	if reason != ReasonChanged { // a new offer of the file follows
		e.refuse(s.item.content)
	}
	e.setReceivedState(s.item, StateFailed, reason)
}

// sinkReason returns the reason that tells the peer about an error of a Sink.
func sinkReason(err error) string {
	switch {
	case errors.Is(err, ErrSpace):
		return ReasonSpace
	case errors.Is(err, ErrSize):
		return ReasonSize
	case errors.Is(err, ErrInUse):
		return ReasonInUse
	default:
		return ReasonWrite
	}
}
