package tui

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"drop/internal/text"
)

const mib = 1 << 20

// downloadsTest is a focused downloads list with a clock that the test moves.
type downloadsTest struct {
	*listTest
	d     *downloadsList
	clock time.Time
}

func newDownloads(t *testing.T) *downloadsTest {
	l, d := newListTest(t, newDownloadsList)
	test := &downloadsTest{listTest: l, d: d, clock: time.Unix(1000, 0)}
	d.focused = true
	d.now = func() time.Time { return test.clock }
	return test
}

// pull reports offers of 100 MiB that were pulled, with their paths as IDs.
func (l *downloadsTest) pull(names ...string) {
	for _, name := range names {
		l.emit(OfferReceivedEvent{ID: name, Kind: KindFile, Name: name, Size: 100 * mib},
			state(name, ReceivedPulled))
	}
}

// run starts a download and reports mibs done, then 10 MiB more a second later.
func (l *downloadsTest) run(id string, mibs int64) tea.Cmd {
	l.emit(state(id, ReceivedReceiving), ProgressEvent{ID: id, Bytes: (mibs - 10) * mib, Size: 100 * mib})
	l.clock = l.clock.Add(time.Second)
	return l.emit(ProgressEvent{ID: id, Bytes: mibs * mib, Size: 100 * mib})
}

func failed(id, reason string) ReceivedStateEvent {
	return ReceivedStateEvent{ID: id, State: ReceivedFailed, Reason: reason}
}

func TestSeveralDownloadsRequested(t *testing.T) {
	l := newDownloads(t)
	l.wantRows(text.EmptyDownloads)
	l.pull("1", "2", "3", "4", "5")
	l.emit(state("1", ReceivedReceiving))
	rows := l.lines(80, 20)[1:]
	if !strings.Contains(rows[0], "1 baixando") {
		t.Errorf("first row = %q", rows[0])
	}
	if want := []string{"2 na fila", "3 na fila", "4 na fila", "5 na fila"}; !slices.Equal(rows[1:], want) {
		t.Errorf("rows = %q, want %q", rows[1:], want)
	}
}

func TestDownloadsOrder(t *testing.T) {
	l := newDownloads(t)
	l.pull("a", "b", "c", "d", "e")
	l.emit(state("a", ReceivedDone), failed("c", "space"), state("d", ReceivedReceiving))
	l.wantRows(
		"> d baixando ░░░░░░░░░░ 0% 0 B de 100,0 MB",
		"b na fila",
		"e na fila",
		"c falhou: não há espaço suficiente no disco",
		"a concluído 100,0 MB")
}

func TestCursorStaysOnItsDownload(t *testing.T) {
	l := newDownloads(t)
	l.pull("a", "b", "c")
	l.press("down")
	l.emit(state("c", ReceivedReceiving), state("a", ReceivedDone))
	if item := l.d.current(); item.id != "b" {
		t.Errorf("cursor on %q", item.id)
	}
	// At the top the cursor stays there.
	l.press("up", "up")
	l.emit(state("c", ReceivedDone))
	if item := l.d.current(); item.id != "b" {
		t.Errorf("cursor at the top on %q", item.id)
	}
}

func TestTryDiskFullAgain(t *testing.T) {
	l := newDownloads(t)
	l.pull("a", "b")
	l.emit(failed("a", "space"))
	l.press("down", "d")
	l.wantCalls("pull a")
	row := l.d.current()
	l.emit(state("a", ReceivedPulled))
	if l.d.current() != row || len(l.d.rows) != 2 {
		t.Error("the download did not keep its row")
	}
	l.wantRows("b na fila", "> a na fila")
}

func TestSavedUnderAnotherName(t *testing.T) {
	l := newDownloads(t)
	l.pull("a.txt")
	l.emit(ReceivedStateEvent{ID: "a.txt", State: ReceivedDone, SavedAs: "a (1).txt"})
	l.wantRows("> a (1).txt concluído 100,0 MB")
}

func TestStoredFileIsDone(t *testing.T) {
	l := newDownloads(t)
	l.emit(offer("1", "a"), ReceivedStateEvent{ID: "1", State: ReceivedDone, SavedAs: "a"})
	l.wantRows("> a concluído 100 B")
}

func TestRunningDownload(t *testing.T) {
	l := newDownloads(t)
	l.pull("big.iso")
	if cmd := l.run("big.iso", 50); cmd == nil {
		t.Error("nothing redraws a stall")
	}
	l.wantRows("> big.iso baixando █████░░░░░ 50% 50,0 MB de 100,0 MB 10,0 MB/s 5 s")
	// The percentage stays in every width.
	for _, width := range []int{30, 40} {
		if row := l.lines(width, 5)[1]; !strings.Contains(row, "50%") || !strings.Contains(row, "5 s") {
			t.Errorf("row at %d = %q", width, row)
		}
	}
	// The speed follows a change slowly.
	l.clock = l.clock.Add(time.Second)
	l.emit(ProgressEvent{ID: "big.iso", Bytes: 52 * mib, Size: 100 * mib})
	l.wantRows("> big.iso baixando █████░░░░░ 52% 52,0 MB de 100,0 MB 8,0 MB/s 6 s")
}

func TestStalledTransfer(t *testing.T) {
	l := newDownloads(t)
	l.pull("big.iso")
	l.run("big.iso", 50)
	l.clock = l.clock.Add(stallTime)
	if _, cmd := l.d.update(stalledMsg{&l.d.timer}); cmd != nil {
		t.Error("the timer of a stalled transfer runs on")
	}
	l.wantRows("> big.iso baixando █████░░░░░ 50% 50,0 MB de 100,0 MB")
	// The pause does not count once bytes arrive again.
	l.emit(ProgressEvent{ID: "big.iso", Bytes: 60 * mib, Size: 100 * mib})
	l.clock = l.clock.Add(time.Second)
	l.emit(ProgressEvent{ID: "big.iso", Bytes: 70 * mib, Size: 100 * mib})
	l.wantRows("> big.iso baixando ███████░░░ 70% 70,0 MB de 100,0 MB 10,0 MB/s 3 s")
}

func TestStallTimerWaitsAgain(t *testing.T) {
	l := newDownloads(t)
	l.pull("big.iso")
	l.run("big.iso", 50)
	if _, cmd := l.d.update(stalledMsg{&l.d.timer}); cmd == nil {
		t.Error("the timer stopped while bytes arrive")
	}
	if _, cmd := l.d.update(stalledMsg{&stallTimer{}}); cmd != nil {
		t.Error("the timer of another list was taken")
	}
}

func TestCancelRunningDownload(t *testing.T) {
	l := newDownloads(t)
	l.pull("a", "b")
	l.run("a", 40)
	l.press("x")
	l.wantCalls("stop a")
	l.emit(state("a", ReceivedAvailable), state("b", ReceivedReceiving))
	l.wantRows("> b baixando ░░░░░░░░░░ 0% 0 B de 100,0 MB")
}

func TestCancelWaitingDownload(t *testing.T) {
	l := newDownloads(t)
	l.pull("a", "b")
	l.press("down", "x")
	l.wantCalls("stop b")
	l.emit(state("b", ReceivedAvailable))
	l.wantRows("> a na fila")
}

func TestDownloadAgain(t *testing.T) {
	l := newDownloads(t)
	l.pull("a")
	l.run("a", 40)
	l.emit(state("a", ReceivedAvailable))
	l.wantRows(text.EmptyDownloads)
	l.emit(state("a", ReceivedPulled))
	l.wantRows("> a na fila 40%")
}

func TestCancelEndedDownload(t *testing.T) {
	l := newDownloads(t)
	l.pull("a", "b")
	l.emit(state("a", ReceivedDone), failed("b", "read"))
	l.press("x", "down", "x", "up", "up")
	l.wantCalls()
}

func TestConnectionLost(t *testing.T) {
	l := newDownloads(t)
	l.pull("a")
	l.run("a", 40)
	l.emit(state("a", ReceivedInterrupted))
	l.wantRows("> a esperando quem envia voltar 40%")
	if row := l.lines(30, 5)[1]; !strings.Contains(row, "esperando") || !strings.Contains(row, "40%") {
		t.Errorf("narrow row = %q", row)
	}
	// It still counts as waiting.
	l.press("x")
	l.wantCalls("stop a")
}

func TestSenderReturns(t *testing.T) {
	for _, test := range []struct {
		name, id, replaces string
	}{
		{"returned", "a", ""},
		{"restarted", "new", "a"},
	} {
		t.Run(test.name, func(t *testing.T) {
			l := newDownloads(t)
			l.pull("a", "b")
			l.run("a", 40)
			l.emit(state("a", ReceivedInterrupted), state("b", ReceivedInterrupted))
			row := l.d.current()
			l.emit(OfferReceivedEvent{
				ID: test.id, Kind: KindFile, Name: "a", Size: 100 * mib, Held: 40 * mib, Replaces: test.replaces,
			})
			l.wantRows("> a esperando quem envia voltar 40%", "b esperando quem envia voltar 0%")
			l.emit(state(test.id, ReceivedPulled))
			l.wantRows("> a na fila 40%", "b esperando quem envia voltar 0%")
			if l.d.current() != row {
				t.Error("the download did not keep its row")
			}
			l.press("x")
			l.wantCalls("stop " + test.id)
		})
	}
}

func TestNotOfferedAfterReturn(t *testing.T) {
	l := newDownloads(t)
	l.pull("a")
	l.emit(state("a", ReceivedInterrupted), OfferRemovedEvent{ID: "a"})
	l.wantRows("> a falhou: o outro dispositivo não oferece mais o arquivo")
	l.press("x", "d")
	l.wantCalls()
	if want := text.DownloadFailed("a", text.NoLongerOffered); l.status.text != want {
		t.Errorf("status = %q, want %q", l.status.text, want)
	}
}

func TestWithdrawnDownloads(t *testing.T) {
	l := newDownloads(t)
	l.pull("done", "full", "running", "waiting")
	l.emit(state("done", ReceivedDone), failed("full", "space"), state("running", ReceivedReceiving))
	l.emit(OfferRemovedEvent{ID: "done"}, OfferRemovedEvent{ID: "full"},
		OfferRemovedEvent{ID: "running"}, OfferRemovedEvent{ID: "waiting"})
	gone := "falhou: o outro dispositivo não oferece mais o arquivo"
	l.wantRows("> waiting "+gone, "running "+gone,
		"full falhou: não há espaço suficiente no disco", "done concluído 100,0 MB")
	l.press("down", "down", "d")
	l.wantCalls()
	// The peer offers it again, as a new item of the offers list.
	l.emit(offer("full", "full"))
	l.wantRows("waiting "+gone, "running "+gone, "> done concluído 100,0 MB")
}

func TestOnlyOffered(t *testing.T) {
	l := newDownloads(t)
	l.emit(offer("1", "a"))
	l.wantRows(text.EmptyDownloads)
	l.emit(OfferRemovedEvent{ID: "1"}, state("1", ReceivedPulled))
	l.wantRows(text.EmptyDownloads)
}

func TestDismissedOffer(t *testing.T) {
	l := newDownloads(t)
	l.emit(offer("1", "a"), state("1", ReceivedDismissed))
	l.wantRows(text.EmptyDownloads)
}

func TestDesktopAppIsReceivingTheFile(t *testing.T) {
	l := newDownloads(t)
	l.pull("big.iso", "other")
	l.emit(failed("big.iso", "inUse"), state("other", ReceivedReceiving))
	rows := l.lines(80, 20)[1:]
	if rows[1] != "big.iso o arquivo está em uso por outro Drop" || !strings.Contains(rows[0], "other baixando") {
		t.Errorf("rows = %q", rows)
	}
}

func TestTryFileInUseAgain(t *testing.T) {
	l := newDownloads(t)
	l.pull("big.iso")
	l.emit(failed("big.iso", "inUse"))
	l.press("d")
	l.wantCalls("pull big.iso")
	l.emit(state("big.iso", ReceivedPulled), state("big.iso", ReceivedReceiving))
	if row := l.lines(80, 20)[1]; !strings.Contains(row, "baixando") {
		t.Errorf("row = %q", row)
	}
}

func TestReceivedTextRow(t *testing.T) {
	l := newDownloads(t)
	l.pull("a")
	content := "\nOlá\x1b[2J\tmundo\r\nsegunda linha"
	l.emit(OfferReceivedEvent{ID: "t", Kind: KindText, Text: content}, state("t", ReceivedDone))
	l.wantRows("> a na fila", "Texto: Olá[2J mundo")
	if l.status.text != text.ReceivedText {
		t.Errorf("status = %q", l.status.text)
	}
	if _, ok := l.d.textAtCursor(); ok {
		t.Error("a file was taken for a text")
	}
	l.press("down", "d", "x")
	if got, ok := l.d.textAtCursor(); !ok || got != content {
		t.Errorf("text = %q, %v", got, ok)
	}
	l.emit(OfferRemovedEvent{ID: "t"})
	l.wantRows("a na fila", "> Texto: Olá[2J mundo")
	l.wantCalls()
}

func TestDownloadsView(t *testing.T) {
	l := newDownloads(t)
	l.wantFits()
	l.pull("uma pasta/com um arquivo de nome bem comprido demais.tar.gz", "映画/フィルム.mkv", "c", "d")
	l.run("uma pasta/com um arquivo de nome bem comprido demais.tar.gz", 40)
	l.emit(failed("c", "space"), OfferReceivedEvent{ID: "t", Kind: KindText, Text: strings.Repeat("texto longo ", 20)})
	l.wantFits()
	lines := l.lines(30, 4)
	if lines[0] != "Downloads 1–3 / 5" || !strings.HasPrefix(lines[1], "> …") {
		t.Errorf("view = %q", lines)
	}
}

func TestTenThousandDownloads(t *testing.T) {
	l := newDownloads(t)
	batch := make(events, 0, 20000)
	for i := range 10000 {
		n := strconv.Itoa(i)
		batch = append(batch, offer(n, "f"+n), state(n, ReceivedPulled))
	}
	l.d.update(batch)
	l.emit(state("0", ReceivedReceiving))
	l.wantFast()
}
