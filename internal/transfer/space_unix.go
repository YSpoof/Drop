//go:build unix

package transfer

import (
	"errors"

	"golang.org/x/sys/unix"
)

// isNoSpace reports whether err means that the disk or the quota is full.
func isNoSpace(err error) bool {
	return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT)
}
