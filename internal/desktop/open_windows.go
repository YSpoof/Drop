package desktop

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// opener shows files, folders and links with the programs of the user.
type opener struct {
	run runner
}

// showInFolder opens the folder of path in Explorer with path selected.
// downloads is the download folder that path was stored in; anything outside of
// it is refused. path itself is not opened.
func (o opener) showInFolder(ctx context.Context, downloads, path string) error {
	path, err := inDownloads(downloads, path)
	if err != nil {
		return err
	}
	cmd := exec.Command("explorer.exe")
	// Explorer reads its command line itself and wants the quotes around the
	// path only. A name on Windows cannot hold a quote.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + path + `"`}
	err = o.run(ctx, cmd)
	// The exit code of Explorer says nothing.
	if _, exited := errors.AsType[*exec.ExitError](err); exited {
		return nil
	}
	return err
}

// openFolder shows a folder.
func (o opener) openFolder(ctx context.Context, dir string) error {
	// Without the backslash the system can run a program of the same name that
	// lies beside the folder.
	return o.open(ctx, strings.TrimSuffix(dir, `\`)+`\`)
}

// open lets the system open a folder or an address.
func (o opener) open(_ context.Context, target string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	// ShellExecute can hand over to shell extensions that use COM, some of
	// which need a single-threaded apartment:
	// https://learn.microsoft.com/en-us/windows/win32/api/shellapi/nf-shellapi-shellexecutew
	// COM belongs to a thread. Every successful call is undone, also one that
	// returns S_FALSE:
	// https://learn.microsoft.com/en-us/windows/win32/api/combaseapi/nf-combaseapi-coinitializeex
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	switch err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err {
	case nil, syscall.Errno(windows.S_FALSE):
		defer windows.CoUninitialize()
	case syscall.Errno(windows.RPC_E_CHANGED_MODE):
		// The thread has COM in another mode already, which stays.
	default:
		return fmt.Errorf("desktop: initialize COM: %w", err)
	}
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}

// finalPath is path after all links and junctions; filepath.EvalSymlinks fails
// behind a junction.
func finalPath(path string) (string, error) {
	failed := func(err error) (string, error) {
		return "", &fs.PathError{Op: "resolve", Path: path, Err: err}
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return failed(err)
	}
	// No access is asked for, and the flag allows folders.
	handle, err := windows.CreateFile(name, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return failed(err)
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), 0)
	if err != nil {
		return failed(err)
	}
	return windows.UTF16ToString(buffer[:n]), nil
}
