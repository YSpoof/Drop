package tui

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"drop/internal/text"
)

// own is an own file of 100 bytes.
func own(id, addedID, name string) OwnItemEvent {
	return OwnItemEvent{ID: id, AddedID: addedID, Kind: KindFile, Name: name, Size: 100}
}

func ownState(id, state string) OwnStateEvent { return OwnStateEvent{ID: id, State: state} }

// newSent is a focused sent list with a file for each path, whose ID is its
// position from 1. The files of one folder of the top were added together.
func newSent(t *testing.T, paths ...string) (*listTest, *sentList) {
	l, s := newListTest(t, newSentList)
	s.focused = true
	for i, path := range paths {
		top, _, _ := strings.Cut(path, "/")
		l.emit(own(strconv.Itoa(i+1), "added-"+top, path))
	}
	return l, s
}

func TestPeerHasNotDownloadedYet(t *testing.T) {
	l, _ := newSent(t, "a.jpg")
	l.wantRows("> a.jpg esperando o outro dispositivo 100 B")
}

func TestSentStates(t *testing.T) {
	l, _ := newSent(t, "a", "b", "c", "d")
	l.emit(ownState("1", OwnQueued), ownState("2", OwnDelivered),
		OwnStateEvent{ID: "3", State: OwnFailed, Reason: "space"}, ownState("4", OwnSent))
	l.wantRows("> a na fila 100 B", "b entregue 100 B",
		"c falhou: não há espaço suficiente no disco 100 B",
		"d enviando ░░░░░░░░░░ 0% 0 B de 100 B")
}

func TestFolderCount(t *testing.T) {
	l, _ := newSent(t)
	batch := make(events, 0, 352)
	for i := range 340 {
		id := strconv.Itoa(i)
		batch = append(batch, own(id, "added1", "photos/"+id+".jpg"))
	}
	l.list.update(batch)
	for i := range 12 {
		l.emit(ownState(strconv.Itoa(i), OwnDelivered))
	}
	l.wantRows("> photos/ 12/340 33,2 KB")
}

func TestSentRunning(t *testing.T) {
	l, s := newSent(t, "big.iso")
	clock := time.Unix(1000, 0)
	s.now = func() time.Time { return clock }
	l.emit(ownState("1", OwnSending))
	l.emit(ProgressEvent{ID: "1", Own: true, Bytes: 40, Size: 100}, ProgressEvent{ID: "1", Bytes: 99, Size: 100})
	clock = clock.Add(time.Second)
	if cmd := l.emit(ProgressEvent{ID: "1", Own: true, Bytes: 50, Size: 100}); cmd == nil {
		t.Error("nothing redraws a stall")
	}
	l.wantRows("> big.iso enviando █████░░░░░ 50% 50 B de 100 B 10 B/s 5 s")
	for _, width := range []int{30, 40} {
		if row := l.lines(width, 5)[1]; !strings.Contains(row, "50%") {
			t.Errorf("row at %d = %q", width, row)
		}
	}
	clock = clock.Add(stallTime)
	if _, cmd := s.update(stalledMsg{&s.timer}); cmd != nil {
		t.Error("the timer of a stalled transfer runs on")
	}
	l.wantRows("> big.iso enviando █████░░░░░ 50% 50 B de 100 B")
	l.emit(ownState("1", OwnOffered))
	l.wantRows("> big.iso esperando o outro dispositivo 100 B")
}

func TestPeerDeclinesFile(t *testing.T) {
	l, _ := newSent(t, "photos/a.jpg", "photos/b.jpg")
	l.press("enter")
	l.emit(ownState("1", OwnDeclined))
	l.wantRows("> ..", "a.jpg recusado 100 B", "b.jpg esperando o outro dispositivo 100 B")
	l.press("esc")
	l.wantRows("> photos/ 0/2 200 B")
}

// The list removes the declined file, so that e can add it as a new item.
func TestOfferItAgain(t *testing.T) {
	l, _ := newSent(t, "a.jpg")
	l.emit(ownState("1", OwnDeclined))
	l.press("x")
	l.wantCalls("remove 1")
	l.emit(OwnItemRemovedEvent{ID: "1"})
	l.wantRows(text.EmptySent)
	l.emit(own("2", "added2", "a.jpg"))
	l.wantRows("> a.jpg esperando o outro dispositivo 100 B")
}

func TestFileBeingSent(t *testing.T) {
	l, _ := newSent(t, "a", "b")
	l.emit(ownState("1", OwnSending))
	l.press("x")
	l.wantCalls("remove 1")
	l.emit(OwnItemRemovedEvent{ID: "1"})
	l.wantRows("> b esperando o outro dispositivo 100 B")
}

func TestWatchedFolder(t *testing.T) {
	l, _ := newSent(t, "photos/a.jpg", "photos/trip/b.jpg", "other")
	l.emit(own("4", "added-again", "photos/c.jpg"))
	l.press("r")
	l.wantCalls("remove added-photos added-again")
}

// A folder can be added again under the name of a symbolic link.
func TestFolderAddedTwice(t *testing.T) {
	l, s := newSent(t)
	s.addFolder("photos")
	s.addFolder("link")
	l.wantRows("> link/ 0/0 0 B", "photos/ 0/0 0 B")
	l.emit(AddedProblemEvent{AddedID: "added2", Path: "photos", Reason: "duplicate"})
	l.wantRows("> photos/ 0/0 0 B")
	l.emit(AddedProblemEvent{AddedID: "added1", Path: "photos", Reason: "watch"})
	l.wantRows("> photos/ 0/0 0 B")
}

// A folder inside an added one is removed file by file.
func TestRemoveSubfolder(t *testing.T) {
	l, _ := newSent(t, "photos/a.jpg", "photos/trip/b.jpg", "photos/trip/c.jpg")
	l.press("enter", "down", "x")
	l.wantCalls("remove 2 3")
	l.emit(OwnItemRemovedEvent{ID: "2"}, OwnItemRemovedEvent{ID: "3"})
	l.wantRows("..", "> a.jpg esperando o outro dispositivo 100 B")
	l.press("up", "x")
	l.wantCalls("remove 2 3")
	l.emit(OwnItemRemovedEvent{ID: "1"})
	l.wantRows(text.EmptySent)
}

func TestNothingSentYet(t *testing.T) {
	l, s := newSent(t)
	if row := l.lines(40, 5)[1]; !strings.Contains(row, " e ") {
		t.Errorf("empty list = %q", row)
	}
	l.press("x", "enter", "esc")
	l.wantCalls()
	if s.status.text != text.NothingSelected {
		t.Errorf("status = %q", s.status.text)
	}
}

func TestSentView(t *testing.T) {
	l, _ := newSent(t, "uma pasta com um nome bem comprido demais/arquivo", "映画/フィルム.mkv",
		"um arquivo com um nome que não cabe na linha.tar.gz", "c", "d")
	l.emit(ownState("3", OwnSending), OwnStateEvent{ID: "4", State: OwnFailed, Reason: "read"})
	l.wantFits()
	if lines := l.lines(30, 4); lines[0] != "Envios 1–3 / 5" {
		t.Errorf("view = %q", lines)
	}
}

func TestTenThousandSent(t *testing.T) {
	l, _ := newSent(t)
	batch := make(events, 0, 20000)
	for i := range 10000 {
		n := strconv.Itoa(i)
		batch = append(batch, own(n, "added1", "f"+n), own("p"+n, "added2", "folder/f"+n))
	}
	l.list.update(batch)
	l.wantFast()
}

// The root passes the events of a session to the lists.
func TestEventsReachTheLists(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.emit(connected, offer("1", "offered"), offer("2", "pulled"), state("2", ReceivedPulled),
			own("3", "added1", "sent"))
		lists := h.app.session.transfer
		for _, test := range []struct {
			list screen
			want string
		}{{lists.offers, "offered"}, {lists.downloads, "pulled"}, {lists.sent, "sent"}} {
			if view := test.list.view(80, 5); !strings.Contains(view, test.want) {
				t.Errorf("%T = %q, want %q", test.list, view, test.want)
			}
		}
	})
}
