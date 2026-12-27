package transfer

// Event is something that a user interface shows. It is one of the event types
// of this package.
type Event any

// State is the state of an item in OwnState and ReceivedState.
type State string

// States of an own item. OwnItem reports a new one, which is StateOffered.
const (
	StateOffered   State = "offered"
	StateQueued    State = "queued"
	StateSending   State = "sending"
	StateSent      State = "sent"
	StateDelivered State = "delivered"
	StateDeclined  State = "declined"
)

// States of a received item. OfferReceived reports a new one, which is
// StateAvailable.
const (
	StateAvailable   State = "available"
	StatePulled      State = "pulled"
	StateReceiving   State = "receiving"
	StateInterrupted State = "interrupted"
	StateDone        State = "done"
	StateDismissed   State = "dismissed"
)

// StateFailed is a state of own and of received items.
const StateFailed State = "failed"

// ReasonSessionEnded is the reason of a received item that the end of the
// session stopped. It continues when the same peer offers it again. It is never
// sent to a peer.
const ReasonSessionEnded = "sessionEnded"

// ReasonWatch is the reason of an added folder that cannot be watched. It is
// never sent to a peer.
const ReasonWatch = "watch"

// ReasonDuplicate is the reason of an added folder that is already added, maybe
// under another path that leads to it. It is never sent to a peer.
const ReasonDuplicate = "duplicate"

// ReasonUnknown stands in events for a reason of the peer that this version
// does not know.
const ReasonUnknown = "unknown"

// LinkOpened reports that the handshake with a peer has succeeded. It comes
// before all events that follow from the link: new offers, the removal of
// earlier ones, and downloads that continue.
type LinkOpened struct {
	// DeviceID is that of the peer.
	DeviceID string
}

// LinkEnded reports the end of the link of the last LinkOpened, for any reason.
// It comes before the states of items that change because of that: own items
// that are StateOffered again and received ones that are StateInterrupted or
// StateFailed. There is exactly one for each LinkOpened.
type LinkEnded struct{}

// OffersEnded reports that the first offers of the peer on this link are
// complete: every item that the peer had when the link opened is known by now,
// from an OfferReceived or from an earlier link, and OfferRemoved has come for
// the items that the peer no longer offers. A later OfferReceived is for
// something that the peer added since. OffersEnded comes at most once between
// LinkOpened and LinkEnded, and not at all when the link ends too early.
type OffersEnded struct{}

// OwnItem reports a new item in the list of own items. Text is set for
// KindText, Name and Size for KindFile.
type OwnItem struct {
	ID      string
	AddedID string
	Kind    string
	Name    string
	Size    int64
	Text    string
}

// OwnItemRemoved reports that an own item left the list.
type OwnItemRemoved struct {
	ID      string
	AddedID string
}

// OwnState reports a new state of an own item. Reason is set for StateFailed. A
// peer can pull an item again after StateDelivered. The item then ends in
// StateDelivered once more, however that pull ends, and this is no new delivery:
// before one to a peer that does not have the item, StateOffered comes.
type OwnState struct {
	ID      string
	AddedID string
	State   State
	Reason  string
}

// AddedProblem reports that something the user added is not offered. Path is
// the name for a Source. Reason is ReasonRead for a file or a folder that cannot
// be read, or for a single file that is gone after a change took its item from
// the list, and ReasonName for a file whose name is longer than 1,024 bytes. For
// a folder, Path can be a file or a subfolder in it. ReasonWatch means that this
// folder cannot be watched or read: the files that can be read are still
// offered, but changes are found only every 2 seconds. ReasonDuplicate means that
// nothing is offered for this folder.
type AddedProblem struct {
	AddedID string
	Path    string
	Reason  string
}

// OfferReceived reports a new item of the peer. Name is cleaned. Held is how
// many bytes of the item are stored already. Replaces is the ID of a listed
// item with the same content whose place this one takes, or empty. No
// OfferRemoved follows for that item.
type OfferReceived struct {
	ID       string
	Kind     string
	Name     string
	Size     int64
	Held     int64
	Text     string
	Replaces string
}

// OfferRemoved reports that the peer no longer offers an item.
type OfferRemoved struct {
	ID string
}

// ReceivedState reports a new state of a received item. StateInterrupted
// follows from the loss of a link, and the item continues when the same peer
// offers it again. Reason is set for
// StateFailed. SavedAs is set for a file in StateDone: its path inside the
// download directory, with "/" separators.
type ReceivedState struct {
	ID      string
	State   State
	Reason  string
	SavedAs string
}

// Progress reports how many bytes of an item are transferred, those of earlier
// transfers included. Own tells the direction. It is for display only.
type Progress struct {
	ID    string
	Own   bool
	Bytes int64
	Size  int64
}
