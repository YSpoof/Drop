package transfer

import (
	"context"
	"errors"
	"io"
	"slices"
)

// errNotSent means that a stream ended because it was closed or the link is
// gone. This is no failure of the item.
var errNotSent = errors.New("transfer: stream closed")

// outStream is one pull of an own item. The fields of the first group do not
// change, and the loop owns those of the second.
type outStream struct {
	conn   *connection
	item   *ownItem
	number uint32
	offset int64
	ctx    context.Context // ends when the stream is closed
	cancel context.CancelFunc
	// grant answers each request of the send worker for the window once: may
	// it send the content it has read?
	grant chan bool

	open     bool
	credited int64 // content bytes of this stream that the peer has credited
}

// sentRange is a run of content bytes of one stream that the peer has not
// credited yet.
type sentRange struct {
	stream *outStream
	bytes  int64
}

func (e *Engine) onPull(m Pull) {
	c := e.conn
	for _, want := range m.Items {
		higher := want.Stream > c.lastPulled
		c.lastPulled = max(c.lastPulled, want.Stream)
		item := e.offered(want.ID)
		if item == nil || item.source == nil {
			continue
		}
		// A peer that pulls an item again without closing its stream breaks
		// the protocol too.
		if !higher || want.Offset > item.content.Size || item.stream != nil {
			e.failOwn(item, ReasonProtocol, want.Stream)
			continue
		}
		s := &outStream{conn: c, item: item, number: want.Stream, offset: want.Offset, grant: make(chan bool, 1), open: true}
		s.ctx, s.cancel = context.WithCancel(context.Background())
		item.stream = s
		c.pulled = append(c.pulled, s)
		e.setOwnState(item, StateQueued, "")
	}
	e.sendNext()
}

// sendNext gives the send worker the next pulled item when it is idle.
func (e *Engine) sendNext() {
	c := e.conn
	if c == nil || e.sending || len(c.pulled) == 0 {
		return
	}
	s := c.pulled[0]
	c.pulled = c.pulled[1:]
	e.sending = true
	e.setOwnState(s.item, StateSending, "")
	e.sender <- func() {
		unsent, err := e.send(s)
		e.hand(func() { e.onSendEnd(s, unsent, err) })
	}
}

// send runs in the send worker. It sends the content of a stream and its end.
// The second result is errNotSent or an error of the source. The first one is
// the number of bytes that the loop has granted and that were not sent.
func (e *Engine) send(s *outStream) (unsent int, err error) {
	if s.ctx.Err() != nil {
		return 0, errNotSent
	}
	reader, err := s.item.source.Open(s.offset)
	if err != nil {
		return 0, err
	}
	defer reader.Close()

	link := s.conn.link
	if size := link.FrameSize(); len(e.frame) != size {
		e.frame = make([]byte, size)
	}
	PutFrameHeader(e.frame, s.number)
	for {
		n, err := io.ReadFull(reader, e.frame[FrameHeaderSize:])
		if n == 0 && err == io.EOF {
			// Only now, after the last content was sent, the source has checked
			// that the file is unchanged.
			if link.SendFrame(s.ctx, EndFrame(s.number)) != nil {
				return 0, errNotSent
			}
			return 0, nil
		}
		if err != nil && err != io.ErrUnexpectedEOF {
			return 0, err
		}
		e.hand(func() { e.onSendRequest(s, n) })
		select {
		case granted := <-s.grant:
			if !granted {
				return 0, errNotSent
			}
		case <-e.done: // after a panic
			return 0, errNotSent
		}
		if link.SendFrame(s.ctx, e.frame[:FrameHeaderSize+n]) != nil {
			return n, errNotSent
		}
	}
}

// onSendRequest takes the request of the send worker to send n content bytes.
func (e *Engine) onSendRequest(s *outStream, n int) {
	if !s.open {
		s.grant <- false
		return
	}
	s.conn.waiting, s.conn.wanted = s, int64(n)
	e.grantWindow()
}

// grantWindow answers the waiting request when the window has room for it. The
// bytes count as sent from here on, so a credit for them can never come early.
func (e *Engine) grantWindow() {
	c := e.conn
	s := c.waiting
	if s == nil || c.sent+c.wanted-c.credited > Window {
		return
	}
	c.waiting = nil
	c.sent += c.wanted
	if last := len(c.ranges) - 1; last >= 0 && c.ranges[last].stream == s {
		c.ranges[last].bytes += c.wanted
	} else {
		c.mergeRanges()
		c.ranges = append(c.ranges, sentRange{s, c.wanted})
	}
	s.grant <- true
}

// mergeRanges joins the last ranges whose streams are closed. Their progress is
// not reported anymore, so a peer that pulls and stops an item again and again
// without a credit cannot make the list grow.
func (c *connection) mergeRanges() {
	for last := len(c.ranges) - 1; last > 0 && !c.ranges[last].stream.open && !c.ranges[last-1].stream.open; last-- {
		c.ranges[last-1].bytes += c.ranges[last].bytes
		c.ranges = c.ranges[:last]
	}
}

func (e *Engine) onSendEnd(s *outStream, unsent int, err error) {
	e.sending = false
	if unsent > 0 {
		// No later stream has got a grant yet, so the bytes are in the last
		// range.
		s.conn.sent -= int64(unsent)
		if last := len(s.conn.ranges) - 1; last >= 0 {
			s.conn.ranges[last].bytes -= int64(unsent)
			if s.conn.ranges[last].bytes <= 0 {
				s.conn.ranges = s.conn.ranges[:last]
			}
		}
	}
	switch {
	case !s.open:
	case err == errNotSent:
		return // The link has ended. The control channel will tell the loop.
	case errors.Is(err, ErrChanged):
		e.failOwn(s.item, ReasonChanged, s.number)
		e.replaceChanged(s.item)
	case err != nil:
		e.failOwn(s.item, ReasonRead, s.number)
	default:
		e.setOwnState(s.item, StateSent, "")
	}
	e.sendNext()
}

// closeOut ends the stream of an own item, if one is open. The bytes that were
// sent stay in the window until the peer credits them.
func (e *Engine) closeOut(item *ownItem) {
	s := item.stream
	if s == nil {
		return
	}
	item.stream = nil
	s.open = false
	s.cancel()
	if item.state == StateQueued {
		// Mostly the first one, when many items end in their order.
		if i := slices.Index(s.conn.pulled, s); i == 0 {
			s.conn.pulled = s.conn.pulled[1:]
		} else if i > 0 {
			s.conn.pulled = slices.Delete(s.conn.pulled, i, i+1)
		}
	}
	if s.conn.waiting == s {
		s.conn.waiting = nil
		s.grant <- false
	}
}

// endOwn ends the transfer of an own item, if one runs, with a new state. An
// item that the peer has acknowledged stays delivered, however a later pull of
// it ends.
func (e *Engine) endOwn(item *ownItem, state State, reason string) {
	e.closeOut(item)
	if item.answers[e.conn.peer.DeviceID] == StateDelivered {
		if item.state == StateDelivered {
			return
		}
		state, reason = StateDelivered, ""
	}
	e.setOwnState(item, state, reason)
}

// failOwn ends the transfer of an own item with an error of this side.
func (e *Engine) failOwn(item *ownItem, reason string, stream uint32) {
	e.closeOut(item)
	e.tell(Fail{ID: item.id, Reason: reason, Stream: stream})
	if reason == ReasonChanged {
		e.setOwnState(item, StateFailed, reason) // It leaves the list.
		return
	}
	e.endOwn(item, StateFailed, reason)
}

func (e *Engine) onCredit(m Credit) {
	c := e.conn
	if m.Bytes <= c.credited || m.Bytes > c.sent {
		return
	}
	left := m.Bytes - c.credited
	c.credited = m.Bytes
	for left > 0 && len(c.ranges) > 0 {
		first := &c.ranges[0]
		n := min(left, first.bytes)
		left -= n
		first.bytes -= n
		first.stream.credited += n
		if first.stream.open {
			e.markProgress(first.stream.item.id)
		}
		if first.bytes == 0 {
			c.ranges = c.ranges[1:]
		}
	}
	e.grantWindow()
}

// onAnswer takes an ack or a decline. The peer does not get the item again
// while it keeps its state. A decline does not take back an ack.
func (e *Engine) onAnswer(id string, answer State) {
	if item := e.offered(id); item != nil {
		if device := e.conn.peer.DeviceID; item.answers[device] != StateDelivered {
			item.answers[device] = answer
		}
		e.endOwn(item, answer, "")
	}
}

func (e *Engine) onStop(m Stop) {
	if item := e.offered(m.ID); item != nil && item.stream != nil {
		item.holder = ""
		e.endOwn(item, StateOffered, "")
	}
}

// onOwnFail takes the failure of an own item at the peer. It has a stream only
// when it ends one. A returned peer repeats it, because it can be lost with the
// link.
func (e *Engine) onOwnFail(item *ownItem, m Fail) {
	if m.Stream != 0 && (item.stream == nil || item.stream.number != m.Stream) {
		return
	}
	reason := knownReason(m.Reason)
	if item.state == StateFailed && item.reason == reason {
		return
	}
	e.endOwn(item, StateFailed, reason)
}

// knownReason returns the reason of the peer for an event.
func knownReason(reason string) string {
	switch reason {
	case ReasonRead, ReasonChanged, ReasonWrite, ReasonSpace, ReasonSize, ReasonName, ReasonInUse, ReasonProtocol:
		return reason
	default:
		return ReasonUnknown
	}
}
