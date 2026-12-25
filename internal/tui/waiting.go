package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/text"
)

// waitingScreen shows the code of a host until the first peer is connected. It
// learns the code and the state of the connection from the events. The root
// leaves it when the link opens or the session ends.
type waitingScreen struct {
	*services
	// code is "" until the server assigned one.
	code string
	// offline is set while the server is lost.
	offline bool
	// link is the last state of the connection to a peer, zero before the first.
	link LinkStateEvent
	// copied is the result of the last copy.
	copied copiedMsg
}

func newWaitingScreen(s *services) *waitingScreen { return &waitingScreen{services: s} }

func (w *waitingScreen) init() tea.Cmd { return nil }

func (w *waitingScreen) update(msg tea.Msg) (transition, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return w.key(msg.String())
	case events:
		for _, e := range msg {
			w.apply(e)
		}
	case copiedMsg:
		w.copied = msg
	}
	return nil, nil
}

func (w *waitingScreen) key(key string) (transition, tea.Cmd) {
	switch {
	case key == "q" || key == "esc":
		return toMenu, nil
	case w.code == "":
		return nil, nil
	case key == "c":
		return nil, w.copy(w.code, text.CodeCopied, text.CopyCodeFailed)
	case key == "C":
		return nil, w.copy(w.server.ShareLink(w.code), text.LinkCopied, text.CopyLinkFailed)
	default:
		return nil, nil
	}
}

func (w *waitingScreen) apply(e Event) {
	switch e := e.(type) {
	case ServerEvent:
		w.offline = !e.Connected
	case CodeEvent:
		if e.Code != w.code {
			// The result of a copy was about the earlier code.
			w.code, w.copied = e.Code, copiedMsg{}
		}
	case LinkStateEvent:
		w.link = e
	}
}

// view shows the large digits and the blank lines only as far as the height
// allows, and cuts what still does not fit at the end.
func (w *waitingScreen) view(width, height int) string {
	large := largeCode(w.code, width)
	content := w.layout(width, large, "\n\n")
	if lipgloss.Height(content) > height {
		content = w.layout(width, large, "\n")
	}
	if lipgloss.Height(content) > height {
		content = w.layout(width, "", "\n")
	}
	lines := strings.Split(content, "\n")
	return strings.Join(lines[:min(height, len(lines))], "\n")
}

// layout joins the parts of the screen with gap, the most important first.
func (w *waitingScreen) layout(width int, large, gap string) string {
	parts := []string{title(text.MenuHost, width)}
	if w.code != "" {
		code := titleStyle.Render(wrapAtSpaces(text.CodeLabel(w.code), width))
		if large != "" {
			code += "\n" + large
		}
		parts = append(parts, code, wrapAtSpaces(text.LinkLabel(w.server.ShareLink(w.code)), width))
	}
	parts = append(parts, wrapAtSpaces(w.state(), width))
	if w.link.State == LinkWaiting {
		parts = append(parts, errorStyle.Render(wrapAtSpaces(w.waitingText(w.link), width)))
	}
	if w.copied.status != "" {
		status := wrapAtSpaces(w.copied.status, width)
		if w.copied.failed {
			status = errorStyle.Render(status)
		}
		parts = append(parts, status)
	}
	parts = append(parts, wrapKeys(text.WaitingKeys, width))
	if w.updateNotice != "" {
		parts = append(parts, wrapAtSpaces(w.updateNotice, width))
	}
	return strings.Join(parts, gap)
}

// state is the line about the connection, with the name of the peer that is
// connecting.
func (w *waitingScreen) state() string {
	switch {
	case w.offline:
		return text.ServerLost
	case w.link.State == LinkConnecting:
		return text.LinkState(LinkConnecting) + "\n" + text.PeerLabel(w.link.PeerName)
	case w.code == "":
		return text.RequestingCode
	default:
		return text.WaitingPeer
	}
}

// wrapAtSpaces breaks s into lines of at most width columns. Unlike ansi.Wrap
// alone it does not break at hyphens, so that a link is broken only when it is
// wider than a line.
func wrapAtSpaces(s string, width int) string {
	const unbreakable = "\u2011"
	wrapped := ansi.Wrap(strings.ReplaceAll(s, "-", unbreakable), width, "")
	return strings.ReplaceAll(wrapped, unbreakable, "-")
}

// digitRows draws the digits 0 to 9, each three columns wide and followed by a
// space.
var digitRows = [...]string{
	"###  #  ### ### # # ### ### ### ### ### ",
	"# # ##    #   # # # #   #     # # # # # ",
	"# #  #  ### ### ### ### ###   # ### ### ",
	"# #  #  #     #   #   # # #   # # #   # ",
	"### ### ### ###   # ### ###   # ### ### ",
}

// largeCode draws code in large digits, or returns "" when they are wider than
// width.
func largeCode(code string, width int) string {
	// A digit is six columns wide, and two columns separate two digits.
	if code == "" || strings.Trim(code, "0123456789") != "" || len(code)*8-2 > width {
		return ""
	}
	var rows []string
	for _, row := range digitRows {
		var digits []string
		for _, digit := range code {
			at := int(digit-'0') * 4
			digits = append(digits, row[at:at+3])
		}
		rows = append(rows, strings.Join(digits, " "))
	}
	return strings.NewReplacer("#", "██", " ", "  ").Replace(strings.Join(rows, "\n"))
}
