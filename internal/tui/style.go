package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Styles shared by the screens. Nothing is told by a style alone: a terminal
// without colors shows the same information.
var (
	titleStyle    = lipgloss.NewStyle().Bold(true)
	selectedStyle = lipgloss.NewStyle().Reverse(true)
	hintStyle     = lipgloss.NewStyle().Faint(true)
	errorStyle    = lipgloss.NewStyle().Foreground(lipgloss.Red)
)

// title renders the title line of a screen in one row.
func title(s string, width int) string {
	return titleStyle.Render(ansi.Truncate(s, width, "…"))
}

// wrapKeys renders key hints of the catalog, which are separated by two spaces,
// in as many lines as width needs. A hint is broken only when it is wider than
// a line.
func wrapKeys(keys string, width int) string {
	var lines []string
	line := ""
	for hint := range strings.SplitSeq(keys, "  ") {
		joined := line + "  " + hint
		if line != "" && ansi.StringWidth(joined) <= width {
			line = joined
			continue
		}
		if line != "" {
			lines = append(lines, line)
		}
		line = hint
	}
	lines = strings.Split(ansi.Wrap(strings.Join(append(lines, line), "\n"), max(width, 1), ""), "\n")
	for i, line := range lines {
		// Rendered as one block, short lines would be filled with spaces.
		lines[i] = hintStyle.Render(line)
	}
	return strings.Join(lines, "\n")
}
