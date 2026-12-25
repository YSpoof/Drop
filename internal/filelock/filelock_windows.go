package filelock

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockRange is the one byte that TryLock locks. A Windows lock keeps other
// programs from reading and writing the locked bytes, so this one lies far
// behind the end of any file.
func lockRange() *windows.Overlapped {
	return &windows.Overlapped{OffsetHigh: 1 << 30}
}

// TryLock takes an exclusive lock on an open file without waiting. It fails with
// ErrLocked when the lock is taken. On a file system without locks, TryLock does
// nothing and succeeds.
func TryLock(file *os.File) error {
	const flags = windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY
	return lockError(windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, lockRange()))
}

func lockError(err error) error {
	switch {
	case errors.Is(err, windows.ERROR_LOCK_VIOLATION), errors.Is(err, windows.ERROR_IO_PENDING):
		return ErrLocked
	case errors.Is(err, errors.ErrUnsupported), errors.Is(err, windows.ERROR_INVALID_FUNCTION):
		return nil
	}
	return err
}

// Unlock releases the lock. Call it before the file is closed: after closing
// alone, Windows may release the lock later.
func Unlock(file *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, lockRange())
}
