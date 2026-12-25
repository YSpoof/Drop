package desktop

import (
	"context"

	"drop/internal/desktop/dialog"
)

// connectSystem returns the opener and the dialogs of the system. The dialogs
// belong to the window, when there is one.
func (a *app) connectSystem(*feedConfig) (opener, dialogs) {
	return opener{run: runOpener}, systemDialogs(func() dialog.System {
		if a.window == nil {
			return dialog.System{}
		}
		ctx, cancel := context.WithTimeout(context.Background(), jobLimit)
		defer cancel()
		return dialog.System{Window: a.window.Handle(ctx)}
	})
}
