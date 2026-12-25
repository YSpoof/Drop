package tui

import (
	"net/url"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"drop/internal/text"
)

// codeDigits is the length of a session code.
const codeDigits = 4

// codeScreen is the code entry. It stays open while a session joins the code,
// until the root shows the transfer screen or a new code entry with the reason
// of the failure.
type codeScreen struct {
	*services
	code string
	// reason says why the last join failed or Enter did nothing, or is "".
	reason string
	// joining is set while a session joins code. The fields below describe
	// that attempt.
	joining bool
	// reached is set once the server was reached, offline while it is lost.
	reached, offline bool
	// link is the last state of the connection to the host, zero before the
	// first.
	link LinkStateEvent
}

func newCodeScreen(s *services, code, reason string, joining bool) *codeScreen {
	return &codeScreen{services: s, code: code, reason: reason, joining: joining}
}

func (c *codeScreen) init() tea.Cmd { return nil }

func (c *codeScreen) update(msg tea.Msg) (transition, tea.Cmd) {
	switch msg := msg.(type) {
	case events:
		for _, e := range msg {
			c.apply(e)
		}
	case tea.PasteMsg:
		if code, ok := pastedCode(msg.Content); ok && !c.joining {
			c.code, c.reason = code, ""
		}
	case tea.KeyPressMsg:
		return c.key(msg.String()), nil
	}
	return nil, nil
}

func (c *codeScreen) apply(e Event) {
	switch e := e.(type) {
	case ServerEvent:
		c.reached, c.offline = c.reached || e.Connected, !e.Connected
	case LinkStateEvent:
		c.link = e
	}
}

func (c *codeScreen) key(key string) transition {
	switch {
	case key == "esc" && c.joining:
		return cancelJoin(c.code)
	case key == "esc":
		return toMenu
	case c.joining:
	case key == "enter":
		if len(c.code) == codeDigits {
			return startJoin(c.code)
		}
		c.reason = text.ErrCodeDigits
	case key == "backspace":
		c.code, c.reason = c.code[:max(len(c.code)-1, 0)], ""
	case len(key) == 1 && isDigits(key) && len(c.code) < codeDigits:
		c.code, c.reason = c.code+key, ""
	}
	return nil
}

// cancelJoin ends the session that is joining code and shows the code entry
// with it. Nothing can be running yet, so there is nothing to confirm.
func cancelJoin(code string) transition {
	return func(a *app) tea.Cmd {
		a.endSession()
		return a.show(newCodeScreen(a.services, code, "", false))
	}
}

// pastedCode returns the code of a pasted code or share link.
func pastedCode(pasted string) (string, bool) {
	code := strings.TrimSpace(pasted)
	if link, err := url.Parse(code); err == nil && link.Query().Has("c") {
		code = link.Query().Get("c")
	}
	return code, len(code) == codeDigits && isDigits(code)
}

func isDigits(s string) bool { return strings.Trim(s, "0123456789") == "" }

func (c *codeScreen) view(width, height int) string {
	if c.joining {
		return c.joiningView(width, height)
	}
	field := "> " + c.code + strings.Repeat("_", max(codeDigits-len(c.code), 0))
	return stackBlocks(width, height,
		wrapStyled(text.CodePrompt, width, titleStyle),
		wrapStyled(field, width, lipgloss.NewStyle()),
		wrapStyled(text.Clean(c.reason), width, errorStyle),
		wrapKeys(text.CodeEntryKeys, width),
	)
}

// joiningView looks like the waiting screen of a host.
func (c *codeScreen) joiningView(width, height int) string {
	why := ""
	if c.link.Reason != "" {
		why = c.waitingText(c.link)
	}
	return stackBlocks(width, height,
		title(text.MenuJoin, width),
		wrapStyled(text.CodeLabel(c.code), width, titleStyle),
		wrapAtSpaces(c.state(), width),
		wrapStyled(why, width, errorStyle),
		wrapKeys(text.CodeJoiningKeys, width),
	)
}

// state is the line about the connection, with the name of the host once it is
// known.
func (c *codeScreen) state() string {
	switch {
	case c.offline:
		return text.ServerLost
	case c.link.State == "" && !c.reached:
		return text.ConnectingServer
	case c.link.State == "":
		return text.JoiningSession
	case c.link.PeerName == "":
		return text.LinkState(c.link.State)
	default:
		return text.LinkState(c.link.State) + "\n" + text.PeerLabel(c.link.PeerName)
	}
}
