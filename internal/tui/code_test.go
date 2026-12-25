package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"drop/internal/text"
)

// atCodeEntry runs test on the code entry that was opened from the menu.
func atCodeEntry(t *testing.T, test func(h *harness, c func() *codeScreen)) {
	t.Helper()
	drive(t, Start{}, nil, func(h *harness) {
		h.do(toCode)
		test(h, func() *codeScreen {
			h.wantScreen(&codeScreen{})
			return h.app.screen.(*codeScreen)
		})
	})
}

func TestCodeEntryDigitsOnly(t *testing.T) {
	atCodeEntry(t, func(h *harness, c func() *codeScreen) {
		h.wantWithinSizes(text.CodePrompt, "> ____", text.CodeEntryKeys)
		h.press("backspace", "a", "4", "q", "space", "8", "-", "2", "1", "9")
		if got := c().code; got != "4821" {
			t.Errorf("code = %q, want 4821", got)
		}
		h.press("backspace")
		h.wantShown("> 482_")
		h.press("esc")
		h.wantScreen(&menuScreen{})
		if len(h.sessions.All) != 0 {
			t.Error("a session was started")
		}
	})
}

func TestCodeEntryIncompleteCode(t *testing.T) {
	atCodeEntry(t, func(h *harness, c func() *codeScreen) {
		h.press("1", "2", "enter")
		h.wantWithinSizes(text.ErrCodeDigits, "> 12__", text.CodeEntryKeys)
		if len(h.sessions.All) != 0 {
			t.Error("the CLI connected")
		}
		h.press("3")
		if got := c().reason; got != "" {
			t.Errorf("reason after typing = %q, want none", got)
		}
	})
}

func TestCodeEntryJoin(t *testing.T) {
	atCodeEntry(t, func(h *harness, c func() *codeScreen) {
		h.press("0", "0", "4", "2", "enter")
		h.press("backspace", "enter")
		h.send(tea.PasteMsg{Content: "9999"})
		if got := c(); got.code != "0042" || !got.joining {
			t.Errorf("code entry = %+v, want it to still join 0042", got)
		}
		if calls := h.sessions.Last().Calls(); len(h.sessions.All) != 1 || calls[0] != "join 0042" {
			t.Errorf("%d sessions, calls %q, want one that joins 0042", len(h.sessions.All), calls)
		}
	})
}

func TestJoiningStates(t *testing.T) {
	atCodeEntry(t, func(h *harness, c func() *codeScreen) {
		h.press("4", "8", "2", "1", "enter")
		shows := func(sentences ...string) {
			t.Helper()
			h.wantScreen(&codeScreen{})
			h.wantWithinSizes(append(sentences, text.MenuJoin, text.CodeLabel("4821"), text.CodeJoiningKeys)...)
		}
		shows(text.ConnectingServer)
		h.emit(ServerEvent{Connected: true})
		shows(text.JoiningSession)
		h.emit(ServerEvent{})
		shows(text.ServerLost)
		h.emit(ServerEvent{Connected: true})
		shows(text.JoiningSession)
		h.emit(LinkStateEvent{State: LinkConnecting})
		shows(text.LinkState(LinkConnecting))
		h.emit(LinkStateEvent{State: LinkConnecting, PeerName: "an\x1ba"})
		shows(text.LinkState(LinkConnecting), text.PeerLabel("ana"))
		h.emit(LinkStateEvent{State: LinkReconnecting})
		shows(text.LinkState(LinkReconnecting))
		// A state and a reason the screen does not know.
		h.emit(LinkStateEvent{State: "away", Reason: "gone"})
		shows(text.LinkState("away"), text.WaitingReason("gone"))
		h.emit(connected)
		h.wantScreen(&transferScreen{})
	})
}

func TestJoiningCancelled(t *testing.T) {
	atCodeEntry(t, func(h *harness, c func() *codeScreen) {
		h.press("4", "8", "2", "1", "enter")
		h.press("ctrl+c")
		h.wantConfirm(text.ConfirmExitTitle)
		h.press("esc")
		if !c().joining {
			t.Fatal("closing the confirmation cancelled the join")
		}
		h.press("esc")
		if got := c(); got.code != "4821" || got.joining || got.reason != "" {
			t.Errorf("code entry = %+v, want it to hold 4821 without a reason", got)
		}
		h.wantShown("> 4821", text.CodeEntryKeys)
		h.wantEnded(1)
		h.press("esc")
		h.wantScreen(&menuScreen{})
		h.wantEnded(1)
	})
}

func TestCodeEntryPastedCode(t *testing.T) {
	for _, test := range []struct{ name, pasted, want string }{
		{"code with spaces and a line break", " 4821 \n", "4821"},
		{"share link", "https://drop.lzart.com.br/?c=4821\n", "4821"},
		{"local share link", "http://127.0.0.1:4321/?c=0042", "0042"},
		{"link without a scheme", "drop.lzart.com.br/?c=4821", "4821"},
		{"too long", "48213", "12"},
		{"too short", "3", "12"},
		{"not a code", "48a1", "12"},
		{"link with a bad code", "https://drop.lzart.com.br/?c=48", "12"},
		{"link without a code", "http://127.0.0.1:4321/", "12"},
	} {
		t.Run(test.name, func(t *testing.T) {
			atCodeEntry(t, func(h *harness, c func() *codeScreen) {
				h.press("1", "2")
				h.send(tea.PasteMsg{Content: test.pasted})
				if got := c().code; got != test.want {
					t.Errorf("code = %q, want %q", got, test.want)
				}
				if len(h.sessions.All) != 0 {
					t.Error("a paste connected")
				}
			})
		})
	}
}

// failJoin joins 4821 from the code entry and lets the join fail.
func failJoin(h *harness, reason string, retryAfter int) {
	h.t.Helper()
	h.press("4", "8", "2", "1", "enter")
	h.emit(SessionEndedEvent{Outcome: OutcomeJoinFailed, Reason: reason, RetryAfter: retryAfter})
}

func TestFailedJoinWrongCodeInTheInteractiveMode(t *testing.T) {
	atCodeEntry(t, func(h *harness, c func() *codeScreen) {
		h.press("4", "8", "2", "1", "enter")
		h.emit(ServerEvent{Connected: true})
		h.emit(SessionEndedEvent{Outcome: OutcomeJoinFailed, Reason: "invalid"})
		h.wantWithinSizes(text.JoinFailed("invalid", 0), "> 4821", text.CodeEntryKeys)
		h.press("backspace", "2", "enter")
		if calls := h.sessions.Last().Calls(); calls[0] != "join 4822" || !c().joining {
			t.Errorf("calls = %q, want a join of the edited code", calls)
		}
	})
}

func TestFailedJoinHostAwayOrBusy(t *testing.T) {
	seen := map[string]bool{}
	for _, reason := range []string{"invalid", "away", "busy", "rateLimited"} {
		atCodeEntry(t, func(h *harness, c func() *codeScreen) {
			failJoin(h, reason, 0)
			h.wantWithinSizes(text.JoinFailed(reason, 0), "> 4821", text.CodeEntryKeys)
			seen[c().reason] = true
		})
	}
	if len(seen) != 4 {
		t.Errorf("reasons = %v, want a different text for each", seen)
	}
}

func TestFailedJoinTooManyAttempts(t *testing.T) {
	atCodeEntry(t, func(h *harness, _ func() *codeScreen) {
		failJoin(h, "rateLimited", 60)
		h.wantWithinSizes("Aguarde 60 segundos.", "> 4821", text.CodeEntryKeys)
	})
}
