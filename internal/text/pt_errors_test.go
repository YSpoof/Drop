package text

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"testing"
)

func TestErrorDetail(t *testing.T) {
	failed := func(cause error) error {
		return fmt.Errorf("config: download folder /x: %w", &fs.PathError{Op: "mkdir", Path: "/x", Err: cause})
	}
	check(t, "permission", ErrorDetail(failed(fs.ErrPermission)), DetailPermission)
	check(t, "other cause", ErrorDetail(failed(errors.New("disk full"))), "disk full")
	check(t, "no path", ErrorDetail(errors.New("boom")), "boom")
	link := &os.LinkError{Op: "rename", Old: "/x", New: "/y", Err: errors.New("cross-device link")}
	check(t, "two paths", ErrorDetail(fmt.Errorf("store: %w", link)), "cross-device link")
}
