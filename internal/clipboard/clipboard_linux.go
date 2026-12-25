package clipboard

import (
	"context"
	"errors"
	"os/exec"
)

// tools are the commands that can set the clipboard, in order of preference.
var tools = [][]string{
	// Without a type, wl-copy guesses one from the content, and a plain-text
	// paste gets nothing when it guesses a type that is not text.
	{"wl-copy", "--type", "text/plain"},
	{"xclip", "-selection", "clipboard"},
	{"xsel", "--clipboard", "--input"},
}

// Copy puts text on the clipboard with the first of wl-copy, xclip and xsel
// that works. It returns ErrNoTool when none of them is installed.
func Copy(ctx context.Context, text string) error {
	var failures []error
	for _, tool := range tools {
		err := pipe(ctx, []byte(text), tool[0], tool[1:]...)
		switch {
		case err == nil:
			return nil
		case ctx.Err() != nil:
			return ctx.Err()
		case !errors.Is(err, exec.ErrNotFound):
			failures = append(failures, err)
		}
	}
	if failures == nil {
		return ErrNoTool
	}
	return errors.Join(failures...)
}
