package tui

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/text"
)

// listTest drives one list with the events of a fake session.
type listTest struct {
	t       *testing.T
	list    screen
	session *FakeSession
	status  *statusLine
}

func newListTest[L screen](t *testing.T, create func(Session, *statusLine) L) (*listTest, L) {
	sessions := &FakeSessions{}
	status := &statusLine{}
	list := create(sessions.New("", func(Event) {}), status)
	return &listTest{t: t, list: list, session: sessions.Last(), status: status}, list
}

func (l *listTest) emit(batch ...Event) tea.Cmd {
	_, cmd := l.list.update(events(batch))
	return cmd
}

func (l *listTest) press(names ...string) {
	for _, name := range names {
		l.list.update(keyPress(name))
	}
}

// lines is the view without styles and without the padding of its lines.
func (l *listTest) lines(width, height int) []string {
	lines := strings.Split(ansi.Strip(l.list.view(width, height)), "\n")
	for i, line := range lines {
		lines[i] = strings.Join(strings.Fields(line), " ")
	}
	return lines
}

// wantRows compares the rows below the heading in 80 columns.
func (l *listTest) wantRows(want ...string) {
	l.t.Helper()
	if got := l.lines(80, 20)[1:]; !slices.Equal(got, want) {
		l.t.Fatalf("rows = %q, want %q", got, want)
	}
}

// wantCalls compares the calls on the session.
func (l *listTest) wantCalls(want ...string) {
	l.t.Helper()
	if got := l.session.Calls(); !slices.Equal(got, want) {
		l.t.Fatalf("calls = %q, want %q", got, want)
	}
}

// wantFits checks the view at the sizes of the specification.
func (l *listTest) wantFits() {
	l.t.Helper()
	for _, size := range [][2]int{{30, 10}, {40, 12}, {80, 24}, {1, 1}, {7, 3}} {
		lines := strings.Split(l.list.view(size[0], size[1]), "\n")
		if len(lines) > size[1] {
			l.t.Errorf("%dx%d: %d lines", size[0], size[1], len(lines))
		}
		for _, line := range lines {
			if w := ansi.StringWidth(line); w > size[0] {
				l.t.Errorf("%dx%d: %d columns in %q", size[0], size[1], w, ansi.Strip(line))
			}
		}
	}
}

func offer(id, name string) OfferReceivedEvent {
	return OfferReceivedEvent{ID: id, Kind: KindFile, Name: name, Size: 100}
}

func state(id, state string) ReceivedStateEvent {
	return ReceivedStateEvent{ID: id, State: state}
}

// newOffers is a focused offers list with a file for each path, whose ID is its
// position from 1.
func newOffers(t *testing.T, paths ...string) (*listTest, *offersList) {
	l, o := newListTest(t, newOffersList)
	o.focused = true
	for i, path := range paths {
		l.emit(offer(strconv.Itoa(i+1), path))
	}
	return l, o
}

func TestNestedOffers(t *testing.T) {
	l, _ := newOffers(t, "photos/a.jpg", "photos/trip/b.jpg")
	l.wantRows("> [ ] photos/ 200 B")
	l.press("enter")
	l.wantRows("> ..", "[ ] trip/ 100 B", "[ ] a.jpg 100 B")
	if heading := l.lines(80, 20)[0]; heading != "Para baixar · photos" {
		t.Errorf("heading = %q", heading)
	}
	l.press("esc")
	l.wantRows("> [ ] photos/ 200 B")
	l.press("enter", "enter")
	l.wantRows("> [ ] photos/ 200 B")
	l.press("enter", "down", "down", "enter")
	l.wantRows("..", "[ ] trip/ 100 B", "> [ ] a.jpg 100 B")
	l.wantCalls()
}

func TestFolderBecomesEmpty(t *testing.T) {
	l, _ := newOffers(t, "music/x.mp3", "photos/trip/b.jpg")
	l.press("down", "enter", "down", "enter")
	l.wantRows("> ..", "[ ] b.jpg 100 B")
	l.emit(OfferRemovedEvent{ID: "2"})
	l.wantRows("> [ ] music/ 100 B")
}

func TestPartlySelectedFolder(t *testing.T) {
	l, _ := newOffers(t, "photos/a.jpg", "photos/b.jpg", "photos/c.jpg")
	l.press("enter", "down", "space", "esc")
	l.wantRows("> [-] photos/ 300 B")
	l.press("space")
	l.wantRows("> [x] photos/ 300 B")
	l.press("space")
	l.wantRows("> [ ] photos/ 300 B")
}

func TestOfferAddedToSelectedFolder(t *testing.T) {
	l, _ := newOffers(t, "photos/a.jpg")
	l.press("space")
	l.emit(offer("2", "photos/b.jpg"))
	l.wantRows("> [-] photos/ 200 B")
}

func TestSelectAllOfLevel(t *testing.T) {
	l, _ := newOffers(t, "p/trip/b.jpg", "p/a.jpg", "other")
	l.press("enter", "a")
	l.wantRows("> ..", "[x] trip/ 100 B", "[x] a.jpg 100 B")
	l.press("space")
	l.wantRows("> ..", "[x] trip/ 100 B", "[x] a.jpg 100 B")
	l.press("esc")
	l.wantRows("> [x] p/ 200 B", "[ ] other 100 B")
	l.press("enter", "a")
	l.wantRows("> ..", "[ ] trip/ 100 B", "[ ] a.jpg 100 B")
}

func TestDownloadFolder(t *testing.T) {
	l, _ := newOffers(t, "photos/a.jpg", "photos/b.jpg", "photos/trip/c.jpg", "z.txt")
	l.press("d")
	l.wantCalls("pull 1 2 3")
}

func TestDownloadSelected(t *testing.T) {
	l, _ := newOffers(t, "b", "a", "c")
	l.press("down", "space", "up", "space", "down", "down", "d")
	l.wantCalls("pull 1 2")
}

func TestRemove(t *testing.T) {
	l, _ := newOffers(t, "a.jpg", "b.jpg")
	l.press("r")
	l.wantCalls("dismiss 1")
	l.emit(state("1", ReceivedDismissed))
	l.wantRows("> [ ] b.jpg 100 B")
}

func TestNothingToActOn(t *testing.T) {
	l, _ := newOffers(t)
	l.press("d")
	if l.status.text != text.NothingSelected {
		t.Errorf("status = %q", l.status.text)
	}
	l.wantCalls()
	l, _ = newOffers(t, "p/a")
	l.press("enter", "r")
	if l.status.text != text.NothingSelected {
		t.Errorf("status on .. = %q", l.status.text)
	}
	l.wantCalls()
}

func TestCursorStaysOnItsRow(t *testing.T) {
	l, _ := newOffers(t, "m", "n")
	l.wantRows("> [ ] m 100 B", "[ ] n 100 B")
	l.emit(offer("3", "a"))
	l.wantRows("> [ ] a 100 B", "[ ] m 100 B", "[ ] n 100 B")
	l.press("down")
	l.emit(offer("4", "b"))
	l.wantRows("[ ] a 100 B", "[ ] b 100 B", "> [ ] m 100 B", "[ ] n 100 B")
}

func TestOfferBecomesDownload(t *testing.T) {
	l, _ := newOffers(t, "a", "b")
	l.press("space")
	l.emit(state("1", ReceivedPulled))
	l.wantRows("> [ ] b 100 B")
	l.emit(state("1", ReceivedAvailable))
	l.wantRows("> [ ] a 100 B", "[ ] b 100 B")
}

func TestDownloadsAreNotOffersAgain(t *testing.T) {
	l, _ := newOffers(t, "a", "b")
	l.emit(state("1", ReceivedInterrupted), state("2", ReceivedInterrupted))
	replaced := offer("3", "a")
	replaced.Replaces = "1"
	l.emit(replaced, offer("2", "b"))
	l.wantRows(text.EmptyOffers)
	l.emit(state("3", ReceivedAvailable))
	l.wantRows("> [ ] a 100 B")
}

func TestMatchInSubfolder(t *testing.T) {
	l, o := newOffers(t, "a.txt", "iso/Ubuntu.iso", "iso/debian.iso")
	l.press("f", "u", "b", "u", "n", "t", "u")
	l.wantRows("> [ ] iso/Ubuntu.iso 100 B")
	if o.keys() != text.SearchKeys {
		t.Error("the hints are not those of the search")
	}
	l.press("enter")
	if o.searching() {
		t.Fatal("search still open")
	}
	l.wantRows("..", "[ ] debian.iso 100 B", "> [ ] Ubuntu.iso 100 B")
}

func TestSearchKeys(t *testing.T) {
	l, o := newOffers(t, "p/b", "p/a", "q d.txt", "other")
	l.press("down", "f")
	l.wantRows("> [ ] other 100 B", "[ ] p/a 100 B", "[ ] p/b 100 B", "[ ] q d.txt 100 B")
	l.press("down", "down", "esc")
	l.wantRows("[ ] p/ 200 B", "> [ ] other 100 B", "[ ] q d.txt 100 B")
	l.press("f", "x", "y")
	l.wantRows(text.NoResults)
	l.press("backspace", "backspace")
	o.update(tea.PasteMsg{Content: "P/\x1b"})
	l.wantRows("> [ ] p/a 100 B", "[ ] p/b 100 B")
	l.press("down")
	l.emit(offer("5", "p/0"), OfferRemovedEvent{ID: "3"})
	l.wantRows("[ ] p/0 100 B", "[ ] p/a 100 B", "> [ ] p/b 100 B")
	l.press("esc")
	// Inside a folder only what is below it is searched, by its relative path.
	l.press("up", "enter", "f", "p")
	l.wantRows(text.NoResults)
}

func TestActionLetters(t *testing.T) {
	l, o := newOffers(t, "a")
	l.press("f", "q", "space", "d")
	if !o.searching() || o.search.query != "q d" {
		t.Fatalf("search = %+v", o.search)
	}
	l.wantCalls()
}

func TestOffersView(t *testing.T) {
	l, o := newOffers(t, "uma pasta com um nome bem comprido demais/arquivo", "映画/フィルム.mkv",
		"um arquivo com um nome que não cabe na linha.tar.gz")
	for i := range 40 {
		l.emit(offer("x"+strconv.Itoa(i), "f"+strconv.Itoa(i)))
	}
	l.wantFits()
	l.press("f", "a")
	l.wantFits()
	l.press("esc")
	lines := l.lines(40, 5)
	if lines[0] != "Para baixar 1–4 / 43" || !strings.HasPrefix(lines[1], "> [ ] uma pasta com um") {
		t.Errorf("view = %q", lines)
	}
	for range 10 {
		l.press("down")
	}
	if lines := l.lines(40, 5); lines[0] != "Para baixar 8–11 / 43" || !strings.HasPrefix(lines[4], "> ") {
		t.Errorf("view after scrolling = %q", lines)
	}
	o.focused = false
	if view := ansi.Strip(o.view(40, 5)); strings.Contains(view, ">") {
		t.Errorf("view without focus marks the cursor: %q", view)
	}
}

func TestOffersEmpty(t *testing.T) {
	l, _ := newOffers(t)
	l.wantRows(text.EmptyOffers)
	l.wantFits()
}

// wantFast checks the time of one key press plus one view, with a generous
// bound.
func (l *listTest) wantFast() {
	l.t.Helper()
	l.list.view(80, 24)
	start := time.Now()
	const times = 20
	for range times {
		l.press("down")
		l.list.view(80, 24)
	}
	if each := time.Since(start) / times; each > 20*time.Millisecond {
		l.t.Errorf("a key press and a view take %v", each)
	}
}

func TestTenThousandOffers(t *testing.T) {
	l, _ := newOffers(t)
	batch := make(events, 0, 20000)
	for i := range 10000 {
		n := strconv.Itoa(i)
		batch = append(batch, offer(n, "f"+n), offer("p"+n, "folder/f"+n))
	}
	l.list.update(batch)
	l.press("space")
	l.wantFast()
}
