package desktop

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/godbus/dbus/v5"

	"drop/internal/desktop/dialog"
	"drop/internal/desktop/window"
	"drop/internal/text"
)

// busLimit is how long the session bus may take to answer.
const busLimit = 3 * time.Second

// connectSystem returns the opener and the dialogs of the system, and adds the
// entry in the applications menu to cfg.
func (a *app) connectSystem(cfg *feedConfig) (opener, dialogs) {
	// The connection ends with the process. Without a bus both have other ways.
	bus, err := sessionBus(busLimit)
	if err != nil {
		a.log.Warn("no session bus", "err", text.ErrorDetail(err))
	}
	a.connectMenu(cfg)
	return opener{bus: bus, run: runOpener}, systemDialogs(func() dialog.System { return dialog.System{Bus: bus} })
}

// sessionBus connects to the session bus, if one runs. It starts none: that one
// would outlive the app. The connection is nil with an error.
func sessionBus(limit time.Duration) (*dbus.Conn, error) {
	ctx, cancel := context.WithCancel(context.Background()) // of the connection
	timer := time.AfterFunc(limit, cancel)
	bus, err := dbus.SessionBusPrivateNoAutoStartup(dbus.WithContext(ctx))
	if err == nil {
		err = bus.Auth(nil)
	}
	if err == nil {
		err = bus.Hello()
	}
	if !timer.Stop() {
		err = context.DeadlineExceeded
	}
	if err != nil {
		cancel()
		return nil, err
	}
	return bus, nil
}

// connectMenu corrects the entry of an executable that was moved, and lets the
// page add and remove it.
func (a *app) connectMenu(cfg *feedConfig) {
	executable, err := os.Executable()
	if err != nil {
		a.log.Warn("path of the program", "err", text.ErrorDetail(err)) // no entry can be written
	}
	menu := MenuEntry{DataDir: filepath.Dir(a.dataDir), Executable: executable, Icon: menuIcon}
	// Without a window the page is in the default browser, whose windows are not
	// Drop's.
	if a.window != nil {
		menu.WMClass = window.Identifier(a.window.Kind())
	}
	if err := menu.Correct(); err != nil {
		a.log.Warn("menu entry", "err", text.ErrorDetail(err))
	}
	exists := menu.Exists()
	cfg.info.MenuEntry = &exists
	cfg.setMenuEntry = func(_ context.Context, on bool) error {
		if on {
			return menu.Write()
		}
		return menu.Remove()
	}
}
