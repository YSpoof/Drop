package dialog

import (
	"context"

	"github.com/ncruces/zenity"
)

// System is what a dialog needs from Windows.
type System struct {
	// Window is the handle of the application window, which owns the dialog and
	// stays behind it: the visible window of class Chrome_WidgetWin_ of the
	// browser process of the app. 0 gives a dialog without an owner.
	Window uintptr
}

// Files lets the user choose files, starting in the folder dir unless it is
// empty.
func Files(ctx context.Context, system System, title, dir string) ([]string, error) {
	return selectWithZenity(false, dir, options(ctx, system, title)...)
}

// Folder lets the user choose a folder, starting in the folder dir unless it is
// empty.
func Folder(ctx context.Context, system System, title, dir string) (string, error) {
	return first(selectWithZenity(true, dir, options(ctx, system, title)...))
}

// Message shows a message box and returns when the user closed it.
func Message(ctx context.Context, system System, kind Kind, title, message string) error {
	return messageWithZenity(kind, message, options(ctx, system, title)...)
}

// options are those of every dialog.
func options(ctx context.Context, system System, title string) []zenity.Option {
	options := []zenity.Option{zenity.Title(title), zenity.Context(ctx)}
	if system.Window != 0 {
		options = append(options, zenity.Attach(system.Window))
	}
	return options
}
