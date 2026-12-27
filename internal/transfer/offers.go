package transfer

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
)

// ErrTextSize means that a text is empty or longer than MaxTextSize.
var ErrTextSize = errors.New("transfer: a text must have 1 to 16384 bytes")

// ownItem is an item that this side offers.
type ownItem struct {
	id      string
	addedID string
	order   int
	path    string     // of a file that is offered again after a change, or empty
	folder  *ownFolder // nil for what was not found in an added folder
	stamp   fileStamp  // of a file in a folder when it settled
	stale   bool       // the file in the folder changed or is gone since it was sent
	source  Source     // nil for a text
	content Content
	text    string

	state   State
	answers map[string]State // StateDelivered or StateDeclined, by device
	conn    *connection      // the link it was last offered on
	stream  *outStream       // open from a pull until the item ends
	reason  string           // of StateFailed
	// holder is the device that has the whole content or may have it: the ack can
	// be lost with the link and come on a later one. When its stop is lost, it
	// stays the holder until it pulls the item again or another peer connects.
	holder string
}

func (i *ownItem) position() int { return i.order }

// receivedItem is an item that the peer offers.
type receivedItem struct {
	id      string
	order   int
	kind    string
	name    string  // cleaned
	content Content // of a text only the device
	text    string
	session string // of the sender when it was last offered

	state     State       // empty until the lookup has answered
	conn      *connection // the link it was last offered on
	stream    *inStream   // open from a pull until the item ends
	failure   string      // the reason when this side failed the last transfer
	waiting   bool        // is pulled when its sender offers it again
	finished  bool        // stays true when the item is dismissed
	withdrawn bool        // during the final step
}

func (i *receivedItem) position() int { return i.order }

// AddFile offers the file at path under its base name. It returns the AddedID
// of the events of this file. AddedProblem reports a file that cannot be read
// or whose name is too long. A file that changes before it is sent completely
// is offered again as a new item, with the same AddedID.
func (e *Engine) AddFile(path string) (addedID string) {
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	return e.add(path, func() (*ownItem, error) { return newFileItem(path) })
}

func newFileItem(path string) (*ownItem, error) {
	source, err := NewFileSource(path, filepath.Base(path))
	if err != nil {
		return nil, err
	}
	return &ownItem{path: path, source: source, content: source.Content()}, nil
}

// AddSource offers any other file. It returns the AddedID of its events. The
// file is not offered again after a change.
func (e *Engine) AddSource(source Source) (addedID string) {
	return e.add(source.Content().Name, func() (*ownItem, error) {
		return &ownItem{source: source, content: source.Content()}, nil
	})
}

// AddText offers a text without the characters that CleanText removes. It
// returns the AddedID of its events, or ErrTextSize.
func (e *Engine) AddText(text string) (addedID string, err error) {
	text = CleanText(strings.ToValidUTF8(text, "\uFFFD"))
	if len(text) == 0 || len(text) > MaxTextSize {
		return "", ErrTextSize
	}
	return e.add("", func() (*ownItem, error) { return &ownItem{text: text}, nil }), nil
}

// add runs load in the lookup worker, which keeps the items in the order in
// which they were added.
func (e *Engine) add(path string, load func() (*ownItem, error)) (addedID string) {
	addedID = newID()
	e.do(func() {
		e.adding[addedID] = true
		e.lookup <- func() {
			if e.ctx.Err() != nil {
				return
			}
			item, err := load()
			e.hand(func() { e.onAdded(addedID, path, item, err) })
		}
	})
	return addedID
}

// onAdded takes an item that was read, or the reason why it was not.
func (e *Engine) onAdded(addedID, path string, item *ownItem, err error) {
	if !e.adding[addedID] {
		return // removed in the meantime
	}
	delete(e.adding, addedID)
	switch {
	case err != nil:
		e.onEvent(AddedProblem{AddedID: addedID, Path: path, Reason: ReasonRead})
	case len(item.content.Name) > maxNameBytes:
		e.onEvent(AddedProblem{AddedID: addedID, Path: path, Reason: ReasonName})
	default:
		e.addItem(addedID, item)
	}
}

// addItem puts a new item into the list and offers it.
func (e *Engine) addItem(addedID string, item *ownItem) {
	item.id, item.addedID, item.order, item.state = newID(), addedID, e.nextOrder(), StateOffered
	item.answers = map[string]State{}
	e.own[item.id] = item
	event := OwnItem{ID: item.id, AddedID: addedID, Kind: KindText, Text: item.text}
	if item.source != nil {
		event.Kind, event.Name, event.Size = KindFile, item.content.Name, item.content.Size
	}
	e.onEvent(event)
	if e.conn != nil && e.conn.open {
		e.conn.offers = append(e.conn.offers, item)
		e.sendOffers()
	}
}

// Remove takes back the item with this ID, or everything with this AddedID. An
// added folder is no longer watched then. A single file of a folder is not
// offered again as long as the folder is watched, also when it changes. But an
// item that was sent before its file changed is only an old version: the file
// itself stays offered. The ID of an item that has just left the list for a
// change stands for the new version.
func (e *Engine) Remove(id string) {
	e.do(func() {
		if addedID, changed := e.changed[id]; changed {
			id = addedID
		}
		delete(e.adding, id)
		if item := e.own[id]; item != nil {
			e.removeOwn(item)
			if item.folder != nil {
				item.folder.ignore(item)
			}
			return
		}
		for _, folder := range e.folders {
			for _, item := range folder.replaced {
				if item.id == id {
					folder.ignore(item)
					return
				}
			}
		}
		if folder := e.folders[id]; folder != nil {
			e.closeFolder(folder)
		}
		for _, item := range inOrder(e.own) {
			if item.addedID == id {
				e.removeOwn(item)
			}
		}
		e.onSettled(id)
	})
}

func (e *Engine) removeOwn(item *ownItem) {
	e.closeOut(item)
	delete(e.own, item.id)
	if item.folder != nil && !item.stale {
		item.folder.replaced[item.path] = item
	}
	// Also when the peer has it: it could pull the item again.
	if item.conn == e.conn {
		e.tell(Withdraw{ID: item.id})
	}
	e.onEvent(OwnItemRemoved{ID: item.id, AddedID: item.addedID})
}

func (e *Engine) setOwnState(item *ownItem, state State, reason string) {
	switch state {
	case StateSent, StateDelivered:
		item.holder = e.conn.peer.DeviceID
	case StateOffered: // also follows a lost link
	default:
		item.holder = ""
	}
	item.state, item.reason = state, reason
	e.onEvent(OwnState{ID: item.id, AddedID: item.addedID, State: state, Reason: reason})
}

// sendOffers sends the waiting offers. It pauses while the control channel is
// full: only offers can be many without a request of the peer.
func (e *Engine) sendOffers() {
	c := e.conn
	if c == nil || !c.open {
		return
	}
	for len(c.offers) > 0 {
		if e.controlBusy() {
			return
		}
		item := c.offers[0]
		c.offers = c.offers[1:]
		switch {
		case item == nil:
			e.tell(OffersEnd{})
		case e.own[item.id] == item:
			e.offer(item)
		}
	}
}

func (e *Engine) offer(item *ownItem) {
	var m Message = TextOffer{ID: item.id, Text: item.text}
	if item.source != nil {
		c := item.content
		m = FileOffer{ID: item.id, Name: c.Name, Size: c.Size, MTime: c.MTime, Head: c.Head}
	}
	e.tell(m)
	item.conn = e.conn
}

// offered returns the own item that a message of the peer names, or nil when
// it is not offered on this link.
func (e *Engine) offered(id string) *ownItem {
	if item := e.own[id]; item != nil && item.conn == e.conn {
		return item
	}
	return nil
}

func (e *Engine) onFileOffer(m FileOffer) {
	if !e.isNewOffer(m.ID) {
		return
	}
	name, ok := CleanName(m.Name)
	if !ok {
		e.tell(Fail{ID: m.ID, Reason: ReasonName})
		return
	}
	e.lookUp(&receivedItem{id: m.ID, kind: KindFile, name: name, content: Content{
		DeviceID: e.conn.peer.DeviceID, Name: m.Name, Size: m.Size, MTime: m.MTime, Head: m.Head,
	}})
}

func (e *Engine) onTextOffer(m TextOffer) {
	if e.isNewOffer(m.ID) {
		e.lookUp(&receivedItem{id: m.ID, kind: KindText, text: m.Text, content: Content{DeviceID: e.conn.peer.DeviceID}})
	}
}

// isNewOffer reports whether an identifier may be used for an offer, and
// remembers it for this link.
func (e *Engine) isNewOffer(id string) bool {
	if e.conn.known[id] || e.own[id] != nil {
		return false
	}
	e.conn.known[id] = true
	return true
}

// lookUp takes an offer. The lookup worker looks what the disk has of a new
// item. Texts take the same way, so that the items keep the order of their
// offers.
func (e *Engine) lookUp(item *receivedItem) {
	if known := e.received[item.id]; known != nil {
		e.takeAgain(known, item)
		return
	}
	c := e.conn
	item.order, item.conn, item.session = e.nextOrder(), c, c.peer.SessionID
	e.received[item.id] = item
	if item.kind == KindFile {
		e.alike[item.content] = append(e.alike[item.content], item)
	}
	// They decide whether the content is stored, and how much of it is held.
	finishing, ending := e.finishing[item.content], e.ending[item.content]
	e.lookup <- func() {
		await(c.ctx, finishing, ending)
		if c.ctx.Err() != nil {
			return
		}
		var file StoredFile
		var stored bool
		var held int64
		if item.kind == KindFile {
			if file, stored = e.sink.Find(item.content); !stored {
				held = e.sink.Held(item.content)
			}
		}
		e.hand(func() {
			// The offer may be withdrawn or its link lost in the meantime.
			if e.received[item.id] == item {
				e.takeNew(item, file, stored, held)
			}
		})
	}
}

// await returns when the channels that are not nil are closed, or when ctx ends.
func await(ctx context.Context, channels ...chan struct{}) {
	for _, channel := range channels {
		if channel == nil {
			continue
		}
		select {
		case <-channel:
		case <-ctx.Done():
			return
		}
	}
}

// takeNew shows a new item, unless its sender has only lost the memory that
// this side has it.
func (e *Engine) takeNew(item *receivedItem, file StoredFile, stored bool, held int64) {
	if stored && e.finishedBefore(item) {
		item.state, item.finished = StateDismissed, true
		e.tell(Ack{ID: item.id})
		return
	}
	replaced := e.replacedBy(item)
	event := OfferReceived{
		ID: item.id, Kind: item.kind, Name: item.name, Size: item.content.Size, Held: held, Text: item.text,
	}
	if replaced != nil {
		event.Replaces = replaced.id
		e.forget(replaced)
	}
	item.state = StateAvailable
	e.onEvent(event)
	switch {
	case stored || item.kind == KindText:
		e.setDone(item, file.Name)
	case replaced != nil || e.autoDownload && !e.unwanted(item):
		e.open([]*receivedItem{item})
	}
}
