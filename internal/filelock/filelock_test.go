package filelock

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

// holdVariable names the file that the helper process locks and holds.
const holdVariable = "FILELOCK_TEST_HOLD"

func TestMain(m *testing.M) {
	if path := os.Getenv(holdVariable); path != "" {
		os.Exit(hold(path))
	}
	os.Exit(m.Run())
}

// hold locks path, says so and waits until its input is closed.
func hold(path string) int {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil || TryLock(file) != nil {
		return 1
	}
	os.Stdout.WriteString("locked\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}

func open(t *testing.T, path string) *os.File {
	t.Helper()
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func TestLockIsExclusiveUntilUnlocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	first, second := open(t, path), open(t, path)

	if err := TryLock(first); err != nil {
		t.Fatal(err)
	}
	if err := TryLock(second); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock: %v", err)
	}
	Unlock(first)
	if err := TryLock(second); err != nil {
		t.Fatal(err)
	}
}

func TestLockOfAKilledProcessIsReleased(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	file := open(t, path)
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(program)
	child.Env = append(os.Environ(), holdVariable+"="+path)
	// The pipe stays open, so the child holds the lock until it is killed.
	if _, err := child.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill() })
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil {
		t.Fatalf("child: %q, %v", line, err)
	}
	if err := TryLock(file); !errors.Is(err, ErrLocked) {
		t.Fatalf("lock held by the child: %v", err)
	}

	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait() // the error says that it was killed

	if err := TryLock(file); err != nil {
		t.Fatal(err)
	}
}

func TestLockError(t *testing.T) {
	other := errors.New("disk on fire")
	tests := []struct{ in, want error }{
		{nil, nil},
		{errors.ErrUnsupported, nil}, // a file system without locks
		{syscall.ENOSYS, nil},
		{syscall.EOPNOTSUPP, nil},
		{other, other},
	}
	for _, tt := range tests {
		if got := lockError(tt.in); got != tt.want {
			t.Errorf("lockError(%v) = %v, want %v", tt.in, got, tt.want)
		}
	}
}
