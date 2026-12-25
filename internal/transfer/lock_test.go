package transfer

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// lockHelperDir names the download directory for the second process, which is
// this test binary running only TestLockHelper.
const lockHelperDir = "DROP_TEST_LOCK_HELPER_DIR"

// The item that both processes receive.
var (
	lockedData    = testBytes(100_000)
	lockedContent = contentOf("shared.bin", lockedData)
)

// lockedBytes is how much the second process has flushed, lockedWritten how
// much it has written.
const (
	lockedBytes   = 40_000
	lockedWritten = 70_000
)

// TestLockHelper is the second process. It receives a part of the item and
// keeps the lock. A line on its input makes it complete and move the file.
func TestLockHelper(t *testing.T) {
	dir := os.Getenv(lockHelperDir)
	if dir == "" {
		t.Skip("only runs as the second process of other tests")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := mustOpenPartial(t, root, lockedContent)
	mustWrite(t, p, lockedData[:lockedBytes])
	if err := p.flush(); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, p, lockedData[lockedBytes:lockedWritten])
	fmt.Println("ready")
	if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, p, lockedData[lockedWritten:])
	if err := root.Rename(p.base+dataExt, "shared.bin"); err != nil {
		t.Fatal(err)
	}
	if err := root.Remove(p.base + metaExt); err != nil {
		t.Fatal(err)
	}
	closeData(p.file)
}

type lockHelper struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

// startLockHelper starts the second process and waits until it has the lock.
func startLockHelper(t *testing.T, root *os.Root) *lockHelper {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelper$")
	cmd.Env = append(os.Environ(), lockHelperDir+"="+root.Name())
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h := &lockHelper{cmd: cmd, stdin: stdin}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			h.kill()
		}
	})
	if line, err := bufio.NewReader(stdout).ReadString('\n'); line != "ready\n" {
		t.Fatalf("the second process says %q, %v", line, err)
	}
	return h
}

func (h *lockHelper) kill() {
	h.cmd.Process.Kill()
	h.cmd.Wait()
}

// finish lets the second process complete the file and waits for its end.
func (h *lockHelper) finish(t *testing.T) {
	t.Helper()
	if _, err := io.WriteString(h.stdin, "\n"); err != nil {
		t.Fatal(err)
	}
	if err := h.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

// Scenarios "Program killed" and "Pulled again later".
func TestLockSecondProcessKilled(t *testing.T) {
	root := openRoot(t)
	h := startLockHelper(t, root)
	if _, err := openPartial(root, baseOf(lockedContent), lockedContent); !errors.Is(err, ErrInUse) {
		t.Fatalf("openPartial = %v, want ErrInUse", err)
	}
	if err := discardHeld(root, baseOf(lockedContent)); !errors.Is(err, ErrInUse) {
		t.Errorf("discardHeld = %v, want ErrInUse", err)
	}
	// Even an old pair stays while it is locked.
	removeExpired(root, time.Now().Add(2*partialLife))
	if got := held(root, lockedContent); got != lockedBytes {
		t.Fatalf("held = %d, want %d", got, lockedBytes)
	}

	h.kill()
	p := mustOpenPartial(t, root, lockedContent)
	defer crash(p)
	if p.written != lockedBytes {
		t.Errorf("written = %d, want %d", p.written, lockedBytes)
	}
}

// Another process takes the lock between the pull and the first frame.
func TestLockTakenAfterThePull(t *testing.T) {
	root := openRoot(t)
	p := mustOpenPartial(t, root, lockedContent)
	startLockHelper(t, root)
	if err := p.write(lockedData[:10]); !errors.Is(err, ErrInUse) {
		t.Errorf("write = %v, want ErrInUse", err)
	}
	if err := p.suspend(); err != nil {
		t.Error(err)
	}
	if got := held(root, lockedContent); got != lockedBytes {
		t.Errorf("held = %d, want the bytes of the other process, %d", got, lockedBytes)
	}
}

// The other process finishes the file after it was opened here and before it is
// locked here.
func TestLockFileFinishedBeforeTheLock(t *testing.T) {
	root := openRoot(t)
	h := startLockHelper(t, root)
	base := baseOf(lockedContent)
	file, err := root.OpenFile(base+dataExt, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer closeData(file)
	h.finish(t)

	if ok, err := claim(root, base, file); ok || err != nil {
		t.Errorf("claim = %v, %v, want false", ok, err)
	}
	if _, err := openHeld(root, base); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("openHeld = %v, want fs.ErrNotExist", err)
	}
	p := mustOpenPartial(t, root, lockedContent)
	mustWrite(t, p, []byte("something else"))
	crash(p)
	got, err := root.ReadFile("shared.bin")
	if err != nil || hashOf(got) != hashOf(lockedData) {
		t.Errorf("the finished file changed: %v", err)
	}
}

// The path leads to a new file when the lock is taken.
func TestLockFileReplacedBeforeTheLock(t *testing.T) {
	root := openRoot(t)
	storePartial(t, root, lockedContent, lockedData[:10])
	base := baseOf(lockedContent)
	file, err := root.OpenFile(base+dataExt, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer closeData(file)
	if err := discardHeld(root, base); err != nil {
		t.Fatal(err)
	}
	storePartial(t, root, lockedContent, lockedData[:20])
	if ok, err := claim(root, base, file); ok || err != nil {
		t.Errorf("claim = %v, %v, want false", ok, err)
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
