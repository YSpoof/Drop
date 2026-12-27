package desktop

import (
	"cmp"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/transfer"
)

const (
	// quietTime is how long no transfer may start before transfersEnded.
	quietTime = time.Second
	// statsInterval is the shortest time between two stats events.
	statsInterval = time.Second
	// maxKeptProblems is how many problems wait for the next page.
	maxKeptProblems = 100
)

// state is what a page has to know when it connects, kept from the events of
// the engine and its session. It also finds out when all transfers have ended
// and which files count in the statistics.
//
// One goroutine owns it, and no method blocks. The messages that a method
// returns are for the connected page, in their order; without one they are
// dropped.
type state struct {
	now func() time.Time
	// transferred gets each file that was transferred completely, for the
	// totals. It must not block.
	transferred func(own bool, size int64)

	// The owner changes these fields itself and sends the same event.
	info     desktopInfoEvent
	values   pageValuesEvent
	settings settingsEvent
	reminder bool // the donation reminder is due

	stats     statsEvent
	statsSent time.Time
	statsDue  time.Time // zero without a change

	attached bool                // a page is connected; the owner sets it to false
	problems []addedProblemEvent // that no page has got

	// engine is the number of the current engine. The events of an earlier one
	// change nothing here, except that a file it still stores counts.
	engine int
	// storing has the files that each earlier engine may still store, with
	// their sizes, until it is closed.
	storing map[int]map[string]int64

	lists
}

// lists is the part of the state that a clear empties.
type lists struct {
	// The last event of each type, nil without one.
	started *sessionStartedEvent
	server  *serverEvent
	code    *codeEvent
	link    *linkStateEvent
	ended   *sessionEndedEvent

	wasLinked bool   // a link was open since the last clear
	linked    bool   // a link is open
	peer      string // device of the last one

	folders []addedFolder
	items   map[string]*item
	order   int // of the newest item

	running  map[string]*item          // files whose transfer runs, waits or is interrupted
	outcomes map[string]transfer.State // of the transfers that ended since the last transfersEnded
	quiet    time.Time                 // when transfersEnded is due, or zero
}

type addedFolder struct {
	addedID string
	path    string
}

func (f addedFolder) event(removed bool) desktopFolderEvent {
	return desktopFolderEvent{AddedID: f.addedID, Name: filepath.Base(f.path), Removed: removed}
}

// item is an item of one of both lists. Its last events are nil without one.
type item struct {
	id       string
	order    int
	own      bool
	size     int64 // -1 for a text
	first    feedMessage
	last     feedMessage // the last state
	progress feedMessage

	state transfer.State
	// moved is set while content was transferred, or is about to be, that has
	// not counted in the totals yet. A peer can confirm a file without it.
	moved bool
	// delivered is set for an own file from its delivery until it is offered to
	// another peer. The same one can pull it again, which does not count.
	delivered bool

	// savedAs is the path of a stored file inside dir, the download folder when
	// it was pulled.
	savedAs, dir string
}

func (i *item) isFile() bool { return i.size >= 0 }

func newState(now func() time.Time, transferred func(own bool, size int64)) *state {
	return &state{now: now, transferred: transferred, storing: map[int]map[string]int64{}, lists: newLists()}
}

func newLists() lists {
	return lists{items: map[string]*item{}, running: map[string]*item{}, outcomes: map[string]transfer.State{}}
}

// attach returns everything a new page has to know, and the problems that no
// page has got.
func (s *state) attach() []feedMessage {
	s.tick() // What is due belongs to the time without this page.
	s.attached = true
	out := s.snapshot()
	for _, problem := range s.problems {
		out = append(out, problem)
	}
	s.problems = nil
	return out
}

// snapshot returns the state from reset to resetEnd.
func (s *state) snapshot() []feedMessage {
	out := []feedMessage{resetEvent{}, s.info, s.values, s.stats, s.settings}
	if s.started != nil {
		started := *s.started
		started.Linked = s.wasLinked
		out = append(out, started)
	}
	if s.server != nil {
		out = append(out, *s.server)
	}
	if s.code != nil {
		out = append(out, *s.code)
	}
	if s.link != nil {
		out = append(out, *s.link)
	}
	if s.ended != nil {
		out = append(out, *s.ended)
	}
	for _, folder := range s.folders {
		out = append(out, folder.event(false))
	}
	for _, it := range slices.SortedFunc(maps.Values(s.items), func(a, b *item) int { return cmp.Compare(a.order, b.order) }) {
		for _, event := range []feedMessage{it.first, it.last, it.progress} {
			if event != nil {
				out = append(out, event)
			}
		}
	}
	if s.reminder {
		out = append(out, reminderEvent{})
	}
	return append(out, resetEndEvent{})
}

// clear empties the lists and forgets the session, which must have ended. The
// next engine has the number s.engine, which it changes.
func (s *state) clear() []feedMessage {
	files := map[string]int64{}
	for id, it := range s.items {
		if !it.own && it.moved {
			files[id] = it.size
		}
	}
	s.storing[s.engine] = files
	s.engine++
	s.lists = newLists()
	return s.snapshot()
}

// engineClosed forgets an earlier engine, which sends nothing any more.
func (s *state) engineClosed(engine int) { delete(s.storing, engine) }

// inSession reports whether a session has started and not ended.
func (s *state) inSession() bool { return s.started != nil && s.ended == nil }

// startSession begins a session, and forgets the events of the one before. code
// is empty for a host.
func (s *state) startSession(role, code string) feedMessage {
	s.started = &sessionStartedEvent{Role: role, Code: code}
	s.server, s.code, s.link, s.ended = nil, nil, nil, nil
	return *s.started
}

// addFolder adds the folder that Engine.AddFolder got. It has to be called
// before the events of that folder are applied.
func (s *state) addFolder(addedID, path string) feedMessage {
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute // as the engine reports it
	}
	folder := addedFolder{addedID, path}
	s.folders = append(s.folders, folder)
	return folder.event(false)
}

// removeFolders removes the folders among the identifiers of a remove command.
// Their items leave the list with the events of the engine.
func (s *state) removeFolders(ids []string) []feedMessage {
	var out []feedMessage
	for _, id := range ids {
		out = append(out, s.dropFolder(func(f addedFolder) bool { return f.addedID == id })...)
	}
	return out
}

func (s *state) dropFolder(isIt func(addedFolder) bool) []feedMessage {
	i := slices.IndexFunc(s.folders, isIt)
	if i < 0 {
		return nil
	}
	folder := s.folders[i]
	s.folders = slices.Delete(s.folders, i, i+1)
	return []feedMessage{folder.event(true)}
}

// savedFile returns the path of a received file that is stored, and the
// download folder that it was stored in. It reports false when the list has no
// such file.
func (s *state) savedFile(id string) (dir, path string, ok bool) {
	it := s.items[id]
	if it == nil || it.savedAs == "" {
		return "", "", false
	}
	return it.dir, filepath.Join(it.dir, filepath.FromSlash(it.savedAs)), true
}

// setStats replaces the totals. The page gets them with a later tick.
func (s *state) setStats(totals config.TransferStats) {
	s.stats = statsEvent(totals)
	s.changedStats()
}

func (s *state) changedStats() {
	if s.statsDue.IsZero() {
		s.statsDue = s.statsSent.Add(statsInterval)
	}
}

// count adds a file that was transferred completely to the totals.
func (s *state) count(own bool, size int64) {
	if own {
		s.stats.UploadFiles++
		s.stats.UploadBytes += size
	} else {
		s.stats.DownloadFiles++
		s.stats.DownloadBytes += size
	}
	s.changedStats()
	s.transferred(own, size)
}

// deadline returns when tick has something to send, or the zero time.
func (s *state) deadline() time.Time {
	if s.quiet.IsZero() || !s.statsDue.IsZero() && s.statsDue.Before(s.quiet) {
		return s.statsDue
	}
	return s.quiet
}

// tick returns transfersEnded and stats when they are due.
func (s *state) tick() []feedMessage {
	var out []feedMessage
	now := s.now()
	if !s.quiet.IsZero() && !now.Before(s.quiet) {
		var event transfersEndedEvent
		for _, outcome := range s.outcomes {
			switch outcome {
			case transfer.StateDone:
				event.Received++
			case transfer.StateDelivered:
				event.Delivered++
			case transfer.StateFailed:
				event.Failed++
			}
		}
		clear(s.outcomes)
		s.quiet = time.Time{}
		out = append(out, event)
	}
	if !s.statsDue.IsZero() && !now.Before(s.statsDue) {
		s.statsSent, s.statsDue = now, time.Time{}
		out = append(out, s.stats)
	}
	return out
}

// apply takes an event of the engine with this number, or of its session.
func (s *state) apply(engine int, event any) []feedMessage {
	out := s.tick()
	if engine == s.engine {
		switch e := event.(type) {
		case transfer.LinkOpened:
			s.openLink(e.DeviceID)
		case transfer.LinkEnded:
			s.linked = false
		default:
			out = append(out, s.applyCurrent(feedEvent(event))...)
		}
	} else if received, ok := event.(transfer.ReceivedState); ok {
		s.applyEarlier(engine, received)
	}
	return append(out, s.tick()...)
}

// applyEarlier takes the end of a file that an earlier engine was storing.
func (s *state) applyEarlier(engine int, e transfer.ReceivedState) {
	files := s.storing[engine]
	size, known := files[e.ID]
	if known && e.State == transfer.StateDone {
		s.count(false, size)
		delete(files, e.ID)
	}
}

func (s *state) applyCurrent(event feedMessage) []feedMessage {
	switch e := event.(type) {
	case nil:
		return nil
	case serverEvent:
		s.server = &e
	case codeEvent:
		s.code = &e
	case linkStateEvent:
		s.link = &e
		s.wasLinked = s.wasLinked || e.State == rtc.LinkConnected || e.State == rtc.LinkReconnecting
	case sessionEndedEvent:
		s.ended = &e
		s.giveUp()

	case addedProblemEvent:
		return s.addProblem(e)
	case ownItemEvent:
		s.add(&item{id: e.ID, own: true, state: transfer.StateOffered, first: e}, e.Size)
	case offerReceivedEvent:
		s.addOffer(e)
	case ownItemRemovedEvent:
		s.drop(e.ID, "")
	case offerRemovedEvent:
		s.drop(e.ID, transfer.StateFailed)

	case ownStateEvent:
		it := s.items[e.ID]
		if it == nil {
			return nil
		}
		it.setState(e.State, e)
		if it.isFile() {
			s.changeOwn(it)
		}
	case receivedStateEvent:
		it := s.items[e.ID]
		if it == nil {
			return nil
		}
		it.setState(e.State, e)
		if it.isFile() {
			s.changeReceived(it, e)
		}
		if e.State == transfer.StateDismissed {
			delete(s.items, e.ID)
		}
	case progressEvent:
		it := s.items[e.ID]
		if it == nil {
			return nil
		}
		if it.isMoving() {
			it.progress = e
		}
	}
	return []feedMessage{event}
}

// addProblem passes a problem on, or keeps it for the next page. A folder that
// cannot be read at all or is already added is not followed, so it leaves the
// list too.
func (s *state) addProblem(problem addedProblemEvent) []feedMessage {
	var out []feedMessage
	if s.attached {
		out = append(out, problem)
	} else if len(s.problems) < maxKeptProblems {
		s.problems = append(s.problems, problem)
	}
	if problem.Reason != transfer.ReasonRead && problem.Reason != transfer.ReasonDuplicate {
		return out
	}
	return append(out, s.dropFolder(func(f addedFolder) bool {
		return f.addedID == problem.AddedID && f.path == problem.Path
	})...)
}

// add puts a new item at the end of the list. size is nil for a text.
func (s *state) add(it *item, size *int64) {
	it.size = -1
	if size != nil {
		it.size = *size
	}
	s.order++
	it.order = s.order
	s.items[it.id] = it
}

func (s *state) addOffer(e offerReceivedEvent) {
	replaced := s.items[e.Replaces]
	e.Replaces = "" // Later there is no item that it replaces.
	it := &item{id: e.ID, state: transfer.StateAvailable, first: e}
	s.add(it, e.Size)
	if replaced == nil {
		return
	}
	it.order = replaced.order
	delete(s.items, replaced.id)
	if s.running[replaced.id] != nil {
		delete(s.running, replaced.id)
		s.running[it.id] = it
	}
}

// drop takes an item from the list. outcome is that of its transfer, if it has
// not ended.
func (s *state) drop(id string, outcome transfer.State) {
	if it := s.items[id]; it != nil {
		s.finish(it, outcome)
		delete(s.items, id)
	}
}

// setState takes a new state with its event.
func (i *item) setState(state transfer.State, event feedMessage) {
	i.state, i.last = state, event
	if !i.isMoving() {
		i.progress = nil
	}
}

// isMoving reports whether the item is in a state in which the last progress
// says how much is transferred.
func (i *item) isMoving() bool {
	switch i.state {
	case transfer.StateSending, transfer.StateSent,
		transfer.StatePulled, transfer.StateReceiving, transfer.StateInterrupted:
		return true
	default:
		return false
	}
}

func (s *state) changeOwn(it *item) {
	switch it.state {
	case transfer.StateQueued:
		s.start(it)
	case transfer.StateSending:
		it.moved = !it.delivered
	case transfer.StateDelivered:
		if it.delivered {
			s.finish(it, "")
			return
		}
		it.delivered = true
		s.finishMoved(it)
	case transfer.StateFailed:
		it.moved = false
		s.finish(it, transfer.StateFailed)
	case transfer.StateDeclined:
		it.moved = false
		s.finish(it, "")
	case transfer.StateOffered:
		it.delivered = false
		// The peer stopped it. Without a link it is only interrupted.
		if s.linked {
			s.finish(it, "")
		}
	}
}

func (s *state) changeReceived(it *item, e receivedStateEvent) {
	switch e.State {
	case transfer.StatePulled:
		it.moved, it.dir = true, s.info.DownloadDir
		s.start(it)
	case transfer.StateDone:
		it.savedAs = e.SavedAs
		if !it.moved {
			it.dir = s.info.DownloadDir // where the file was already
		}
		s.finishMoved(it)
	case transfer.StateFailed:
		it.moved = false
		s.finish(it, transfer.StateFailed)
	case transfer.StateAvailable, transfer.StateDismissed:
		it.moved = false
		s.finish(it, "")
	}
}

// openLink notes that a link has opened, before anything else of it. What an
// earlier device has begun does not go on with another one.
func (s *state) openLink(deviceID string) {
	if deviceID != s.peer {
		s.giveUp()
		for _, it := range s.items {
			if it.own && it.state == transfer.StateOffered {
				it.moved = false // to this device
			}
		}
	}
	s.peer, s.linked = deviceID, true
}

// start notes that a file has a transfer that did not end.
func (s *state) start(it *item) {
	delete(s.outcomes, it.id)
	s.running[it.id] = it
	s.quiet = time.Time{}
}

// finishMoved ends the transfer of a file that the receiver has. It counts in
// the totals when its content was transferred for that.
func (s *state) finishMoved(it *item) {
	if it.moved {
		s.count(it.own, it.size)
	}
	it.moved = false
	s.finish(it, it.state)
}

// finish notes how the transfer of a file has ended. Without an outcome it does
// not count.
func (s *state) finish(it *item, outcome transfer.State) {
	if s.running[it.id] == nil {
		return
	}
	delete(s.running, it.id)
	if outcome != "" {
		s.outcomes[it.id] = outcome
	}
	if len(s.running) == 0 {
		s.quiet = s.now().Add(quietTime)
	}
}

// giveUp ends what still runs as failed.
func (s *state) giveUp() {
	for _, it := range s.running {
		s.finish(it, transfer.StateFailed)
	}
}
