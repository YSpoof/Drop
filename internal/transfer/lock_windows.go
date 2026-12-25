package transfer

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockRange is the one byte that lockFile locks. A Windows lock keeps other
// programs from reading and writing the locked bytes, so this one lies far
// behind the end of any file.
func lockRange() *windows.Overlapped {
	return &windows.Overlapped{OffsetHigh: 1 << 30}
}

// lockFile takes an exclusive lock on an open file without waiting. The system
// releases it when the process ends. The error is ErrInUse when another program
// has the lock. On a file system without locks, lockFile does nothing.
func lockFile(file *os.File) error {
	const flags = windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY
	return lockError(windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, lockRange()))
}

func lockError(err error) error {
	switch {
	case errors.Is(err, windows.ERROR_LOCK_VIOLATION), errors.Is(err, windows.ERROR_IO_PENDING):
		return ErrInUse
	case errors.Is(err, errors.ErrUnsupported), errors.Is(err, windows.ERROR_INVALID_FUNCTION):
		return nil
	}
	return err
}

// unlockFile releases the lock before the file is closed. After closing alone,
// Windows may release it later.
func unlockFile(file *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, lockRange())
}

// isNoSpace reports whether err means that the disk or the quota is full.
func isNoSpace(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) ||
		errors.Is(err, windows.ERROR_HANDLE_DISK_FULL) ||
		errors.Is(err, windows.ERROR_DISK_QUOTA_EXCEEDED)
}
