package desktop

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/transfer"
)

// stateTest is a state with a clock that only pass moves.
type stateTest struct {
	*state
	t      *testing.T
	clock  time.Time
	totals config.TransferStats // from the function transferred
}

func newStateTest(t *testing.T) *stateTest {
	s := &stateTest{t: t, clock: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	s.state = newState(func() time.Time { return s.clock }, func(own bool, size int64) {
		if own {
			s.totals.UploadFiles++
			s.totals.UploadBytes += size
		} else {
			s.totals.DownloadFiles++
			s.totals.DownloadBytes += size
		}
	})
	s.info = desktopInfoEvent{Platform: "linux", Window: "app", DownloadDir: filepath.FromSlash("/downloads")}
	return s
}

// on applies events of the current engine.
func (s *stateTest) on(events ...any) []feedMessage {
	var out []feedMessage
	for _, event := range events {
		out = append(out, s.apply(s.engine, event)...)
	}
	return out
}

// pass lets time go by, with a tick at each deadline, as the owner does it.
func (s *stateTest) pass(d time.Duration) []feedMessage {
	var out []feedMessage
	end := s.clock.Add(d)
	for {
		next := s.deadline()
		if next.IsZero() || next.After(end) {
			s.clock = end
			return append(out, s.tick()...)
		}
		if next.After(s.clock) {
			s.clock = next
		}
		out = append(out, s.tick()...)
	}
}

// want compares messages with the wanted ones, each a message or an event of the
// engine or the session.
func want(t *testing.T, got []feedMessage, events ...any) {
	t.Helper()
	wanted := make([]feedMessage, len(events))
	for i, event := range events {
		m, ok := event.(feedMessage)
		if !ok {
			m = feedEvent(event)
		}
		wanted[i] = m
	}
	if !slices.EqualFunc(got, wanted, func(a, b feedMessage) bool { return reflect.DeepEqual(a, b) }) {
		t.Errorf("got\n%s\nwant\n%s", lines(t, got), lines(t, wanted))
	}
}

func lines(t *testing.T, messages []feedMessage) string {
	var out string
	for _, m := range messages {
		out += "  " + string(encoded(t, m)) + "\n"
	}
	return out
}

// wantAttached compares what a new page gets between the settings and resetEnd.
func (s *stateTest) wantAttached(events ...any) {
	s.t.Helper()
	got := s.attach()
	want(s.t, got[:5], resetEvent{}, s.info, s.values, s.stats, s.settings)
	want(s.t, got[5:], append(events, resetEndEvent{})...)
}

// only returns the messages of type T.
func only[T feedMessage](messages []feedMessage) []feedMessage {
	return slices.DeleteFunc(slices.Clone(messages), func(m feedMessage) bool {
		_, ok := m.(T)
		return !ok
	})
}

func ownFile(id string) transfer.OwnItem {
	return transfer.OwnItem{ID: id, AddedID: "added-" + id, Kind: transfer.KindFile, Name: id + ".txt", Size: 100}
}

func ownState(id string, state transfer.State) transfer.OwnState {
	return transfer.OwnState{ID: id, AddedID: "added-" + id, State: state}
}

func offer(id string) transfer.OfferReceived {
	return transfer.OfferReceived{ID: id, Kind: transfer.KindFile, Name: id + ".txt", Size: 10}
}

func received(id string, state transfer.State) transfer.ReceivedState {
	e := transfer.ReceivedState{ID: id, State: state}
	if state == transfer.StateDone {
		e.SavedAs = id + ".txt"
	}
	return e
}

func sessionOver(id string) transfer.ReceivedState {
	return transfer.ReceivedState{ID: id, State: transfer.StateFailed, Reason: transfer.ReasonSessionEnded}
}

func linkTo(device, state string) rtc.LinkState {
	return rtc.LinkState{State: state, DeviceID: device, PeerName: "Peer"}
}

// opened are the events of a new link with a device.
func opened(device string) []any {
	return []any{transfer.LinkOpened{DeviceID: device}, linkTo(device, rtc.LinkConnected)}
}

var (
	linkOver = transfer.LinkEnded{}

	linkUp    = linkTo("device", rtc.LinkConnected)
	linkDown  = linkTo("device", rtc.LinkReconnecting)
	linkAgain = linkTo("device", rtc.LinkConnecting)
	lost      = rtc.SessionEnded{Outcome: rtc.OutcomeLost}
)

// pulled are the events of an own file that the peer pulls and gets.
func pulled(id string) []any {
	return []any{
		ownState(id, transfer.StateQueued), ownState(id, transfer.StateSending), ownState(id, transfer.StateSent),
	}
}

// downloaded are the events of a received file from its offer to its end.
func downloaded(id string) []any {
	return []any{
		offer(id), received(id, transfer.StatePulled), received(id, transfer.StateReceiving),
		received(id, transfer.StateDone),
	}
}

func (s *stateTest) linkedGuest() {
	s.startSession("guest", "4821")
	s.on(opened("device")...)
}

func TestStateOnAttaching(t *testing.T) {
	t.Run("Interface attaches during a transfer", func(t *testing.T) {
		s := newStateTest(t)
		s.on(downloaded("a")...)
		s.on(downloaded("b")...)
		s.on(offer("c"), received("c", transfer.StatePulled), received("c", transfer.StateReceiving))
		s.on(transfer.Progress{ID: "c", Bytes: 4, Size: 10}, transfer.Progress{ID: "c", Bytes: 7, Size: 10})
		s.wantAttached(
			offer("a"), received("a", transfer.StateDone), offer("b"), received("b", transfer.StateDone),
			offer("c"), received("c", transfer.StateReceiving), transfer.Progress{ID: "c", Bytes: 7, Size: 10})
	})
	t.Run("Empty engine", func(t *testing.T) { newStateTest(t).wantAttached() })
	t.Run("Removed item", func(t *testing.T) {
		s := newStateTest(t)
		s.on(ownFile("a"), offer("b"), transfer.OwnItemRemoved{ID: "a"}, transfer.OfferRemoved{ID: "b"})
		s.wantAttached()
	})
	t.Run("Full state on each connection", func(t *testing.T) {
		s := newStateTest(t)
		s.reminder = true
		s.settings = newSettings(true, "Ana")
		s.values.Values = map[string]string{"firstRun": "done"}
		s.setStats(config.TransferStats{UploadFiles: 3, UploadBytes: 9})
		server := rtc.Server{State: rtc.ServerConnected, Version: "server-1", ClientVersion: 7}
		started := s.startSession("host", "")
		s.addFolder("added-a", filepath.FromSlash("/home/ana/fotos"))
		s.on(ownFile("a"), server, rtc.Code{Code: "4821"}, linkAgain, rtc.JoinFailed{Reason: "away"})
		got := s.attach()
		want(t, got, resetEvent{}, s.info,
			pageValuesEvent{Values: map[string]string{"firstRun": "done"}},
			statsEvent{UploadFiles: 3, UploadBytes: 9}, settingsEvent{AutoDownload: true, Name: "Ana"},
			started, server, rtc.Code{Code: "4821"}, linkAgain, desktopFolderEvent{AddedID: "added-a", Name: "fotos"},
			ownFile("a"), reminderEvent{}, resetEndEvent{})
		if again := s.attach(); !reflect.DeepEqual(again, got) {
			t.Errorf("the second page got\n%s", lines(t, again))
		}
	})
	t.Run("Finished without a page", func(t *testing.T) {
		s := newStateTest(t)
		s.on(downloaded("a")...)
		s.wantAttached(offer("a"), received("a", transfer.StateDone))
	})
	t.Run("Item in the place of an earlier one", func(t *testing.T) {
		s := newStateTest(t)
		s.on(offer("a"), received("a", transfer.StateInterrupted), offer("b"))
		again := offer("c")
		again.Replaces, again.Held = "a", 4
		want(t, s.on(again), again)
		listed := again
		listed.Replaces = ""
		s.wantAttached(listed, offer("b"))
	})
}

func TestStateProgressOnAttaching(t *testing.T) {
	progress := transfer.Progress{ID: "a", Bytes: 4, Size: 10}
	t.Run("Failed download", func(t *testing.T) {
		s := newStateTest(t)
		failed := transfer.ReceivedState{ID: "a", State: transfer.StateFailed, Reason: transfer.ReasonWrite}
		s.on(offer("a"), received("a", transfer.StateReceiving), progress, failed)
		s.wantAttached(offer("a"), failed)
	})
	for _, state := range []transfer.State{
		transfer.StatePulled, transfer.StateReceiving, transfer.StateInterrupted,
		transfer.StateAvailable, transfer.StateDone,
	} {
		t.Run("received "+string(state), func(t *testing.T) {
			s := newStateTest(t)
			s.on(offer("a"), received("a", transfer.StateReceiving), progress, received("a", state))
			if state == transfer.StateAvailable || state == transfer.StateDone {
				s.wantAttached(offer("a"), received("a", state))
			} else {
				s.wantAttached(offer("a"), received("a", state), progress)
			}
		})
	}
	sent := transfer.Progress{ID: "a", Own: true, Bytes: 4, Size: 100}
	t.Run("Progress that comes after the end of its transfer", func(t *testing.T) {
		s := newStateTest(t)
		s.on(ownFile("a"), ownState("a", transfer.StateSending), ownState("a", transfer.StateQueued))
		want(t, s.on(sent), sent)
		s.wantAttached(ownFile("a"), ownState("a", transfer.StateQueued))
	})
	for _, state := range []transfer.State{
		transfer.StateSending, transfer.StateSent, transfer.StateOffered, transfer.StateQueued,
		transfer.StateDelivered, transfer.StateDeclined, transfer.StateFailed,
	} {
		t.Run("own "+string(state), func(t *testing.T) {
			s := newStateTest(t)
			s.on(ownFile("a"), ownState("a", transfer.StateSending), sent, ownState("a", state))
			if state == transfer.StateSending || state == transfer.StateSent {
				s.wantAttached(ownFile("a"), ownState("a", state), sent)
			} else {
				s.wantAttached(ownFile("a"), ownState("a", state))
			}
		})
	}
}

func TestStateRepeatedSessionEvents(t *testing.T) {
	t.Run("Second session", func(t *testing.T) {
		s := newStateTest(t)
		s.startSession("host", "")
		s.on(rtc.Server{State: rtc.ServerConnected}, rtc.Code{Code: "4821"}, rtc.SessionEnded{Outcome: rtc.OutcomeEnded})
		if s.inSession() {
			t.Error("the first session has not ended")
		}
		want(t, []feedMessage{s.startSession("guest", "1234")}, sessionStartedEvent{Role: "guest", Code: "1234"})
		if !s.inSession() {
			t.Error("the second session has not started")
		}
		s.wantAttached(sessionStartedEvent{Role: "guest", Code: "1234"})
	})
	t.Run("After an ended session", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(linkDown, lost)
		started := sessionStartedEvent{Role: "guest", Code: "4821", Linked: true}
		s.wantAttached(started, linkDown, lost)
	})
	t.Run("Attached again after clearing", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(lost)
		s.clear()
		s.wantAttached()
	})
	t.Run("Attached while reconnecting", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(linkDown, linkAgain)
		s.wantAttached(sessionStartedEvent{Role: "guest", Code: "4821", Linked: true}, linkAgain)
		// Also in the next session, until a clear.
		s.on(lost)
		want(t, []feedMessage{s.startSession("host", "")}, sessionStartedEvent{Role: "host"})
		s.wantAttached(sessionStartedEvent{Role: "host", Linked: true})
		s.on(lost)
		s.clear()
		s.startSession("host", "")
		s.wantAttached(sessionStartedEvent{Role: "host"})
	})
	t.Run("Reconnecting without an open link before", func(t *testing.T) {
		s := newStateTest(t)
		s.startSession("guest", "4821")
		s.on(linkAgain)
		s.wantAttached(sessionStartedEvent{Role: "guest", Code: "4821"}, linkAgain)
		s.on(linkDown)
		s.wantAttached(sessionStartedEvent{Role: "guest", Code: "4821", Linked: true}, linkDown)
	})
}

func TestStateItemsOutliveASession(t *testing.T) {
	t.Run("Files added before pairing", func(t *testing.T) {
		s := newStateTest(t)
		s.on(ownFile("a"), ownFile("b"))
		started := s.startSession("host", "")
		s.wantAttached(started, ownFile("a"), ownFile("b"))
	})
	t.Run("Interface after the end", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(ownFile("a"), ownFile("b"))
		s.on(append(pulled("a"), ownState("a", transfer.StateDelivered))...)
		s.on(append(pulled("b"), linkOver, ownState("b", transfer.StateOffered), linkDown, lost)...)
		s.wantAttached(sessionStartedEvent{Role: "guest", Code: "4821", Linked: true}, linkDown, lost,
			ownFile("a"), ownState("a", transfer.StateDelivered), ownFile("b"), ownState("b", transfer.StateOffered))
	})
}

func TestStateDismissedItems(t *testing.T) {
	for _, state := range []transfer.State{transfer.StateDone, transfer.StateReceiving, transfer.StateAvailable} {
		t.Run("List cleaned up: "+string(state), func(t *testing.T) {
			s := newStateTest(t)
			s.on(offer("a"), received("a", state))
			want(t, s.on(received("a", transfer.StateDismissed)), received("a", transfer.StateDismissed))
			s.wantAttached()
			if _, _, ok := s.savedFile("a"); ok {
				t.Error("a dismissed file can still be shown")
			}
		})
	}
}

func TestStateClear(t *testing.T) {
	t.Run("Interface after clearing", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.addFolder("folder", "/home/ana/fotos")
		s.on(ownFile("a"), offer("b"), linkDown, lost)
		want(t, s.clear(), resetEvent{}, s.info, s.values, s.stats, s.settings, resetEndEvent{})
		s.wantAttached()
	})
	t.Run("Events of an earlier engine", func(t *testing.T) {
		s := newStateTest(t)
		s.on(ownFile("a"), offer("b"))
		earlier := s.engine
		s.clear()
		for _, event := range []any{
			ownFile("c"), offer("d"), ownState("a", transfer.StateQueued), received("b", transfer.StateDone),
			transfer.Progress{ID: "b"}, lost, linkUp, transfer.LinkOpened{DeviceID: "x"}, linkOver,
			transfer.AddedProblem{Reason: transfer.ReasonRead},
		} {
			want(t, s.apply(earlier, event))
		}
		s.wantAttached()
		if s.totals != (config.TransferStats{}) {
			t.Errorf("counted %v", s.totals)
		}
	})
	t.Run("Slow disk", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(offer("a"), received("a", transfer.StatePulled), received("a", transfer.StateReceiving))
		s.on(offer("b"), received("b", transfer.StatePulled), received("b", transfer.StateReceiving), lost)
		earlier := s.engine
		s.clear()
		s.on(offer("a"))
		s.pass(time.Minute)
		// The page gets the statistics and nothing of the file.
		want(t, s.apply(earlier, received("a", transfer.StateDone)), statsEvent{DownloadFiles: 1, DownloadBytes: 10})
		want(t, s.apply(earlier, received("a", transfer.StateDone)))
		want(t, s.apply(earlier, received("b", transfer.StateFailed)))
		want(t, s.pass(time.Minute))
		s.wantAttached(offer("a"))
		if s.totals != (config.TransferStats{DownloadFiles: 1, DownloadBytes: 10}) {
			t.Errorf("counted %v", s.totals)
		}
	})
	t.Run("Files that an earlier engine never ends", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(offer("a"), received("a", transfer.StatePulled), offer("b"), linkOver, sessionOver("a"), lost)
		s.on(received("b", transfer.StatePulled)) // without a session
		earlier := s.engine
		s.clear()
		s.linkedGuest()
		s.on(offer("c"), received("c", transfer.StatePulled), linkOver, lost)
		s.clear()
		s.engineClosed(earlier)
		want(t, s.apply(earlier, received("b", transfer.StateDone)))
		// The files of the other engine still count.
		want(t, s.apply(earlier+1, received("c", transfer.StateDone)), statsEvent{DownloadFiles: 1, DownloadBytes: 10})
		s.engineClosed(earlier + 1)
		if len(s.storing) != 0 {
			t.Errorf("still waits for %v", s.storing)
		}
	})
	t.Run("Within the quiet second", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(downloaded("a")...)
		s.on(lost)
		s.clear()
		if got := only[transfersEndedEvent](s.pass(time.Minute)); len(got) != 0 {
			t.Errorf("got %v", got)
		}
	})
}

func TestStateProblemsWithoutAPage(t *testing.T) {
	problem := func(n int) transfer.AddedProblem {
		return transfer.AddedProblem{AddedID: fmt.Sprint(n), Path: "/x", Reason: transfer.ReasonRead}
	}
	t.Run("Second start during a reload", func(t *testing.T) {
		s := newStateTest(t)
		s.attach()
		want(t, s.on(problem(1)), problem(1))
		s.attached = false
		want(t, s.on(problem(2)))
		got := s.attach()
		want(t, got[len(got)-2:], resetEndEvent{}, problem(2))
		s.attached = false
		s.wantAttached()
	})
	t.Run("At most the first 100", func(t *testing.T) {
		s := newStateTest(t)
		for n := range 150 {
			s.on(problem(n))
		}
		got := only[addedProblemEvent](s.attach())
		if len(got) != 100 || got[0] != feedEvent(problem(0)) || got[99] != feedEvent(problem(99)) {
			t.Errorf("%d problems", len(got))
		}
	})
}

func TestStateFolders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fotos")
	added := desktopFolderEvent{AddedID: "f", Name: "fotos"}
	removed := desktopFolderEvent{AddedID: "f", Name: "fotos", Removed: true}
	t.Run("Empty folder", func(t *testing.T) {
		s := newStateTest(t)
		want(t, []feedMessage{s.addFolder("f", path)}, added)
		s.wantAttached(added)
		want(t, s.removeFolders([]string{"a", "f", "f"}), removed)
		s.wantAttached()
	})
	t.Run("Folder that cannot be watched", func(t *testing.T) {
		s := newStateTest(t)
		s.addFolder("f", path)
		s.on(transfer.AddedProblem{AddedID: "f", Path: path, Reason: transfer.ReasonWatch})
		s.on(transfer.AddedProblem{AddedID: "f", Path: filepath.Join(path, "a"), Reason: transfer.ReasonRead})
		s.problems = nil
		s.wantAttached(added)
	})
	t.Run("Folder that cannot be read", func(t *testing.T) {
		s := newStateTest(t)
		s.attach()
		s.addFolder("f", path)
		problem := transfer.AddedProblem{AddedID: "f", Path: path, Reason: transfer.ReasonRead}
		want(t, s.on(problem), problem, removed)
		s.wantAttached()
	})
	t.Run("Folder added twice", func(t *testing.T) {
		s := newStateTest(t)
		s.attach()
		s.addFolder("f", path)
		s.addFolder("again", path)
		problem := transfer.AddedProblem{AddedID: "again", Path: path, Reason: transfer.ReasonDuplicate}
		want(t, s.on(problem), problem, desktopFolderEvent{AddedID: "again", Name: "fotos", Removed: true})
		s.wantAttached(added)
	})
}

func TestStateSavedFile(t *testing.T) {
	s := newStateTest(t)
	stored := received("a", transfer.StateDone)
	stored.SavedAs = "fotos/a.jpg"
	s.on(offer("a"), received("a", transfer.StatePulled), stored, offer("b"), ownFile("c"))
	s.info.DownloadDir = filepath.FromSlash("/other") // Folder changed since
	dir, path, ok := s.savedFile("a")
	if !ok || dir != filepath.FromSlash("/downloads") || path != filepath.FromSlash("/downloads/fotos/a.jpg") {
		t.Errorf("got %q, %q, %v", dir, path, ok)
	}
	for _, id := range []string{"b", "c", "/home/ana/.ssh/id_ed25519", ""} {
		if _, _, ok := s.savedFile(id); ok {
			t.Errorf("%q is a stored file", id)
		}
	}
}

func TestStateFolderOfASavedFile(t *testing.T) {
	first, second := filepath.FromSlash("/downloads"), filepath.FromSlash("/other")
	wantFolder := func(t *testing.T, s *stateTest, wanted string) {
		t.Helper()
		dir, path, ok := s.savedFile("a")
		if !ok || dir != wanted || path != filepath.Join(wanted, "a.txt") {
			t.Errorf("got %q, %q, %v", dir, path, ok)
		}
	}
	// start pulls a file, ends the session and changes the folder.
	start := func(t *testing.T, end ...any) *stateTest {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(offer("a"), received("a", transfer.StatePulled), received("a", transfer.StateReceiving))
		s.on(append(end, lost)...)
		s.info.DownloadDir = second
		return s
	}
	t.Run("Final step that ends after a change", func(t *testing.T) {
		s := start(t, linkOver)
		s.on(received("a", transfer.StateDone))
		wantFolder(t, s, first)
	})
	t.Run("Pulled again after a change", func(t *testing.T) {
		s := start(t, linkOver, sessionOver("a"))
		s.on(received("a", transfer.StatePulled), received("a", transfer.StateDone))
		wantFolder(t, s, second)
	})
	t.Run("Found in the new folder", func(t *testing.T) {
		s := start(t, linkOver, sessionOver("a"))
		s.on(received("a", transfer.StateDone))
		wantFolder(t, s, second)
	})
}
