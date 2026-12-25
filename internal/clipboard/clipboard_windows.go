package clipboard

import (
	"context"
	"errors"
	"os/exec"
)

// Copy puts text on the clipboard with clip.exe. It returns ErrNoTool when
// clip.exe is not found.
func Copy(ctx context.Context, text string) error {
	// clip.exe reads plain bytes in the legacy code page of the system, which
	// would break accented letters.
	err := pipe(ctx, utf16LE(text), "clip.exe")
	if errors.Is(err, exec.ErrNotFound) {
		return ErrNoTool
	}
	return err
}
