package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"drop/internal/clipboard"
	"drop/internal/config"
	"drop/internal/text"
)

// reminderDue makes the reminder due before the start.
func reminderDue(t *testing.T) func(*Deps) {
	return func(d *Deps) {
		if err := d.Config.Update(func(c *config.Config) { c.CLI.VisitCount = 30 }); err != nil {
			t.Fatal(err)
		}
	}
}

// wantDue checks whether the reminder is still due.
func (h *harness) wantDue(due bool) {
	h.t.Helper()
	if got := h.app.services.config.Config().CLI.ReminderDue(); got != due {
		h.t.Errorf("reminder due = %v, want %v", got, due)
	}
}

func TestReminderContent(t *testing.T) {
	drive(t, Start{}, reminderDue(t), func(h *harness) {
		h.wantScreen(&donationScreen{})
		h.wantWithinSizes(text.DonationTitle, text.DonationBody, text.PixKeyLabel, text.PixKey,
			"> "+text.CopyPixKey, text.Close, text.DonationKeys)
		h.press("q", "esc")
		h.wantScreen(&donationScreen{})
		h.wantDue(true)
		if h.quits != 0 {
			t.Error("the program ended")
		}
	})
}

func TestReminderClose(t *testing.T) {
	drive(t, Start{}, reminderDue(t), func(h *harness) {
		h.press("right", "left", "right")
		h.wantShown("> " + text.Close)
		h.press("enter")
		h.wantScreen(&menuScreen{})
		h.wantDue(false)
		if got := h.app.services.config.Config().CLI.DonationReminderAnchor; got != 30 {
			t.Errorf("anchor = %d, want the count of starts", got)
		}
	})
}

func TestReminderProgramEndsWhileItIsOpen(t *testing.T) {
	drive(t, Start{}, reminderDue(t), func(h *harness) {
		h.press("ctrl+c")
		if h.quits != 1 || h.app.err != nil {
			t.Errorf("quits = %d, error = %v, want one quit and no error", h.quits, h.app.err)
		}
		h.wantDue(true)
	})
}

func TestReminderStartedWithARoleFlag(t *testing.T) {
	drive(t, Start{Host: true}, reminderDue(t), func(h *harness) {
		h.wantScreen(&waitingScreen{})
		h.emit(connected)
		h.wantScreen(&transferScreen{})
		h.press("q")
		h.wantScreen(&donationScreen{})
		h.wantDue(true)
	})
}

func TestReminderCopyWorks(t *testing.T) {
	drive(t, Start{}, reminderDue(t), func(h *harness) {
		h.press("enter")
		if !slices.Equal(h.copied, []string{text.PixKey}) {
			t.Errorf("clipboard = %q, want the PIX key", h.copied)
		}
		h.wantWithinSizes(text.PixKeyCopied, "> "+text.CopyPixKey, text.Close)
		h.wantScreen(&donationScreen{})
		h.wantDue(true)
	})
}

func TestReminderCopyFails(t *testing.T) {
	for name, test := range map[string]struct {
		err  error
		want string
	}{
		"no tool":        {clipboard.ErrNoTool, text.NoClipboard},
		"the tool fails": {errors.New("a\x1b[2J\u202eb"), text.CopyPixFailed("a[2Jb")},
	} {
		t.Run(name, func(t *testing.T) {
			drive(t, Start{}, reminderDue(t), func(h *harness) {
				h.press("enter")
				h.copyErr = test.err
				h.press("enter")
				h.wantWithinSizes(test.want, "> "+text.CopyPixKey, text.Close)
				if strings.Contains(h.text(), text.PixKeyCopied) {
					t.Errorf("screen = %q, want no confirmation", h.text())
				}
				h.wantScreen(&donationScreen{})
				h.wantDue(true)
			})
		})
	}
}
