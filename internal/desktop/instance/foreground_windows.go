package instance

import "golang.org/x/sys/windows"

var allowSetForegroundWindow = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow")

// allowForeground lets any process take the foreground, so that the running app
// may raise its window. Only a second start may grant this, because the user has
// just started it. A failure leaves the window where it is.
func allowForeground() {
	if allowSetForegroundWindow.Find() != nil {
		return
	}
	const asfwAny = 0xFFFFFFFF // ASFW_ANY, (DWORD)-1 in winuser.h
	_, _, _ = allowSetForegroundWindow.Call(asfwAny)
}
