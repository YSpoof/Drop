package transfer

import (
	"errors"

	"golang.org/x/sys/windows"
)

// heldByWriter reports whether a process has the file open for writing. Windows
// updates size and time of such a file late, so they may look settled while the
// writing goes on.
func heldByWriter(name string) bool {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	// Without FILE_SHARE_WRITE the open fails while a writer has the file.
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
	}
	_ = windows.CloseHandle(h)
	return false
}
