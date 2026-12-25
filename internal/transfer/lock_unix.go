//go:build unix

package transfer

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// lockFile takes an exclusive lock on an open file without waiting. The system
// releases it when the process ends. The error is ErrInUse when another program
// has the lock. On a file system without locks, lockFile does nothing.
func lockFile(file *os.File) error {
	for {
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err != unix.EINTR {
			return lockError(err)
		}
	}
}

func lockError(err error) error {
	switch {
	// Network file systems answer EACCES for a lock that is taken.
	case errors.Is(err, unix.EWOULDBLOCK), errors.Is(err, unix.EACCES):
		return ErrInUse
	// ENOLCK is the answer of NFS without a lock service.
	case errors.Is(err, errors.ErrUnsupported), errors.Is(err, unix.ENOLCK):
		return nil
	}
	return err
}

// unlockFile releases the lock before the file is closed. Closing alone is not
// enough while a child process that is just starting still shares the file.
func unlockFile(file *os.File) {
	_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
}

// isNoSpace reports whether err means that the disk or the quota is full.
func isNoSpace(err error) bool {
	return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT)
}
