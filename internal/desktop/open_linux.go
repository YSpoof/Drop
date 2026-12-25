package desktop

import (
	"context"
	"net/url"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/godbus/dbus/v5"
)

const (
	fileManager     = "org.freedesktop.FileManager1"
	fileManagerPath = "/org/freedesktop/FileManager1"
)

// opener shows files, folders and links with the programs of the user.
type opener struct {
	// bus is the session bus, or nil when there is none.
	bus *dbus.Conn
	run runner
}

// showInFolder opens the folder of path in the file manager, with path selected
// when the file manager can do that. downloads is the download folder that path
// was stored in; anything outside of it is refused. path itself is not opened.
func (o opener) showInFolder(ctx context.Context, downloads, path string) error {
	path, err := inDownloads(downloads, path)
	if err != nil {
		return err
	}
	if o.bus != nil {
		call, cancel := context.WithTimeout(ctx, openerLimit)
		defer cancel()
		items := []string{(&url.URL{Scheme: "file", Path: path}).String()}
		err := o.bus.Object(fileManager, fileManagerPath).
			CallWithContext(call, fileManager+".ShowItems", 0, items, "").Err
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return o.open(ctx, filepath.Dir(path))
}

// openFolder shows a folder.
func (o opener) openFolder(ctx context.Context, dir string) error {
	return o.open(ctx, dir)
}

// open hands a folder or an address to xdg-open.
func (o opener) open(ctx context.Context, target string) error {
	cmd := exec.Command("xdg-open", target)
	// The program it starts must not get the signals of the terminal of Drop.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return o.run(ctx, cmd)
}

// finalPath is path after all links.
func finalPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
