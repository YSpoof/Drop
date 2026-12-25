package tui

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/text"
)

// hostLinked runs test on the transfer screen of a host with code 4821 that is
// connected to ana.
func hostLinked(t *testing.T, test func(h *harness)) {
	t.Helper()
	hostWaiting(t, func(h *harness) {
		h.emit(connected)
		h.wantScreen(&transferScreen{})
		test(h)
	})
}

// guestLinked is hostLinked for a guest.
func guestLinked(t *testing.T, test func(h *harness)) {
	t.Helper()
	drive(t, Start{Code: "4821"}, nil, func(h *harness) {
		h.emit(ServerEvent{Connected: true}, connected)
		h.wantScreen(&transferScreen{})
		test(h)
	})
}

// row returns the line of the screen that holds part, or "".
func (h *harness) row(part string) string {
	for line := range strings.SplitSeq(h.text(), "\n") {
		if strings.Contains(line, part) {
			return line
		}
	}
	return ""
}

// wantCalls checks the calls on the newest session after the first one, which
// started it.
func (h *harness) wantCalls(want ...string) {
	h.t.Helper()
	if got := h.sessions.Last().Calls()[1:]; !slices.Equal(got, want) {
		h.t.Errorf("calls = %q, want %q", got, want)
	}
}

// section returns the rows below a heading, up to the next heading.
func (h *harness) section(heading string) string {
	var rows []string
	inside := false
	for line := range strings.SplitSeq(h.text(), "\n") {
		for _, list := range []string{text.ListOffers, text.ListDownloads, text.ListSent} {
			if strings.HasPrefix(line, list) {
				inside = list == heading
			}
		}
		if inside {
			rows = append(rows, line)
		}
	}
	return strings.Join(rows, "\n")
}

// sizes are the terminals of the specification.
var sizes = []tea.WindowSizeMsg{{Width: 30, Height: 10}, {Width: 40, Height: 12}, {Width: 80, Height: 24}, {Width: 200, Height: 60}}

// wantFits checks at every size that the screen fits and that its last rows are
// the key hints.
func (h *harness) wantFits() {
	h.t.Helper()
	for _, size := range sizes {
		h.send(size)
		fits(h.t, h.app.View().Content, size.Width, size.Height)
		if size.Width < minWidth {
			h.waitingShows(text.TerminalTooSmall)
			continue
		}
		want := ansi.Strip(wrapKeys(h.app.session.transfer.keys(), size.Width))
		if !strings.HasSuffix(h.text(), "\n"+want) {
			h.t.Errorf("%v: the screen does not end with the hints %q:\n%s", size, want, h.text())
		}
		if lines := strings.Count(h.text(), "\n") + 1; lines != size.Height {
			h.t.Errorf("%v: %d rows", size, lines)
		}
	}
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
}

// Requirement: Three lists.

func TestOfferBecomesDownloadOnScreen(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.emit(offer("1", "a.txt"))
		if !strings.Contains(h.section(text.ListOffers), "a.txt") {
			t.Errorf("no offer:\n%s", h.text())
		}
		h.press("d")
		h.wantCalls("pull 1")
		h.emit(state("1", ReceivedPulled))
		if strings.Contains(h.section(text.ListOffers), "a.txt") || !strings.Contains(h.section(text.ListDownloads), "a.txt") {
			t.Errorf("the offer did not move:\n%s", h.text())
		}
	})
}

func TestFocus(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.emit(offer("1", "a"), offer("2", "b"), offer("3", "c"),
			state("2", ReceivedPulled), state("3", ReceivedPulled), own("4", "added1", "d"))
		marked := func(want string) {
			t.Helper()
			if row := h.row(cursorMark); !strings.Contains(row, want) || strings.Count(h.text(), cursorMark) != 1 {
				t.Errorf("cursor on %q, want %q:\n%s", row, want, h.text())
			}
		}
		marked("[ ] a")
		h.press("tab")
		marked("b ")
		h.press("down")
		marked("c ")
		h.press("tab")
		marked("d ")
		h.press("tab")
		marked("[ ] a")
		h.press("shift+tab")
		marked("d ")
	})
}

// While the search is open, no key is taken by the screen.
func TestSearchTakesEveryKey(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.emit(offer("1", "a"))
		h.press("f", "q", "c", "e", "tab", "C")
		h.send(tea.PasteMsg{Content: "olado"})
		h.wantScreen(&transferScreen{})
		h.waitingShows(text.SearchPrompt("qceColado"), "esc cancelar")
		if len(h.copied) != 0 {
			t.Errorf("copied %q", h.copied)
		}
		h.press("esc")
		h.waitingHides("Buscar:")
		h.wantCalls()
	})
}

// Requirement: Header.

func TestSameNetwork(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.waitingHides(text.LabelLAN)
		same := connected
		same.LAN = true
		h.emit(same)
		header, _, _ := strings.Cut(h.text(), "\n")
		if want := "Conectado · LAN · Código: 4821 · Dispositivo: ana"; header != want {
			t.Errorf("header = %q, want %q", header, want)
		}
	})
}

func TestGuest(t *testing.T) {
	guestLinked(t, func(h *harness) {
		h.waitingHides("Código", "4821", text.CopyKeys)
		h.press("c", "C", "tab", "c", "C", "tab", "c", "C")
		if len(h.copied) != 0 || h.app.session.transfer.status.text != "" {
			t.Errorf("copied %q, status %q", h.copied, h.app.session.transfer.status.text)
		}
	})
}

func TestPeerNameWithDirectionOverride(t *testing.T) {
	hostLinked(t, func(h *harness) {
		peer := connected
		peer.PeerName = "an\u202ea\x1b[2J"
		h.emit(peer)
		h.waitingShows(text.PeerLabel("ana[2J"))
	})
}

// Requirement: Copy keys on the transfer screen.

func TestCopyDuringSession(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.press("tab", "c")
		h.waitingShows(text.CodeCopied)
		h.press("tab", "C")
		h.waitingShows(text.LinkCopied)
		if want := []string{"4821", waitingLink}; !slices.Equal(h.copied, want) {
			t.Errorf("clipboard = %q, want %q", h.copied, want)
		}
		h.copyErr = errors.New("sem display")
		h.press("tab", "c")
		h.waitingShows(text.CopyCodeFailed("sem display"))
		h.waitingHides(text.LinkCopied)
	})
}

// Requirement: Layout fits the terminal.

func TestManyOffers(t *testing.T) {
	hostLinked(t, func(h *harness) {
		batch := make([]Event, 0, 500)
		for i := range 500 {
			batch = append(batch, offer(strconv.Itoa(i), fmt.Sprintf("f%03d", i)))
		}
		h.emit(batch...)
		h.press(slices.Repeat([]string{"down"}, 60)...)
		for _, size := range sizes[1:] {
			h.send(size)
			h.waitingShows(text.LinkState(LinkConnected), text.ListOffers, text.ListDownloads, text.ListSent,
				"/ 500", "> [ ] f060", "r remover", "ctrl+c fechar")
		}
		h.wantFits()
	})
}

func TestFocusedListGetsMostRows(t *testing.T) {
	hostLinked(t, func(h *harness) {
		for i := range 50 {
			n := strconv.Itoa(i)
			h.emit(offer(n, "o"+n), offer("p"+n, "p"+n), state("p"+n, ReceivedPulled), own(n, "added"+n, "s"+n))
		}
		headings := []string{text.ListOffers, text.ListDownloads, text.ListSent}
		for focus, heading := range headings {
			for _, size := range sizes[1:] {
				h.send(size)
				// The last section also holds the hints, so it is not compared.
				most := strings.Count(h.section(heading), "\n")
				for _, other := range headings[:2] {
					if rows := strings.Count(h.section(other), "\n"); other != heading && rows >= most {
						t.Errorf("focus %d at %v: %q has %d rows, %q has %d", focus, size, heading, most, other, rows)
					}
				}
			}
			h.press("tab")
		}
	})
}

func TestSmallTerminal(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.emit(offer("1", "big.iso"), state("1", ReceivedPulled), state("1", ReceivedReceiving))
		h.send(tea.WindowSizeMsg{Width: 30, Height: 24})
		h.waitingShows(text.TerminalTooSmall)
		h.waitingHides("big.iso")
		h.emit(ProgressEvent{ID: "1", Bytes: 50, Size: 100})
		h.wantCalls()
		h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
		h.waitingHides(text.TerminalTooSmall)
		if row := h.row("big.iso"); !strings.Contains(row, "50%") {
			t.Errorf("row = %q, want 50%%", row)
		}
	})
}

func TestLongNamesFit(t *testing.T) {
	hostLinked(t, func(h *harness) {
		long := strings.Repeat("nome comprido 映画 ", 20)
		peer := connected
		peer.PeerName, peer.LAN = long, true
		h.emit(peer, offer("1", long), offer("2", long+"b"), state("2", ReceivedReceiving),
			own("3", "added1", long+"/a"), ownState("3", OwnSending),
			AddedProblemEvent{Path: "/home/ana/" + long + "/fim.txt", Reason: "watch"})
		for range listCount {
			h.wantFits()
			h.press("tab")
		}
		h.waitingShows("…")
	})
}

// A message that does not fit keeps its end, where the path is.
func TestLongStatus(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.send(tea.WindowSizeMsg{Width: 40, Height: 12})
		h.emit(AddedProblemEvent{Path: "/home/ana/" + strings.Repeat("pasta/", 20) + "fim", Reason: "watch"})
		h.waitingShows("A pasta será verificada", "pasta/fim")
	})
}

// Requirement: Key hints.

func TestHintsFollowFocus(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.waitingShows("espaço marcar", "c código", "C link", "e enviar", "q sair")
		h.waitingHides("x cancelar")
		h.press("tab")
		h.waitingShows("x cancelar")
		h.waitingHides("espaço marcar")
		h.press("tab")
		h.waitingShows("x/r retirar")
		h.waitingHides("x cancelar")
	})
}

// Requirement: Empty lists.

func TestEmptyLists(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.wantFits()
		h.waitingShows(text.EmptyOffers, text.EmptyDownloads, text.EmptySent)
		if !strings.Contains(h.section(text.ListSent), " e ") {
			t.Errorf("the list of sent items does not name the key:\n%s", h.text())
		}
		for _, empty := range []string{text.EmptyOffers, text.EmptyDownloads, text.EmptySent} {
			if ansi.StringWidth(empty) > minWidth {
				t.Errorf("%q is wider than %d columns", empty, minWidth)
			}
		}
	})
}

// A watched folder without files keeps its row, so that it can be removed.
func TestAddedFolderWithoutFiles(t *testing.T) {
	drive(t, Start{Host: true, Folders: []string{"photos"}}, nil, func(h *harness) {
		h.emit(connected)
		h.press("shift+tab")
		if row := h.row("photos/"); !strings.Contains(row, "0/0") {
			t.Fatalf("row = %q", row)
		}
		h.emit(own("1", "added1", "photos/a.jpg"), own("2", "added2", "z.txt"), ownState("1", OwnDelivered))
		if row := h.row("photos/"); !strings.Contains(row, "1/1") || strings.Count(h.text(), "photos/") != 1 {
			t.Errorf("row = %q:\n%s", row, h.text())
		}
		h.press("enter", "down", "x")
		h.emit(OwnItemRemovedEvent{ID: "1", AddedID: "added1"})
		h.press("enter") // Nothing to open.
		if row := h.row("photos/"); !strings.HasPrefix(row, cursorMark) || !strings.Contains(row, "0/0") {
			t.Errorf("row = %q:\n%s", row, h.text())
		}
		h.press("x")
		if h.row("photos/") != "" {
			t.Errorf("the removed folder is shown:\n%s", h.text())
		}
		if calls := h.sessions.Last().Calls(); !slices.Equal(calls[2:], []string{"remove 1", "remove added1"}) {
			t.Errorf("calls = %q", calls)
		}
	})
}

// Requirement: Add files and folders.

func TestAddFile(t *testing.T) {
	root := tree(t, "nota.txt")
	hostLinked(t, func(h *harness) {
		h.press("e")
		h.waitingShows(text.AddPrompt, "tab completar", "esc cancelar")
		h.waitingHides("espaço marcar")
		h.send(tea.PasteMsg{Content: "'" + root + "/nota.txt'"})
		h.press("enter")
		h.waitingHides(text.AddPrompt)
		h.wantCalls("addFile " + root + "/nota.txt")
		h.emit(own("1", "added1", "nota.txt"))
		if !strings.Contains(h.section(text.ListSent), "nota.txt") {
			t.Errorf("no sent item:\n%s", h.text())
		}
	})
}

// Letters and Tab belong to the field, which also works without a connection.
func TestAddFolderByCompletion(t *testing.T) {
	root := tree(t, "caixa/")
	hostLinked(t, func(h *harness) {
		h.emit(LinkStateEvent{State: LinkReconnecting})
		h.press("e")
		h.send(tea.PasteMsg{Content: root + "/"})
		h.press("c", "tab", "enter")
		h.wantCalls("addFolder " + root + "/caixa")
		if !strings.Contains(h.section(text.ListSent), "caixa/") {
			t.Errorf("no row for the folder:\n%s", h.text())
		}
	})
}

func TestPathNotFound(t *testing.T) {
	root := tree(t, "a.txt")
	hostLinked(t, func(h *harness) {
		h.press("e")
		h.press("enter")
		h.waitingShows(text.ErrNoPath)
		h.send(tea.PasteMsg{Content: root + "/nada"})
		h.waitingHides(text.ErrNoPath)
		h.press("enter")
		h.waitingShows(text.AddPrompt, root+"/nada", text.ErrNoPath)
		h.wantFits()
		h.press("backspace")
		h.waitingHides(text.ErrNoPath)
		h.press("esc")
		h.waitingHides(text.AddPrompt)
		h.wantCalls()
	})
}

func TestPathOfManyMatchesFits(t *testing.T) {
	root := tree(t, "a1", "a2", "a3", "a4", "a5", "a6", "a7")
	hostLinked(t, func(h *harness) {
		h.press("e")
		h.send(tea.PasteMsg{Content: root + "/a"})
		h.waitingShows("1–5 / 7")
		h.wantFits()
	})
}

// The answer for a path arrives after the field was closed or changed.
func TestLatePathCheck(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.press("e")
		screen := h.app.session.transfer
		late := pathCheckedMsg{input: screen.input, path: "/a"}
		h.press("x")
		h.send(late)
		h.waitingShows(text.AddPrompt)
		h.press("esc")
		h.send(late)
		h.press("e")
		h.send(late)
		h.wantCalls()
	})
}

func TestFolderCannotBeWatchedCompletely(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.emit(own("1", "added1", "photos/a.jpg"), AddedProblemEvent{AddedID: "added1", Path: "/home/ana/photos/trip", Reason: "watch"})
		h.waitingShows(text.AddedProblem("watch", "/home/ana/photos/trip"), "photos/")
	})
}

func TestFileCannotBeRead(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.emit(AddedProblemEvent{AddedID: "added1", Path: "/home/ana/photos/b\x1b[2J.jpg", Reason: "read"}, own("1", "added1", "photos/a.jpg"))
		h.waitingShows(text.AddedProblem("read", "/home/ana/photos/b[2J.jpg"), "0/1")
	})
}

// A problem with a command-line path comes before the first connection.
func TestProblemBeforeConnection(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		h.emit(AddedProblemEvent{Path: "a.txt", Reason: "read"})
		h.emit(connected)
		h.waitingShows(text.AddedProblem("read", "a.txt"))
	})
}

// Requirement: Reconnection as the user sees it.

func TestPeerDropsDuringDownload(t *testing.T) {
	guestLinked(t, func(h *harness) {
		h.emit(offer("1", "big.iso"), state("1", ReceivedPulled), state("1", ReceivedReceiving), ProgressEvent{ID: "1", Bytes: 40, Size: 100})
		h.emit(state("1", ReceivedInterrupted), LinkStateEvent{State: LinkReconnecting, PeerName: "ana"})
		h.wantScreen(&transferScreen{})
		h.waitingShows("Reconectando… · Dispositivo: ana", text.ConnectionLost)
		if row := h.row("big.iso"); !strings.Contains(row, "40%") || !strings.Contains(row, text.DownloadState(ReceivedInterrupted)) {
			t.Errorf("row = %q", row)
		}
		h.wantFits()

		back := connected
		back.Peer = "returned"
		h.emit(back, OfferReceivedEvent{ID: "1", Kind: KindFile, Name: "big.iso", Size: 100, Held: 40},
			state("1", ReceivedPulled), state("1", ReceivedReceiving), ProgressEvent{ID: "1", Bytes: 50, Size: 100})
		h.waitingShows("Conectado · Dispositivo: ana", text.ConnectionRestored)
		h.waitingHides(text.ConnectionLost)
		if row := h.row("big.iso"); !strings.Contains(row, "50%") || !strings.Contains(row, text.DownloadState(ReceivedReceiving)) {
			t.Errorf("row = %q", row)
		}
		h.wantCalls()
	})
}

func TestListsWorkWhileReconnecting(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.emit(offer("1", "a"), offer("2", "b"), LinkStateEvent{State: LinkReconnecting, PeerName: "ana"})
		h.press("down", "d", "c")
		h.wantCalls("pull 2")
		h.waitingShows(text.CodeCopied, "Reconectando…")
	})
}

func TestAnotherDeviceTakesThePlace(t *testing.T) {
	hostLinked(t, func(h *harness) {
		h.emit(offer("1", "da ana"), LinkStateEvent{State: LinkReconnecting, PeerName: "ana"})
		h.emit(LinkStateEvent{State: LinkConnected, DeviceID: "d2", PeerName: "bia", Peer: "new"},
			OfferRemovedEvent{ID: "1"}, offer("2", "da bia"))
		h.waitingShows(text.PeerLabel("bia"), text.PeerConnected("bia"), "[ ] da bia")
		h.waitingHides("da ana", text.PeerLabel("ana"))
	})
}

func TestHostWaitsAgain(t *testing.T) {
	for _, test := range []struct {
		event LinkStateEvent
		want  string
	}{
		{LinkStateEvent{State: LinkWaiting, Reason: "left", PeerName: "ana"}, text.WaitingReason("left")},
		{LinkStateEvent{State: LinkWaiting, Reason: "unreachable"}, text.WaitingReason("unreachable")},
		{LinkStateEvent{State: LinkWaiting, Reason: "updateNeeded", PeerVersion: 1}, text.UpdatePeer},
		{LinkStateEvent{State: LinkWaiting, Reason: "updateNeeded", PeerVersion: 3}, "/downloads/"},
	} {
		t.Run(test.want, func(t *testing.T) {
			hostLinked(t, func(h *harness) {
				h.emit(receivedText("t", "recado"), test.event)
				h.wantScreen(&transferScreen{})
				h.waitingShows(text.WaitingPeer, "Código: 4821", test.want, "recado")
				h.waitingHides("Dispositivo: ana")
				h.wantFits()
				h.emit(ServerEvent{})
				h.waitingShows(text.ServerLost)
				h.emit(ServerEvent{Connected: true}, CodeEvent{Code: "0937"}, connected)
				h.waitingShows("Conectado · Código: 0937", text.PeerConnected("ana"))
			})
		})
	}
}

// Requirements: Reconnection given up, Peer ends the session, Session taken over
// or without a code.

func TestSessionOver(t *testing.T) {
	for _, outcome := range []string{OutcomeEnded, OutcomeLost, OutcomeReplaced} {
		t.Run(outcome, func(t *testing.T) {
			hostLinked(t, func(h *harness) {
				h.emit(receivedText("t", "recado"), offer("1", "pronto.txt"), offer("2", "meio.iso"), offer("3", "resto"),
					state("1", ReceivedPulled), state("2", ReceivedPulled), state("2", ReceivedReceiving),
					ReceivedStateEvent{ID: "1", State: ReceivedDone, SavedAs: "pronto.txt"})
				h.emit(LinkStateEvent{State: LinkReconnecting, PeerName: "ana"})
				h.press("e")
				h.emit(failed("2", "sessionEnded"), SessionEndedEvent{Outcome: outcome})

				h.wantScreen(&transferScreen{})
				reason := text.SessionEnded(outcome)
				h.waitingShows("Sessão encerrada · Dispositivo: ana", reason, "pronto.txt", "recado", text.FailReason("sessionEnded"))
				h.waitingHides(text.ConnectionLost, text.AddPrompt, "4821", "e enviar", "x cancelar")
				h.wantFits()

				// Nothing that needs the session has an effect.
				h.press("d", "r", "e", "c", "C", "f", "space", "tab", "x")
				h.wantCalls()
				if len(h.copied) != 0 {
					t.Errorf("copied %q", h.copied)
				}

				for range 2 {
					h.press("down")
				}
				h.press("enter")
				h.waitingShows("pgup/pgdn página", reason)
				h.press("c")
				h.waitingShows(text.TextCopied, reason)
				h.wantFits()
				if !slices.Equal(h.copied, []string{"recado"}) {
					t.Errorf("copied %q", h.copied)
				}
				h.press("esc", "q")
				h.wantScreen(&menuScreen{})
				h.wantEnded(1)
			})
		})
	}
}

// A text that is being read stays open when the session ends.
func TestSessionEndsWhileReading(t *testing.T) {
	reading(t, "recado longo", func(h *harness) {
		h.emit(SessionEndedEvent{Outcome: OutcomeEnded})
		h.waitingShows("recado longo", "pgup/pgdn página", text.SessionEnded(OutcomeEnded))
	})
}

// Requirement: Command-line paths.

func TestSecondSessionWithAnotherPerson(t *testing.T) {
	drive(t, Start{Host: true, Files: []string{"a.txt"}, Folders: []string{"photos"}}, nil, func(h *harness) {
		h.emit(CodeEvent{Code: "4821"}, connected)
		h.waitingShows("photos/")
		h.press("q")
		h.do(startHost)
		h.emit(CodeEvent{Code: "0937"}, connected)
		h.wantCalls()
		h.waitingShows(text.EmptySent)
		h.waitingHides("photos/")
	})
}
