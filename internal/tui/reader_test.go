package tui

import (
	"os"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/text"
)

// receivedText is a text from the peer.
func receivedText(id, content string) OfferReceivedEvent {
	return OfferReceivedEvent{ID: id, Kind: KindText, Text: content}
}

// reading runs test with the reader open on a text from the peer.
func reading(t *testing.T, content string, test func(h *harness)) {
	t.Helper()
	guestLinked(t, func(h *harness) {
		h.emit(receivedText("t", content), state("t", ReceivedDone))
		h.waitingShows(text.ReceivedText, "Texto: ")
		h.press("tab", "enter")
		h.waitingShows(text.ReceivedText, "pgup/pgdn página")
		test(h)
	})
}

// Requirement: Received text.

func TestReadAndCopy(t *testing.T) {
	const content = "Olá, João\r\n\tsegunda\x1b[2J \u202elinha"
	reading(t, content, func(h *harness) {
		h.waitingShows("Olá, João segunda[2J linha")
		h.waitingHides("\x1b", "\u202e", text.ListOffers, "x cancelar")
		h.press("c")
		if !slices.Equal(h.copied, []string{content}) {
			t.Errorf("clipboard = %q, want the text unchanged", h.copied)
		}
		h.waitingShows(text.TextCopied)
		h.press("q", "e", "d", "tab")
		h.waitingShows("pgup/pgdn página")
		h.press("esc")
		h.waitingShows(text.ListOffers, "x cancelar")
		h.waitingHides("pgup/pgdn página")
	})
}

func TestNotSavedAsFile(t *testing.T) {
	reading(t, "texto", func(h *harness) {
		h.wantCalls()
		entries, err := os.ReadDir(h.sessions.Last().DownloadDir)
		if err != nil || len(entries) != 0 {
			t.Errorf("download folder holds %v, %v", entries, err)
		}
	})
}

func TestReaderScrolls(t *testing.T) {
	var lines []string
	for i := range 100 {
		lines = append(lines, "linha "+string(rune('a'+i%26))+strings.Repeat("x", i/26))
	}
	reading(t, strings.Join(lines, "\n"), func(h *harness) {
		// The first and the last line that are shown.
		wantShown := func(first, last string) {
			t.Helper()
			rows := strings.Split(h.text(), "\n")
			end := slices.IndexFunc(rows, func(row string) bool { return strings.HasPrefix(row, "↑/↓") })
			if rows[2] != first || !slices.Contains(rows[2:end], last) || rows[end-2] != last {
				t.Errorf("shown from %q to %q, want %q to %q:\n%s", rows[2], rows[end-2], first, last, h.text())
			}
		}
		h.press("up")
		wantShown(lines[0], lines[19])
		h.waitingShows("1–20 / 100")
		h.press("down")
		wantShown(lines[1], lines[20])
		h.press("pgdown")
		wantShown(lines[21], lines[40])
		h.press("pgup", "pgup")
		wantShown(lines[0], lines[19])
		h.press("pgdown", "pgdown", "pgdown", "pgdown", "pgdown", "pgdown", "down")
		wantShown(lines[80], lines[99])
		h.press("up")
		wantShown(lines[79], lines[98])
	})
}

// The whole text is shown at every width.
func TestReaderWraps(t *testing.T) {
	content := "  recuo e " + strings.Repeat("palavra映画 ", 60) + strings.Repeat("z", 300) +
		"\n\n" + strings.Repeat(" ", 100) + "-fim\n"
	reading(t, content, func(h *harness) {
		h.wantFits()
		reader := h.app.session.transfer.reader
		for _, width := range []int{40, 80, 200} {
			view := ansi.Strip(reader.view(width, 1000))
			fits(t, view, width, 1000)
			_, shown, _ := strings.Cut(view, "\n")
			if strings.Join(strings.Fields(shown), "") != strings.Join(strings.Fields(content), "") {
				t.Errorf("at %d columns the text is not complete:\n%s", width, shown)
			}
		}
		// A narrower terminal has more lines, a wider one fewer.
		h.send(tea.WindowSizeMsg{Width: 40, Height: 12})
		h.press("pgdown", "pgdown", "pgdown", "pgdown")
		h.wantFits()
	})
}
