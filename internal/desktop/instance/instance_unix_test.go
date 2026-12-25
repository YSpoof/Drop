//go:build unix

package instance

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestStartGivesUpOnAFrozenApp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	app := startApp(t, dir, options{})
	if err := app.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	second := startProcess(t, dir, options{}, filepath.Join(dir, "a"))
	second.expect(t, "no answer")
	if code := second.exit(t); code != 1 {
		t.Errorf("exit code %d", code)
	}
	if err := app.cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	app.request(t)
	app.silent(t, 300*time.Millisecond) // the request was sent once
}

func TestOnlyTheUserCanReachTheSocket(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Drop")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	newApp(t, dir)
	info, err := os.Stat(filepath.Join(dir, socketName))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("the socket has mode %o", got)
	}
}
