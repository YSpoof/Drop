package desktop

import (
	"context"
	"io"
	"time"

	"drop/internal/desktop/dialog"
	"drop/internal/text"
)

var (
	// showMessage shows the message box of a fatal error until it is closed or
	// ctx ends. Tests replace it.
	showMessage = nativeMessage
	// messageLimit is how long the box stays. It is long, so that it does not
	// close under a reading user; the lock is free by then. A box that cannot be
	// shown and does not fail delays the end this long.
	messageLimit = 10 * time.Minute
)

func nativeMessage(ctx context.Context, message string) error {
	// The box needs no parent window and no session bus.
	return dialog.Message(ctx, dialog.System{}, dialog.Error, text.AppName, message)
}

// fatalMessage returns the step that shows a fatal error: on stderr, which is
// enough when there is no message box, and then in one.
func fatalMessage(stderr io.Writer) func(context.Context, string) {
	return func(ctx context.Context, message string) {
		printLine(stderr, message)
		ctx, cancel := context.WithTimeout(ctx, messageLimit)
		defer cancel()
		closed := make(chan struct{})
		show := showMessage
		go func() {
			defer close(closed)
			_ = show(ctx, message)
		}()
		select {
		case <-closed:
			return
		case <-ctx.Done():
		}
		// The box closes with ctx, which takes a moment, but it may also hang.
		select {
		case <-closed:
		case <-time.After(urgentWait):
		}
	}
}
