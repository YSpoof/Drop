package tui

import (
	"strings"

	"charm.land/lipgloss/v2"

	"drop/internal/text"
)

// The keys that can open the confirmation.
const (
	// keyLeave asks to end the session and go to the menu.
	keyLeave = "q"
	// keyExit asks to end the program. It works on every screen.
	keyExit = "ctrl+c"
)

// confirmation is the question that covers the screen before a session with
// running transfers is left, or the program ends during a session. Its value is
// the key that opened it. The session runs on behind it.
type confirmation string

// answer is what a key means to the confirmation.
type answer int

const (
	answerNone answer = iota
	// answerContinue closes the confirmation.
	answerContinue
	answerLeave
	answerExit
)

// answer returns the meaning of a key: the one that opened the confirmation
// confirms it, and Ctrl+C always confirms the end of the program.
func (c confirmation) answer(key string) answer {
	switch {
	case key == keyExit:
		return answerExit
	case key == string(c):
		return answerLeave
	case key == "esc":
		return answerContinue
	default:
		return answerNone
	}
}

// view renders the question with the number of transfers that would stop.
func (c confirmation) view(width, height, stops int) string {
	heading := text.ConfirmLeaveTitle
	if c == keyExit {
		heading = text.ConfirmExitTitle
	}
	lines := []string{titleStyle.Render(heading), "", text.ConfirmStops(stops), "", hintStyle.Render(text.ConfirmKeys(string(c)))}
	if height < 10 {
		lines = []string{lines[0], lines[2], lines[4]}
	}
	box := lipgloss.NewStyle().Width(min(width, 60)).Align(lipgloss.Center).Render(strings.Join(lines, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}
