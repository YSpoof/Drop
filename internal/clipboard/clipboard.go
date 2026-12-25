//go:build linux || windows

// Package clipboard puts text on the system clipboard through the clipboard
// programs of the operating system, so the text stays there after this process
// exits.
package clipboard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// ErrNoTool reports that the system has no clipboard program.
var ErrNoTool = errors.New("clipboard: no clipboard tool found")

// limit is the time one tool has to finish. Tests shorten it.
var limit = 5 * time.Second

// pipe runs a tool with input on its standard input and its output discarded.
// A tool that must own the clipboard selection leaves a process of its own
// behind, so only the started process is waited for, and killed after the
// limit.
func pipe(ctx context.Context, input []byte, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = bytes.NewReader(input)
	// Ends the wait when a process left behind holds the input without
	// reading it.
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return fmt.Errorf("clipboard: %s: %w", name, err)
}
