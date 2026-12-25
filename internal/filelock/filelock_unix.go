//go:build unix

package filelock

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// TryLock takes an exclusive lock on an open file without waiting. It fails with
// ErrLocked when the lock is taken. On a file system without locks, TryLock does
// nothing and succeeds.
func TryLock(file *os.File) error {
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
		return ErrLocked
	// ENOLCK is the answer of NFS without a lock service.
	case errors.Is(err, errors.ErrUnsupported), errors.Is(err, unix.ENOLCK):
		return nil
	}
	return err
}

// Unlock releases the lock. Call it before the file is closed: closing alone is
// not enough while a child process that is just starting still shares the file.
func Unlock(file *os.File) {
	_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
}
