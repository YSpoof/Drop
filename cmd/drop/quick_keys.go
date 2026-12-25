package main

import (
	"context"
	"errors"
	"io"
	"strings"

	"drop/internal/clipboard"
	"drop/internal/text"
)

// keyInterrupt is what Ctrl+C sends in raw mode.
const keyInterrupt = "\x03"

// readKeys delivers what each read of the terminal returns, until a read fails
// or ctx ends. A read that is waiting then stays behind, as the program ends.
func readKeys(ctx context.Context, terminal io.Reader) <-chan string {
	keys := make(chan string)
	go func() {
		buffer := make([]byte, 64)
		for {
			n, err := terminal.Read(buffer)
			if n > 0 {
				select {
				case keys <- string(buffer[:n]):
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return keys
}

// typed handles one read of the terminal. It reports whether the user left,
// which takes Ctrl+C twice in a row. Over a slow connection one read can hold
// both.
func (q *quick) typed(ctx context.Context, read string) (leave bool) {
	for i, rest := range strings.Split(read, keyInterrupt) {
		if i > 0 && q.key(ctx, keyInterrupt) {
			return true
		}
		if rest != "" {
			q.key(ctx, rest)
		}
	}
	return false
}

// key handles one key press, or what else was read at once, and reports
// whether the user left.
func (q *quick) key(ctx context.Context, key string) (leave bool) {
	asked := q.askedToLeave
	q.askedToLeave = false
	switch key {
	case keyInterrupt:
		if asked {
			return true
		}
		q.askedToLeave = true
		q.out(text.PressQuit)
	case "c":
		q.copy(ctx, q.code, text.CodeCopied, text.CopyCodeFailed)
	case "C":
		q.copy(ctx, q.launch.server.ShareLink(q.code), text.LinkCopied, text.CopyLinkFailed)
	}
	return false
}

// copy puts content on the clipboard while this device has a code. The tool
// can hang, so it runs beside the loop, which gets what is left to do.
func (q *quick) copy(ctx context.Context, content, copied string, failed func(detail string) string) {
	if q.code == "" {
		return
	}
	go func() {
		var finish func()
		defer func() {
			// A panic continues in the loop, which restores the terminal.
			if failure := recover(); failure != nil {
				finish = func() { panic(failure) }
			}
			select {
			case q.copies <- finish:
			case <-ctx.Done():
			}
		}()
		err := q.deps.copy(ctx, content)
		finish = func() { q.copyResult(err, copied, failed) }
	}()
}

func (q *quick) copyResult(err error, copied string, failed func(detail string) string) {
	switch {
	case err == nil:
		q.warn(copied)
	case errors.Is(err, clipboard.ErrNoTool):
		q.warn(text.NoClipboard)
	default:
		q.warn(failed(text.Clean(err.Error())))
	}
}
