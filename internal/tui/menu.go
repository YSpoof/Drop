package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/text"
)

// menuScreen is the menu.
type menuScreen struct {
	*services
	// pending is the number of command-line paths that wait for a session.
	pending int
	// notice says why the last session ended, or is "".
	notice string
	// selected is the index of the marked entry.
	selected int
}

func newMenuScreen(s *services, pending int, notice string) *menuScreen {
	return &menuScreen{services: s, pending: pending, notice: notice}
}

func (m *menuScreen) init() tea.Cmd { return nil }

// entries are the labels of the menu and where they lead.
func (m *menuScreen) entries() ([]string, []transition) {
	return []string{text.MenuHost, text.MenuJoin, text.MenuSettings},
		[]transition{startHost, toCode, toSettings}
}

func (m *menuScreen) update(msg tea.Msg) (transition, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil, nil
	}
	_, next := m.entries()
	switch key.String() {
	case "up":
		m.selected = max(m.selected-1, 0)
	case "down":
		m.selected = min(m.selected+1, len(next)-1)
	case "enter":
		return next[m.selected], nil
	case "q":
		return quit, nil
	}
	return nil, nil
}

func (m *menuScreen) view(width, height int) string {
	labels, _ := m.entries()
	for i, label := range labels {
		labels[i] = choice(label, i == m.selected)
	}
	pending := ""
	if m.pending > 0 {
		pending = text.PendingItems(m.pending)
	}
	// The update notice is last, so it is the first to be cut off.
	return stackBlocks(width, height,
		wrapStyled(text.MenuPrompt, width, titleStyle),
		wrapStyled(strings.Join(labels, "\n"), width, lipgloss.NewStyle()),
		wrapStyled(pending, width, lipgloss.NewStyle()),
		// A notice can name a path, which is foreign text.
		wrapStyled(text.Clean(m.notice), width, errorStyle),
		wrapKeys(text.MenuKeys, width),
		wrapStyled(m.updateNotice, width, lipgloss.NewStyle()),
	)
}

// choice renders something that can be activated, marked when it is selected.
func choice(label string, selected bool) string {
	if selected {
		return "> " + selectedStyle.Render(label)
	}
	return "  " + label
}

// wrapStyled breaks s into lines of at most width columns, each in style.
func wrapStyled(s string, width int, style lipgloss.Style) string {
	lines := strings.Split(ansi.Wrap(s, max(width, 1), ""), "\n")
	for i, line := range lines {
		// Rendered as one block, short lines would be filled with spaces.
		lines[i] = style.Render(line)
	}
	return strings.Join(lines, "\n")
}

// stackBlocks puts the blocks of a screen below each other, without the empty
// ones, and with a blank line between them when that fits into height. What
// does not fit is cut off at the end.
func stackBlocks(width, height int, blocks ...string) string {
	var shown []string
	for _, block := range blocks {
		if block != "" {
			shown = append(shown, block)
		}
	}
	all := strings.Join(shown, "\n\n")
	if strings.Count(all, "\n") >= height {
		all = strings.Join(shown, "\n")
	}
	lines := strings.Split(all, "\n")
	lines = lines[:max(min(len(lines), height), 0)]
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, width, "")
	}
	return strings.Join(lines, "\n")
}
