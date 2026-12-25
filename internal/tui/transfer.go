package tui

import (
	"errors"
	"io/fs"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/text"
)

// The smallest terminal that the transfer screen fits in, which
// text.TerminalTooSmall names.
const (
	minWidth  = 40
	minHeight = 12
)

const (
	// minBody is the least height of the lists: three headings and a row.
	minBody = 4
	// noticeRows is the most rows that one message takes.
	noticeRows = 3
)

// The lists by their position on the screen.
const (
	focusOffers = iota
	focusDownloads
	focusSent
	listCount
)

// transferScreen is the screen of a session: the header, the three lists, or
// the path field or a received text in their place, and the status line. It exists from the start of the session, so it has seen
// every event when it is shown.
//
// Each list is a screen of its own file whose transition is always nil. It gets
// every message except the keys and pastes meant for another part. Its view
// starts with its heading, which shows the scroll position when not all rows
// fit, and marks the cursor only while the list has the focus.
type transferScreen struct {
	*services
	session Session
	// hosting is set when this device has the code.
	hosting bool
	code    string
	// link is the last state of the connection to the peer, and linked is set
	// once it was open.
	link   LinkStateEvent
	linked bool
	// ended says why the session is over. Its text is "" before.
	ended statusLine
	// offline is set while the server is lost.
	offline bool
	status  *statusLine

	offers    *offersList
	downloads *downloadsList
	sent      *sentList
	focus     int

	// reader is the open text, or nil.
	reader *textReader
	// input is the open path field, or nil, and problem says why its path cannot
	// be sent.
	input   *pathInput
	problem string
}

// pathCheckedMsg is the result of checking the path typed into input.
type pathCheckedMsg struct {
	input *pathInput
	typed string
	path  string
	// folder is set when path is a folder.
	folder bool
	err    error
}

// statusLine is the last message of the transfer screen. The lists set it.
type statusLine struct {
	text   string
	failed bool
}

func newTransferScreen(s *services, session Session, hosting bool) *transferScreen {
	status := &statusLine{}
	t := &transferScreen{
		services:  s,
		session:   session,
		hosting:   hosting,
		status:    status,
		offers:    newOffersList(session, status),
		downloads: newDownloadsList(session, status),
		sent:      newSentList(session, status),
	}
	t.setFocus(focusOffers)
	return t
}

// lists returns the lists in their order on the screen.
func (t *transferScreen) lists() []screen { return []screen{t.offers, t.downloads, t.sent} }

func (t *transferScreen) setFocus(focus int) {
	t.focus = focus
	t.offers.focused = focus == focusOffers
	t.downloads.focused = focus == focusDownloads
	t.sent.focused = focus == focusSent
}

func (t *transferScreen) init() tea.Cmd { return nil }

func (t *transferScreen) update(msg tea.Msg) (transition, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return t.key(msg)
	case tea.PasteMsg:
		if t.input != nil {
			return t.edit(msg)
		}
		if t.reader == nil {
			return t.offers.update(msg)
		}
		return nil, nil
	case pathCheckedMsg:
		t.add(msg)
		return nil, nil
	case copiedMsg:
		*t.status = statusLine{msg.status, msg.failed}
		return nil, nil
	case events:
		return nil, t.receive(msg)
	}
	return nil, t.forward(msg)
}

// receive applies a batch of events. The lists get what came before a change of
// the connection first, so that the status line ends with the newest message.
func (t *transferScreen) receive(batch events) tea.Cmd {
	var cmds []tea.Cmd
	from := 0
	for i, e := range batch {
		if _, ok := e.(LinkStateEvent); ok {
			cmds = append(cmds, t.forward(batch[from:i]))
			from = i
		}
		t.apply(e)
	}
	return tea.Batch(append(cmds, t.forward(batch[from:]))...)
}

// forward gives a message other than a key or a paste to every part.
func (t *transferScreen) forward(msg tea.Msg) tea.Cmd {
	parts := t.lists()
	if t.input != nil {
		parts = append(parts, t.input)
	}
	var cmds []tea.Cmd
	for _, part := range parts {
		_, cmd := part.update(msg)
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

func (t *transferScreen) apply(e Event) {
	switch e := e.(type) {
	case ServerEvent:
		t.offline = !e.Connected
	case CodeEvent:
		t.code = e.Code
	case LinkStateEvent:
		t.linkChanged(e)
	case AddedProblemEvent:
		*t.status = statusLine{text.AddedProblem(e.Reason, e.Path), true}
	case SessionEndedEvent:
		t.ended = statusLine{t.outcomeText(e), e.Outcome != OutcomeEnded}
		*t.status = statusLine{}
		t.input = nil
	}
}

// linkChanged says what happened to the connection. Until the first one is open
// the screens before this one do.
func (t *transferScreen) linkChanged(e LinkStateEvent) {
	t.link = e
	if !t.linked {
		t.linked = e.State == LinkConnected
		return
	}
	switch {
	case e.State == LinkReconnecting:
		*t.status = statusLine{text.ConnectionLost, true}
	case e.State == LinkWaiting:
		*t.status = statusLine{t.waitingText(e), e.Reason != "left"}
	case e.State == LinkConnected && e.Peer == "new":
		*t.status = statusLine{text: text.PeerConnected(e.PeerName)}
	case e.State == LinkConnected:
		*t.status = statusLine{text: text.ConnectionRestored}
	}
}

func (t *transferScreen) key(msg tea.KeyPressMsg) (transition, tea.Cmd) {
	switch {
	case t.reader != nil:
		if msg.String() == "esc" {
			t.reader = nil
			return nil, nil
		}
		return t.reader.update(msg)
	case t.input != nil:
		return t.inputKey(msg)
	case t.offers.searching():
		return t.offers.update(msg)
	}
	switch key := msg.String(); {
	case key == keyLeave:
		return toMenu, nil
	case key == "tab":
		t.setFocus((t.focus + 1) % listCount)
	case key == "shift+tab":
		t.setFocus((t.focus + listCount - 1) % listCount)
	case t.over() && !slices.Contains([]string{"up", "down", "enter", "esc"}, key):
		// Only looking around has an effect.
	case key == "e":
		t.input, t.problem = newPathInput("", true), ""
		return nil, t.input.init()
	case key == "c" && t.sharing():
		return nil, t.copy(t.code, text.CodeCopied, text.CopyCodeFailed)
	case key == "C" && t.sharing():
		return nil, t.copy(t.server.ShareLink(t.code), text.LinkCopied, text.CopyLinkFailed)
	case key == "enter" && t.focus == focusDownloads:
		if content, ok := t.downloads.textAtCursor(); ok {
			t.reader = newTextReader(t.services, content)
		}
	default:
		return t.lists()[t.focus].update(msg)
	}
	return nil, nil
}

// inputKey handles a key while the path field is open. Tab completes there.
func (t *transferScreen) inputKey(msg tea.KeyPressMsg) (transition, tea.Cmd) {
	switch msg.String() {
	case "esc":
		t.input = nil
		return nil, nil
	case "enter":
		// The path can be on a disk that does not answer, so a command reads it.
		checked := pathCheckedMsg{input: t.input, typed: t.input.value()}
		return nil, func() tea.Msg {
			checked.path, checked.folder, checked.err = resolvePath(checked.typed)
			return checked
		}
	default:
		return t.edit(msg)
	}
}

// edit gives a key or a paste to the path field.
func (t *transferScreen) edit(msg tea.Msg) (transition, tea.Cmd) {
	t.problem = ""
	return t.input.update(msg)
}

// add offers a checked path and closes the field, unless the field was closed or
// changed in the meantime.
func (t *transferScreen) add(checked pathCheckedMsg) {
	if checked.input != t.input || checked.typed != t.input.value() {
		return
	}
	switch {
	case errors.Is(checked.err, fs.ErrNotExist):
		t.problem = text.ErrNoPath
		return
	case checked.err != nil:
		t.problem = text.ErrPath(text.Clean(text.ErrorDetail(checked.err)))
		return
	case checked.folder:
		t.sent.addFolder(checked.path)
	default:
		t.session.AddFile(checked.path)
	}
	t.input = nil
}

// over reports whether the session has ended.
func (t *transferScreen) over() bool { return t.ended.text != "" }

// sharing reports whether this device has a code that others can join.
func (t *transferScreen) sharing() bool { return t.hosting && t.code != "" && !t.over() }

// keys are the key hints of the part that gets the keys.
func (t *transferScreen) keys() string {
	switch {
	case t.reader != nil:
		return text.ReaderKeys
	case t.input != nil:
		return text.PathKeys
	case t.offers.searching():
		return t.offers.keys()
	case t.over():
		return text.EndedKeys + "  " + text.LeaveKeys
	}
	focused := []string{t.offers.keys(), t.downloads.keys(), t.sent.keys()}[t.focus]
	hints := []string{focused, text.ListKeys}
	if t.sharing() {
		hints = append(hints, text.CopyKeys)
	}
	return strings.Join(append(hints, text.LeaveKeys), "  ")
}

func (t *transferScreen) view(width, height int) string {
	if width < minWidth || height < minHeight {
		return stackBlocks(width, height, wrapStyled(text.TerminalTooSmall, width, lipgloss.NewStyle()))
	}
	lines := t.header(width)
	footer := strings.Split(wrapKeys(t.keys(), width), "\n")
	room := height - len(lines) - len(footer) - minBody
	ended := t.ended.lines(width, room)
	footer = slices.Concat(ended, t.status.lines(width, room-len(ended)), footer)
	rows := height - len(footer)
	lines = append(lines, strings.Split(t.body(width, rows-len(lines)), "\n")...)
	// The hints stay in the last rows.
	lines = append(lines, slices.Repeat([]string{""}, rows-len(lines))...)
	return strings.Join(append(lines, footer...), "\n")
}

// header renders the connection, the code and the peer in one or two lines.
func (t *transferScreen) header(width int) []string {
	line := text.LinkState(t.link.State)
	var parts []string
	waiting := t.link.State == LinkWaiting
	switch {
	case t.over():
		line = text.LinkState("ended")
	case waiting && t.offline:
		line = text.ServerLost
	}
	if t.link.LAN && !waiting && !t.over() {
		parts = append(parts, text.LabelLAN)
	}
	if t.sharing() {
		parts = append(parts, text.CodeLabel(t.code))
	}
	if t.link.PeerName != "" && !waiting {
		parts = append(parts, text.PeerLabel(t.link.PeerName))
	}
	var lines []string
	for _, part := range parts {
		joined := line + " · " + part
		if ansi.StringWidth(joined) > width {
			lines = append(lines, title(line, width))
			joined = part
		}
		line = joined
	}
	return append(lines, title(line, width))
}

// body renders the text or the path field that is open, or else the lists. The
// other lists take only the rows they need, up to a
// quarter each, and the focused one takes the rest.
func (t *transferScreen) body(width, rows int) string {
	if t.reader != nil {
		return t.reader.view(width, rows)
	}
	if t.input != nil {
		problem := statusLine{t.problem, true}.lines(width, noticeRows)
		field := t.input.view(width, rows-1-len(problem))
		return strings.Join(append([]string{title(text.AddPrompt, width), field}, problem...), "\n")
	}
	lists := t.lists()
	views := make([]string, len(lists))
	share := 1 + (rows-len(lists))/4
	for i, list := range lists {
		if i != t.focus {
			views[i] = list.view(width, share)
			rows -= lipgloss.Height(views[i])
		}
	}
	focused := lists[t.focus].view(width, rows)
	views[t.focus] = focused + strings.Repeat("\n", rows-lipgloss.Height(focused))
	return strings.Join(views, "\n")
}

// lines renders the message in at most rows lines. One that is too long loses
// its middle, because a path or a link is at its end.
func (s statusLine) lines(width, rows int) []string {
	rows = min(rows, noticeRows)
	if s.text == "" || rows < 1 {
		return nil
	}
	lines := strings.Split(wrapAtSpaces(s.text, width), "\n")
	if len(lines) > rows {
		end := ansi.TruncateLeft(s.text, ansi.StringWidth(s.text)-width+1, "…")
		lines = append(lines[:rows-1], ansi.Truncate(end, width, ""))
	}
	style := lipgloss.NewStyle()
	if s.failed {
		style = errorStyle
	}
	for i, line := range lines {
		lines[i] = style.Render(line)
	}
	return lines
}
