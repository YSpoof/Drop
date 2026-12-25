package window

import (
	"context"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// browserClass starts the class name of every top-level window of Chrome,
	// Chromium and Edge. A number follows it.
	browserClass = "Chrome_WidgetWin_"
	gwOwner      = 4 // GW_OWNER of GetWindow
)

var (
	user32              = windows.NewLazySystemDLL("user32.dll")
	getWindow           = user32.NewProc("GetWindow")
	setForegroundWindow = user32.NewProc("SetForegroundWindow")
)

// takeForeground brings the window of the browser process to the front. The
// system refuses it unless the program that has the front allowed it before.
func takeForeground(pid int) {
	if window := topWindow(pid); window != 0 {
		_, _, _ = setForegroundWindow.Call(uintptr(window)) // a refusal is no error
	}
}

// Handle returns the system's handle of the window, for a dialog that belongs to
// it, or 0 when there is none. Like Raise it waits while the browser is started
// again. It is called after Load.
func (w *Window) Handle(ctx context.Context) uintptr {
	select {
	case r := <-w.current:
		return uintptr(topWindow(r.process.pid))
	case <-w.done:
	case <-ctx.Done():
	}
	return 0
}

// windowSearch is what matchWindow looks for and what it found.
type windowSearch struct {
	pid   uint32
	found windows.HWND
}

// matchWindow stops the enumeration at the first match. There is only one
// callback, because Go never frees one.
var matchWindow = windows.NewCallback(func(window windows.HWND, search *windowSearch) uintptr {
	const next, stop = 1, 0
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(window, &pid); err != nil || pid != search.pid {
		return next
	}
	if owner, _, _ := getWindow.Call(uintptr(window), gwOwner); owner != 0 || !windows.IsWindowVisible(window) {
		return next
	}
	var class [64]uint16
	if _, err := windows.GetClassName(window, &class[0], int32(len(class))); err != nil ||
		!strings.HasPrefix(windows.UTF16ToString(class[:]), browserClass) {
		return next
	}
	search.found = window
	return stop
})

// topWindow returns the visible window of a browser process that belongs to no
// other window, or 0 when there is none.
func topWindow(pid int) windows.HWND {
	search := &windowSearch{pid: uint32(pid)}
	// The system keeps the address during the enumeration, so it must not move.
	var pinner runtime.Pinner
	pinner.Pin(search)
	defer pinner.Unpin()
	_ = windows.EnumWindows(matchWindow, unsafe.Pointer(search)) // the error only says that the callback stopped it
	return search.found
}
