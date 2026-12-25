package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/text"
)

// downloading starts a session with a peer and one running download.
func downloading(h *harness) {
	h.t.Helper()
	h.emit(connected, OfferReceivedEvent{ID: "1", Kind: KindFile, Name: "a.iso", Size: 100},
		ReceivedStateEvent{ID: "1", State: ReceivedReceiving})
}

// wantConfirm checks whether the confirmation covers the screen with a text.
func (h *harness) wantConfirm(title string) {
	h.t.Helper()
	switch {
	case title == "" && h.app.confirm != "":
		h.t.Fatalf("confirmation %q is open", h.app.confirm)
	case title != "" && !strings.Contains(h.text(), title):
		h.t.Fatalf("screen = %q, want the confirmation %q", h.text(), title)
	}
}

func TestLeaveDuringTransfer(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		downloading(h)
		before := h.text()
		h.press("q")
		h.wantConfirm(text.ConfirmLeaveTitle)
		h.wantConfirm(text.ConfirmStops(1))

		// The session runs on, and the number follows it.
		h.emit(OwnStateEvent{ID: "1", State: OwnQueued})
		h.wantConfirm(text.ConfirmStops(2))
		h.emit(OwnStateEvent{ID: "1", State: OwnOffered})

		h.press("x", "enter", "d", "Q", "space")
		h.wantConfirm(text.ConfirmStops(1))
		h.press("esc")
		h.wantConfirm("")
		h.wantScreen(&transferScreen{})
		if after := h.text(); after != before {
			t.Errorf("screen after esc = %q, want %q", after, before)
		}

		h.press("q", "q")
		h.wantScreen(&menuScreen{})
		h.wantConfirm("")
		h.wantEnded(1)
		if h.quits != 0 {
			t.Error("the program ended")
		}
	})
}

func TestLeaveWithNothingRunning(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.emit(connected)
		h.press("q")
		h.wantScreen(&menuScreen{})
		h.wantEnded(1)
	})
}

func TestExit(t *testing.T) {
	for _, test := range []struct {
		name  string
		start Start
		setup func(*harness)
		// other is a key that does not confirm.
		other string
	}{
		{"transfer screen", Start{Host: true}, downloading, "q"},
		{"waiting", Start{Host: true}, func(*harness) {}, "q"},
		{"joining", Start{Code: "4821"}, func(*harness) {}, "q"},
		{"ended session", Start{Code: "4821"}, func(h *harness) {
			h.emit(connected, SessionEndedEvent{Outcome: OutcomeEnded})
		}, "enter"},
	} {
		t.Run(test.name, func(t *testing.T) {
			drive(t, test.start, nil, func(h *harness) {
				test.setup(h)
				h.press("ctrl+c")
				h.wantConfirm(text.ConfirmExitTitle)
				h.press(test.other)
				h.wantConfirm(text.ConfirmExitTitle)
				if h.quits != 0 {
					t.Fatal("the program ended without a confirmation")
				}
				h.press("ctrl+c")
				if h.quits != 1 || h.app.err != nil {
					t.Errorf("quits = %d, error = %v, want one quit and no error", h.quits, h.app.err)
				}
				h.app.close()
				h.wantEnded(1)
			})
		})
	}
}

func TestExitFromLeaveConfirmation(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		downloading(h)
		h.press("q", "ctrl+c")
		if h.quits != 1 {
			t.Errorf("quits = %d, want ctrl+c to confirm the end of the program", h.quits)
		}
	})
}

func TestExitWithoutSession(t *testing.T) {
	for name, screen := range map[string]transition{"menu": toMenu, "settings": toSettings, "code": toCode} {
		t.Run(name, func(t *testing.T) {
			drive(t, Start{}, nil, func(h *harness) {
				h.do(screen)
				h.press("ctrl+c")
				if h.quits != 1 {
					t.Errorf("quits = %d, want the program to end without a question", h.quits)
				}
			})
		})
	}
}

func TestSessionEndsBehindConfirmation(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.press("ctrl+c")
		h.emit(SessionEndedEvent{Outcome: OutcomeNoCode})
		h.wantScreen(&menuScreen{})
		h.wantConfirm("")
	})
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.press("ctrl+c")
		h.emit(connected)
		h.wantConfirm(text.ConfirmExitTitle)
		h.press("esc")
		h.wantScreen(&transferScreen{})
	})
}

func TestActiveTransfers(t *testing.T) {
	for _, test := range []struct {
		name   string
		events []Event
		want   int
	}{
		{"offers do not count", []Event{
			OfferReceivedEvent{ID: "1"}, OwnItemEvent{ID: "1"}, OwnStateEvent{ID: "1", State: OwnOffered},
		}, 0},
		{"both directions with one ID", []Event{
			ReceivedStateEvent{ID: "1", State: ReceivedPulled}, OwnStateEvent{ID: "1", State: OwnSending},
		}, 2},
		{"sent and not confirmed", []Event{OwnStateEvent{ID: "1", State: OwnSent}}, 1},
		{"interrupted", []Event{ReceivedStateEvent{ID: "1", State: ReceivedInterrupted}}, 1},
		{"interrupted and offered again", []Event{
			ReceivedStateEvent{ID: "1", State: ReceivedInterrupted},
			OfferReceivedEvent{ID: "2", Replaces: "1"},
			ReceivedStateEvent{ID: "2", State: ReceivedPulled},
		}, 1},
		{"finished, failed, declined", []Event{
			ReceivedStateEvent{ID: "1", State: ReceivedReceiving}, ReceivedStateEvent{ID: "1", State: ReceivedDone},
			ReceivedStateEvent{ID: "2", State: ReceivedReceiving}, ReceivedStateEvent{ID: "2", State: ReceivedFailed},
			OwnStateEvent{ID: "1", State: OwnQueued}, OwnStateEvent{ID: "1", State: OwnDeclined},
		}, 0},
		{"withdrawn", []Event{
			ReceivedStateEvent{ID: "1", State: ReceivedReceiving}, OfferRemovedEvent{ID: "1"},
			OwnStateEvent{ID: "1", State: OwnSending}, OwnItemRemovedEvent{ID: "1"},
		}, 0},
		{"session over", []Event{
			ReceivedStateEvent{ID: "1", State: ReceivedInterrupted}, SessionEndedEvent{Outcome: OutcomeLost},
		}, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			drive(t, Start{Host: true}, nil, func(h *harness) {
				h.emit(connected)
				h.emit(test.events...)
				if got := len(h.app.session.active); got != test.want {
					t.Errorf("%d active transfers, want %d", got, test.want)
				}
			})
		})
	}
}

func TestConfirmationFits(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		downloading(h)
		h.press("ctrl+c")
		for _, size := range []tea.WindowSizeMsg{{Width: 30, Height: 10}, {Width: 40, Height: 12}, {Width: 80, Height: 24}, {Width: 200, Height: 60}} {
			h.send(size)
			lines := strings.Split(h.text(), "\n")
			if len(lines) > size.Height {
				t.Errorf("%d lines at %v", len(lines), size)
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > size.Width {
					t.Errorf("line %q is wider than %v", line, size)
				}
			}
			if joined := strings.Join(strings.Fields(h.text()), " "); !strings.Contains(joined, text.ConfirmKeys(keyExit)) {
				t.Errorf("the keys are not complete at %v: %q", size, joined)
			}
		}
		for _, size := range []tea.WindowSizeMsg{{Width: 1, Height: 1}, {Width: 5, Height: 3}} {
			h.send(size) // must not panic
		}
	})
}

func TestEndIsLimited(t *testing.T) {
	drive(t, Start{Host: true}, nil, func(h *harness) {
		h.sessions.Last().EndHangs = true
		h.press("q")
		h.wantScreen(&menuScreen{}) // shown although the session has not ended
		start := time.Now()
		h.app.close()
		if waited := time.Since(start); waited != endLimit {
			t.Errorf("close waited %v, want %v", waited, endLimit)
		}
		h.wantEnded(1)
	})
}
