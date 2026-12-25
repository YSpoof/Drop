package desktop

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"drop/internal/text"
)

var errNoMessageBox = errors.New("no message box")

// TestMain keeps every test of the package from showing a real message box.
func TestMain(m *testing.M) {
	showMessage = func(context.Context, string) error { return errNoMessageBox }
	os.Exit(m.Run())
}

// replaceMessageBox sets the message box and its limit for one test.
func replaceMessageBox(t *testing.T, limit time.Duration, show func(context.Context, string) error) {
	t.Helper()
	oldShow, oldLimit := showMessage, messageLimit
	showMessage, messageLimit = show, limit
	t.Cleanup(func() { showMessage, messageLimit = oldShow, oldLimit })
}

// failWith runs an app that cannot start because of message.
func failWith(t *testing.T, ta *testApp, message string) {
	t.Helper()
	ta.replace("browse", func(context.Context, *app) error {
		return &fatalError{message, errors.New("cause")}
	})
	if code := ta.run(t.Context()); code != 1 {
		t.Errorf("code = %d", code)
	}
	if got := ta.stderr.String(); got != message+"\n" {
		t.Errorf("stderr = %q", got)
	}
}

func TestFatalMessage(t *testing.T) {
	for name, message := range map[string]string{
		"wrong server address": text.ErrServerURL("ftp://x"),
		"no way to show":       text.ErrNoBrowser,
		"page not opened":      text.ErrPageNotOpened,
		"window lost":          text.ErrWindowLost,
		"page crashed":         text.ErrPageCrashed,
		"no answer":            text.ErrAlreadyRunning,
		"any other":            text.ErrDesktopStart(text.DetailPermission),
	} {
		t.Run(name, func(t *testing.T) {
			ta := newTestApp(t)
			var shown []string
			replaceMessageBox(t, messageLimit, func(ctx context.Context, got string) error {
				if deadline, bounded := ctx.Deadline(); !bounded || time.Until(deadline) < 9*time.Minute {
					t.Errorf("the box closes at %v", deadline)
				}
				if ta.stderr.Len() == 0 {
					t.Error("the box came before stderr")
				}
				shown = append(shown, got)
				return nil
			})
			failWith(t, ta, message)
			if !slices.Equal(shown, []string{message}) {
				t.Errorf("shown = %q, want %q", shown, message)
			}
		})
	}
}

// With a box that cannot be shown, the text on stderr is enough.
func TestMessageBoxThatCannotBeShown(t *testing.T) {
	failWith(t, newTestApp(t), text.ErrNoBrowser)
}

func TestHangingMessageBox(t *testing.T) {
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	for name, show := range map[string]func(context.Context, string) error{
		"ends with the context": func(ctx context.Context, _ string) error {
			<-ctx.Done()
			return ctx.Err()
		},
		"ignores the context": func(context.Context, string) error {
			<-hang
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			replaceMessageBox(t, 100*time.Millisecond, show)
			began := time.Now()
			failWith(t, newTestApp(t), text.ErrNoBrowser)
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("took %v", took)
			}
		})
	}
}
