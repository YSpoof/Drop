package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/text"
)

// textReader shows a received text in the place of the lists of the transfer
// screen, which opens it and closes it with Esc.
type textReader struct {
	*services
	// content is the text as the peer sent it, which is what is copied.
	content string
	// lines is the text wrapped to width columns.
	lines []string
	width int
	// top is the first line that is shown, and page how many fit.
	top, page int
}

func newTextReader(s *services, content string) *textReader {
	return &textReader{services: s, content: content}
}

func (r *textReader) init() tea.Cmd { return nil }

func (r *textReader) update(msg tea.Msg) (transition, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil, nil
	}
	switch key.String() {
	case "up":
		r.top--
	case "down":
		r.top++
	case "pgup":
		r.top -= r.page
	case "pgdown":
		r.top += r.page
	case "c":
		return nil, r.copy(r.content, text.TextCopied, text.CopyTextFailed)
	}
	r.clamp()
	return nil, nil
}

// clamp keeps the last page full.
func (r *textReader) clamp() { r.top = max(min(r.top, len(r.lines)-r.page), 0) }

func (r *textReader) view(width, height int) string {
	if width != r.width {
		// Wrap lets a line of spaces before a hyphen be too long.
		wrapped := ansi.Hardwrap(ansi.Wrap(text.CleanBlock(r.content), width, ""), width, true)
		r.width, r.lines = width, strings.Split(wrapped, "\n")
	}
	r.page = max(height-1, 0)
	r.clamp()
	shown := r.lines[r.top:min(r.top+r.page, len(r.lines))]
	heading := text.ReceivedText
	if len(shown) < len(r.lines) {
		heading += "  " + text.ScrollPosition(r.top+1, r.top+len(shown), len(r.lines))
	}
	return strings.Join(append([]string{title(heading, width)}, shown...), "\n")
}
