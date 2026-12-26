package tui

import (
	"context"
	"sync"

	"drop/internal/text"
)

// Session is one CLI session: a transfer engine and the host or guest session
// that feeds it. The screens and quick mode know both only through it.
//
// A session starts with either Host or Join, called once. AddFile, AddFolder
// and SetAutoDownload may be called before. No method but End waits for the
// network or the peer. After a SessionEndedEvent only End has an effect.
//
// A panic in a goroutine of the engine would end the process with the terminal
// in raw mode. The implementation therefore recovers in every goroutine it
// starts and reports the panic as a FailureEvent.
type Session interface {
	// Host asks the server for a code and waits for a peer.
	Host()
	// Join joins the session of a code.
	Join(code string)
	// End gives up the code of a host, tells the peer, stops all transfers and
	// releases every resource. It returns when that is done or ctx has ended.
	// It is called exactly once, also after a SessionEndedEvent, and no event
	// follows its return.
	End(ctx context.Context)

	// AddFile offers a file and returns the AddedID of its events. A file that
	// cannot be read is reported with an AddedProblemEvent.
	AddFile(path string) (addedID string)
	// AddFolder offers the files of a folder and watches it until it is removed
	// or the session ends. It returns the AddedID of its events.
	AddFolder(path string) (addedID string)
	// Remove takes back own items. An identifier is the ID of an item or an
	// AddedID, which stands for everything that was added with it.
	Remove(ids ...string)

	// Pull downloads offers.
	Pull(ids ...string)
	// Stop cancels downloads, whose offers become available again.
	Stop(ids ...string)
	// Dismiss declines offers and hides them.
	Dismiss(ids ...string)
	// SetAutoDownload switches the download of every offer without Pull on or
	// off. It is off at first.
	SetAutoDownload(on bool)
}

// NewSession creates the engine and session behind a Session. Received files
// go to downloadDir, which exists. The session calls emit for each event, one
// call at a time and in order; emit never waits.
type NewSession func(downloadDir string, emit func(Event)) Session

// Event is one of the event structs of this package, whose names end in Event.
// Own and received items have separate identifiers: the same ID can stand for
// one of each.
type Event any

// Kinds of item.
const (
	KindFile = "file"
	KindText = "text"
)

// States of LinkStateEvent.
const (
	LinkConnecting   = "connecting"
	LinkConnected    = "connected"
	LinkReconnecting = "reconnecting"
	// LinkWaiting occurs only on a host, which waits for the next peer.
	LinkWaiting = "waiting"
)

// States of OwnStateEvent.
const (
	OwnOffered   = "offered"
	OwnQueued    = "queued"
	OwnSending   = "sending"
	OwnSent      = "sent"
	OwnDelivered = "delivered"
	OwnDeclined  = "declined"
	OwnFailed    = "failed"
)

// States of ReceivedStateEvent.
const (
	ReceivedAvailable   = "available"
	ReceivedPulled      = "pulled"
	ReceivedReceiving   = "receiving"
	ReceivedInterrupted = "interrupted"
	ReceivedDone        = "done"
	ReceivedFailed      = "failed"
	ReceivedDismissed   = "dismissed"
)

// Outcomes of SessionEndedEvent.
const (
	OutcomeEnded             = "ended"
	OutcomeLost              = "lost"
	OutcomeUnreachable       = "unreachable"
	OutcomeUpdateNeeded      = "updateNeeded"
	OutcomeReplaced          = "replaced"
	OutcomeJoinFailed        = "joinFailed"
	OutcomeServerUnreachable = "serverUnreachable"
	OutcomeServerUnsupported = "serverUnsupported"
	OutcomeNoCode            = "noCode"
)

// ServerEvent reports that the signaling server was reached or lost.
type ServerEvent struct {
	Connected bool
	// ClientVersion is the newest client release and Version the build of the
	// server. Both are set when Connected is.
	ClientVersion int
	Version       string
}

// FailureEvent reports an internal failure, such as a panic, after which the
// session cannot go on: no other event follows. It ends the program, also when
// it comes from a session that was already left. Unlike other events it can be
// emitted from any goroutine and until End has returned.
type FailureEvent struct {
	// Detail is the cause, in the words of the failure.
	Detail string
}

// CodeEvent reports the code of a host, also when it replaces an earlier one.
type CodeEvent struct {
	Code string
}

// LinkStateEvent reports a change of the connection to the peer.
type LinkStateEvent struct {
	State    string
	DeviceID string
	PeerName string
	// LAN is set when both devices are on the same network.
	LAN bool
	// Peer is returned, restarted or new, and is set with LinkConnected.
	Peer string
	// Reason is unreachable, updateNeeded or left with LinkWaiting. With
	// LinkConnecting it is away while the host is away for a moment and the
	// session keeps trying to join, and "" otherwise.
	Reason string
	// PeerVersion is the protocol version of the peer, set with updateNeeded.
	PeerVersion int
}

// SessionEndedEvent is the last event of a session.
type SessionEndedEvent struct {
	Outcome string
	// Reason and RetryAfter, in seconds, belong to OutcomeJoinFailed. OutcomeLost
	// has the reason invalid when the code no longer leads to the host.
	Reason     string
	RetryAfter int
	// PeerVersion is the protocol version of the peer, set with
	// OutcomeUpdateNeeded.
	PeerVersion int
}

// OwnItemEvent reports a new own item, which is offered. A file that changed
// is removed and comes back as a new item with the same AddedID.
type OwnItemEvent struct {
	ID, AddedID string
	Kind        string
	// Name is the relative path of a file.
	Name string
	Size int64
	Text string
}

// OwnItemRemovedEvent reports that an own item is no longer offered.
type OwnItemRemovedEvent struct {
	ID, AddedID string
}

// OwnStateEvent reports the state of an own item. Reason is set with OwnFailed.
type OwnStateEvent struct {
	ID, AddedID   string
	State, Reason string
}

// AddedProblemEvent reports a problem with an added path. With the reason read
// the file cannot be read and with name its name is too long: neither is
// offered. With watch the folder cannot be watched and is scanned every 2
// seconds instead. With duplicate the folder is already added, and nothing is
// offered for this AddedID.
type AddedProblemEvent struct {
	AddedID      string
	Path, Reason string
}

// OfferReceivedEvent reports a new item of the peer, which is available.
type OfferReceivedEvent struct {
	ID   string
	Kind string
	// Name is the relative path of a file.
	Name string
	Size int64
	// Held is the number of bytes that an earlier download left on the disk.
	Held int64
	Text string
	// Replaces is the ID of a listed item with the same content whose row this
	// one takes over, or "". That item is interrupted, was pulled without a
	// link, or is a finished one of an earlier run. No OfferRemovedEvent
	// follows for it.
	Replaces string
}

// OfferRemovedEvent reports that the peer no longer offers an item.
type OfferRemovedEvent struct {
	ID string
}

// OffersEndedEvent reports that everything the peer had to offer when the link
// opened is known, and that OfferRemovedEvent has come for what it no longer
// offers. It comes at most once after each LinkConnected, and not at all when
// the link is lost before.
type OffersEndedEvent struct{}

// ReceivedStateEvent reports the state of a received item. Reason is set with
// ReceivedFailed. It is sessionEnded for a download that the end of the session
// stopped, reported before the SessionEndedEvent; the bytes on the disk stay, so
// the engine continues it when the same peer returns. SavedAs is the relative path of a stored file, set with
// ReceivedDone.
type ReceivedStateEvent struct {
	ID            string
	State, Reason string
	SavedAs       string
}

// ProgressEvent reports the bytes done of a running transfer. Own is set for an
// own item.
type ProgressEvent struct {
	ID          string
	Own         bool
	Bytes, Size int64
}

// OutcomeText is the sentence for the end of a session. protocolVersion and
// downloadLink are those of this client.
func OutcomeText(e SessionEndedEvent, protocolVersion int, downloadLink string) string {
	switch e.Outcome {
	case OutcomeJoinFailed:
		return text.JoinFailed(e.Reason, e.RetryAfter)
	case OutcomeUpdateNeeded:
		return updateText(e.PeerVersion, protocolVersion, downloadLink)
	case OutcomeServerUnsupported:
		return text.Unsupported(downloadLink)
	default:
		return text.SessionEnded(e.Outcome)
	}
}

// WaitingText is the sentence for the return of a host to waiting. See
// OutcomeText for the parameters.
func WaitingText(e LinkStateEvent, protocolVersion int, downloadLink string) string {
	if e.Reason == OutcomeUpdateNeeded {
		return updateText(e.PeerVersion, protocolVersion, downloadLink)
	}
	return text.WaitingReason(e.Reason)
}

func updateText(peerVersion, protocolVersion int, downloadLink string) string {
	if peerVersion > protocolVersion {
		return text.UpdateThis(downloadLink)
	}
	return text.UpdatePeer
}

// itemKey names an item, since an own and a received one can share an ID.
type itemKey struct {
	own bool
	id  string
}

// Queue carries the events of one session to the interface, so that the engine
// never waits for the screen. It is safe for concurrent use.
type Queue struct {
	ready chan struct{}

	mu     sync.Mutex
	events []Event
	// progress is the index in events of the progress of each item.
	progress map[itemKey]int
}

// NewQueue returns an empty queue.
func NewQueue() *Queue {
	return &Queue{ready: make(chan struct{}, 1), progress: map[itemKey]int{}}
}

// Push adds an event and never waits. Progress takes the place of an earlier
// progress of the same item that is still in the queue. Names, paths
// and codes are made safe to show; the content of a text stays as it is.
func (q *Queue) Push(e Event) {
	e = cleaned(e)
	q.mu.Lock()
	defer q.mu.Unlock()
	if p, ok := e.(ProgressEvent); ok {
		key := itemKey{p.Own, p.ID}
		if i, queued := q.progress[key]; queued {
			q.events[i] = p
			return
		}
		q.progress[key] = len(q.events)
	}
	q.events = append(q.events, e)
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// Ready yields a value when events were added since the last Take. A value can
// be left over from events that were already taken.
func (q *Queue) Ready() <-chan struct{} { return q.ready }

// Take empties the queue and returns its events in order.
func (q *Queue) Take() []Event {
	q.mu.Lock()
	defer q.mu.Unlock()
	taken := q.events
	q.events = nil
	clear(q.progress)
	return taken
}

// cleaned returns e with its foreign names, code and detail safe to show on one
// line.
func cleaned(e Event) Event {
	switch e := e.(type) {
	case FailureEvent:
		e.Detail = text.Clean(e.Detail)
		return e
	case CodeEvent:
		e.Code = text.Clean(e.Code)
		return e
	case LinkStateEvent:
		e.PeerName = text.Clean(e.PeerName)
		return e
	case OwnItemEvent:
		e.Name = text.Clean(e.Name)
		return e
	case AddedProblemEvent:
		e.Path = text.Clean(e.Path)
		return e
	case OfferReceivedEvent:
		e.Name = text.Clean(e.Name)
		return e
	case ReceivedStateEvent:
		e.SavedAs = text.Clean(e.SavedAs)
		return e
	default:
		return e
	}
}
