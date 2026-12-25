package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/clipboard"
	"drop/internal/text"
)

const (
	waitingLink     = "https://drop.lzart.com.br/?c=4821"
	waitingDownload = "https://drop.lzart.com.br/downloads/Drop-cli-"
)

// hostWaiting runs test on the waiting screen of a host that got code 4821.
func hostWaiting(t *testing.T, test func(h *harness)) {
	t.Helper()
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.emit(ServerEvent{Connected: true}, CodeEvent{Code: "4821"})
		test(h)
	})
}

// waitingShows checks that the screen holds each part, also one that wraps.
func (h *harness) waitingShows(parts ...string) {
	h.t.Helper()
	screen := strings.Join(strings.Fields(h.text()), " ")
	for _, part := range parts {
		if !strings.Contains(screen, part) {
			h.t.Errorf("screen = %q, want it to show %q", screen, part)
		}
	}
}

// waitingHides checks that the screen holds none of the parts.
func (h *harness) waitingHides(parts ...string) {
	h.t.Helper()
	for _, part := range parts {
		if strings.Contains(h.text(), part) {
			h.t.Errorf("screen = %q, want it without %q", h.text(), part)
		}
	}
}

// menuNotice checks that the menu is shown with a notice that holds part.
func (h *harness) menuNotice(part string) {
	h.t.Helper()
	h.wantScreen(&menuScreen{})
	if notice := h.app.screen.(*menuScreen).notice; !strings.Contains(notice, part) {
		h.t.Errorf("notice = %q, want it to contain %q", notice, part)
	}
}

// Requirement: Waiting screen.

func TestCopyTheLink(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		h.waitingShows(text.CodeLabel("4821"), text.LinkLabel(waitingLink), text.WaitingPeer, "c copiar código")
		h.press("C")
		h.waitingShows(text.LinkCopied)
		h.press("c")
		h.waitingShows(text.CodeCopied)
		h.waitingHides(text.LinkCopied)
		if want := []string{waitingLink, "4821"}; !slices.Equal(h.copied, want) {
			t.Errorf("clipboard = %q, want %q", h.copied, want)
		}
	})
}

func TestCopyFails(t *testing.T) {
	for _, test := range []struct {
		name string
		key  string
		err  error
		want string
	}{
		{"no tool", "c", clipboard.ErrNoTool, text.NoClipboard},
		{"code", "c", errors.New("boom"), text.CopyCodeFailed("boom")},
		{"link", "C", errors.New("boom"), text.CopyLinkFailed("boom")},
	} {
		t.Run(test.name, func(t *testing.T) {
			hostWaiting(t, func(h *harness) {
				h.copyErr = test.err
				h.press(test.key)
				h.waitingShows(test.want)
				h.wantScreen(&waitingScreen{})
			})
		})
	}
}

func TestNoCodeYet(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.waitingShows(text.RequestingCode)
		h.press("c", "C")
		if len(h.copied) != 0 {
			t.Errorf("clipboard = %q, want nothing", h.copied)
		}
		h.waitingHides("Link:", text.CodeCopied, text.LinkCopied, "█")
	})
}

func TestCodeGivenUp(t *testing.T) {
	for _, key := range []string{"esc", "q"} {
		t.Run(key, func(t *testing.T) {
			hostWaiting(t, func(h *harness) {
				h.press(key)
				h.wantScreen(&menuScreen{})
				h.wantEnded(1) // end gives the code up
			})
		})
	}
}

func TestCodeReplaced(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		h.press("c")
		h.emit(CodeEvent{Code: "4821"})
		h.waitingShows(text.CodeCopied)
		h.emit(ServerEvent{}, ServerEvent{Connected: true}, CodeEvent{Code: "0937"})
		h.waitingShows(text.CodeLabel("0937"), "https://drop.lzart.com.br/?c=0937", text.WaitingPeer)
		h.waitingHides("4821", text.CodeCopied, text.ServerLost)
		h.press("C")
		if got := h.copied[len(h.copied)-1]; got != "https://drop.lzart.com.br/?c=0937" {
			t.Errorf("copied %q, want the new link", got)
		}
	})
}

func TestLargeCode(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		want := []string{
			"██  ██  ██████  ██████    ██",
			"██  ██  ██  ██      ██  ████",
			"██████  ██████  ██████    ██",
			"    ██  ██  ██  ██        ██",
			"    ██  ██████  ██████  ██████",
		}
		var got []string
		for line := range strings.SplitSeq(h.text(), "\n") {
			if strings.Contains(line, "█") {
				got = append(got, strings.TrimRight(line, " "))
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("large code:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	})
}

func TestConnectingToPeer(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		h.emit(LinkStateEvent{State: LinkConnecting, PeerName: "an\x1b[2J\u202ea"})
		h.waitingShows(text.LinkState(LinkConnecting), text.PeerLabel("an[2Ja"), text.CodeLabel("4821"))
		h.waitingHides(text.WaitingPeer, "\x1b", "\u202e")
		h.emit(connected)
		h.wantScreen(&transferScreen{})
	})
}

// Requirement: Failed first connection. The scenarios of quick mode are tested
// here as the interactive mode shows them.

func TestFailedFirstConnection(t *testing.T) {
	t.Run("Host in quick mode", func(t *testing.T) {
		hostWaiting(t, func(h *harness) {
			for _, reason := range []string{"unreachable", "left"} {
				h.emit(LinkStateEvent{State: LinkConnecting, PeerName: "ana"})
				h.emit(LinkStateEvent{State: LinkWaiting, Reason: reason})
				h.wantScreen(&waitingScreen{})
				h.waitingShows(text.WaitingReason(reason), text.WaitingPeer, text.CodeLabel("4821"))
				h.waitingHides("ana")
			}
			h.emit(LinkStateEvent{State: LinkConnecting, PeerName: "bia"})
			h.waitingHides(text.WaitingReason("left"))
		})
	})
	for _, name := range []string{"Guest in quick mode", "Host taken by another device"} {
		t.Run(name, func(t *testing.T) {
			drive(t, Start{Code: "4821"}, nil, func(h *harness) {
				h.emit(LinkStateEvent{State: LinkConnecting, PeerName: "ana"}, SessionEndedEvent{Outcome: OutcomeUnreachable})
				h.wantScreen(&codeScreen{})
				c := h.app.screen.(*codeScreen)
				if c.code != "4821" || c.reason != text.SessionEnded(OutcomeUnreachable) {
					t.Errorf("code entry = %+v, want the reason and the code", c)
				}
			})
		})
	}
}

// Requirement: Server not reachable.

func TestNoNetworkAtTheStart(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.emit(SessionEndedEvent{Outcome: OutcomeServerUnreachable})
		h.menuNotice(text.SessionEnded(OutcomeServerUnreachable))
		h.wantEnded(1)
	})
}

func TestServerRestartsWhileTheHostWaits(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		h.emit(ServerEvent{})
		h.wantScreen(&waitingScreen{})
		h.waitingShows(text.ServerLost, text.CodeLabel("4821"))
		h.waitingHides(text.WaitingPeer)
		h.emit(ServerEvent{Connected: true}, CodeEvent{Code: "0937"})
		h.waitingShows(text.CodeLabel("0937"), text.WaitingPeer)
		h.waitingHides(text.ServerLost)
	})
}

// Requirement: Unsupported client.

func TestOldClientInInteractiveMode(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.emit(SessionEndedEvent{Outcome: OutcomeServerUnsupported})
		if h.quits != 1 || h.app.err == nil || !strings.Contains(h.app.err.Error(), waitingDownload) {
			t.Errorf("quits = %d, error = %v, want the program to end with the download link", h.quits, h.app.err)
		}
	})
}

// Requirement: Peer with another version.

func TestGuestIsOlder(t *testing.T) {
	drive(t, Start{Code: "4821"}, nil, func(h *harness) {
		h.emit(SessionEndedEvent{Outcome: OutcomeUpdateNeeded, PeerVersion: 3})
		h.menuNotice(text.UpdateThis(waitingDownload))
	})
}

func TestHostMeetsAnOlderGuest(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		h.emit(LinkStateEvent{State: LinkWaiting, Reason: "updateNeeded", PeerVersion: 1})
		h.wantScreen(&waitingScreen{})
		h.waitingShows(text.UpdatePeer, text.CodeLabel("4821"), text.WaitingPeer)
		h.waitingHides(waitingDownload)
	})
}

func TestHostIsOlder(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		h.emit(LinkStateEvent{State: LinkWaiting, Reason: "updateNeeded", PeerVersion: 3})
		h.wantScreen(&waitingScreen{})
		h.waitingShows(text.UpdateThis(waitingDownload), text.CodeLabel("4821"))
	})
}

// Requirement: Session taken over or without a code.

func TestAnotherCopyTookOver(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		h.emit(SessionEndedEvent{Outcome: OutcomeReplaced})
		h.menuNotice(text.SessionEnded(OutcomeReplaced))
		h.wantEnded(1) // and no session is started again
	})
}

func TestTakenOverAfterAConnection(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		h.emit(connected, SessionEndedEvent{Outcome: OutcomeReplaced})
		h.wantScreen(&transferScreen{})
		h.press("q")
		h.wantScreen(&menuScreen{})
		h.wantEnded(1)
	})
}

func TestTakenOverBeforeAConnection(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		h.emit(LinkStateEvent{State: LinkConnecting, PeerName: "ana"}, SessionEndedEvent{Outcome: OutcomeReplaced})
		h.menuNotice(text.SessionEnded(OutcomeReplaced))
	})
}

func TestNoFreeCode(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.emit(SessionEndedEvent{Outcome: OutcomeNoCode})
		h.menuNotice(text.SessionEnded(OutcomeNoCode))
	})
}

// Requirement: Update notice.

func TestWaitingShowsUpdateNotice(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		h.waitingHides(waitingDownload)
		h.emit(ServerEvent{Connected: true, ClientVersion: 1_000_000})
		h.waitingShows(h.app.services.updateNotice, waitingDownload)
	})
}

func TestWaitingViewFits(t *testing.T) {
	hostWaiting(t, func(h *harness) {
		check := func(state string) {
			for _, size := range []tea.WindowSizeMsg{{Width: 1, Height: 1}, {Width: 30, Height: 10}, {Width: 80, Height: 24}} {
				h.send(size)
				lines := strings.Split(h.text(), "\n")
				if len(lines) > size.Height {
					t.Errorf("%s: %d lines at %v", state, len(lines), size)
				}
				for _, line := range lines {
					if ansi.StringWidth(line) > size.Width {
						t.Errorf("%s: line %q is wider than %v", state, line, size)
					}
				}
				if size.Width == 30 {
					// The code, the link and the state stay on a small screen.
					h.waitingShows(text.CodeLabel("4821"))
					if joined := strings.ReplaceAll(h.text(), "\n", ""); !strings.Contains(joined, "?c=4821") {
						t.Errorf("%s: the link is missing at %v: %q", state, size, h.text())
					}
				}
			}
		}
		check("waiting")
		h.press("c")
		check("copied")
		h.emit(ServerEvent{Connected: true, ClientVersion: 1_000_000},
			LinkStateEvent{State: LinkWaiting, Reason: "updateNeeded", PeerVersion: 3})
		check("everything")
	})
}
