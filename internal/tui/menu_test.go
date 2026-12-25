package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/text"
)

// wantShown checks that each sentence is on the screen, however it was wrapped.
func (h *harness) wantShown(sentences ...string) {
	h.t.Helper()
	// Without spaces, a sentence matches also when a long word of it was split.
	squeeze := func(s string) string { return strings.Join(strings.Fields(s), "") }
	for _, sentence := range sentences {
		if !strings.Contains(squeeze(h.text()), squeeze(sentence)) {
			h.t.Errorf("screen = %q, want %q", h.text(), sentence)
		}
	}
}

// wantWithinSizes shows the screen at the small and at the usual size, checks
// that it never exceeds the size, and that each sentence is on it.
func (h *harness) wantWithinSizes(sentences ...string) {
	h.t.Helper()
	for _, size := range []tea.WindowSizeMsg{{Width: 30, Height: 10}, {Width: 80, Height: 24}} {
		h.send(size)
		lines := strings.Split(h.text(), "\n")
		if len(lines) > size.Height {
			h.t.Errorf("%d lines at %v: %q", len(lines), size, h.text())
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > size.Width {
				h.t.Errorf("line %q is wider than %v", line, size)
			}
		}
		h.wantShown(sentences...)
	}
	for _, size := range []tea.WindowSizeMsg{{Width: 1, Height: 1}, {Width: 3, Height: 4}} {
		h.send(size)
		if lines := strings.Split(h.text(), "\n"); len(lines) > size.Height {
			h.t.Errorf("%d lines at %v", len(lines), size)
		}
	}
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
}

func TestMenu(t *testing.T) {
	drive(t, Start{}, nil, func(h *harness) {
		h.wantShown(text.MenuPrompt, "> "+text.MenuHost, text.MenuJoin, text.MenuSettings, text.MenuKeys)
		if strings.Contains(h.text(), text.PendingItems(0)) {
			t.Errorf("screen = %q, want no pending items", h.text())
		}
		h.wantWithinSizes(text.MenuHost, text.MenuJoin, text.MenuSettings, text.MenuKeys)
		h.press("up", "enter")
		h.wantScreen(&waitingScreen{})
	})
	drive(t, Start{}, nil, func(h *harness) {
		h.press("down", "j", "k")
		h.wantShown("> " + text.MenuJoin)
		h.press("enter")
		h.wantScreen(&codeScreen{})
	})
}

func TestMenuStartWithPathsOnly(t *testing.T) {
	drive(t, Start{Files: []string{"a.txt", "b.txt"}}, nil, func(h *harness) {
		h.wantScreen(&menuScreen{})
		h.wantWithinSizes(text.PendingItems(2), text.MenuKeys)
		if len(h.sessions.All) != 0 {
			t.Error("a session was started")
		}
	})
}

func TestMenuSettingsAndBack(t *testing.T) {
	drive(t, Start{}, nil, func(h *harness) {
		h.press("down", "down", "down", "enter")
		h.wantScreen(&settingsScreen{})
		h.press("esc")
		h.wantScreen(&menuScreen{})
	})
}

func TestMenuExit(t *testing.T) {
	for _, key := range []string{"q", "ctrl+c"} {
		t.Run(key, func(t *testing.T) {
			drive(t, Start{}, nil, func(h *harness) {
				h.press(key)
				if h.quits != 1 || h.app.err != nil {
					t.Errorf("quits = %d, error = %v, want one quit and no error", h.quits, h.app.err)
				}
			})
		})
	}
}

func TestMenuUpdateNotice(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.emit(ServerEvent{Connected: true, ClientVersion: 1_000_000})
		h.do(toMenu)
		notice := text.UpdateAvailable(h.app.services.downloadLink)
		h.wantShown(notice)
		h.wantWithinSizes(text.MenuHost, text.MenuSettings, text.MenuKeys)
		h.wantShown(notice)
	})
}

func TestMenuNoticeIsCleaned(t *testing.T) {
	drive(t, Start{}, nil, func(h *harness) {
		h.do(func(a *app) tea.Cmd { return a.openMenu("a\x1b[2J\u202ea\nb") })
		if got := h.app.View().Content; strings.Contains(got, "\x1b[2J") || strings.ContainsRune(got, '\u202e') {
			t.Errorf("view = %q, want the notice cleaned", got)
		}
		h.wantShown("a[2Jab")
	})
}
