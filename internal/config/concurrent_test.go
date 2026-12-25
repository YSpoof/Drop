package config

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"drop/internal/filelock"
)

// The variables that turn the test binary into a second program.
const (
	dirVariable   = "CONFIG_TEST_DIR"
	fieldVariable = "CONFIG_TEST_FIELD"
)

const changes = 200

var increments = map[string]func(*Config){
	"visits":  func(c *Config) { c.CLI.VisitCount++ },
	"uploads": func(c *Config) { c.TransferStats.UploadFiles++ },
	"desktop": func(c *Config) {
		c.Desktop.CountStart()
		c.Desktop.SetPageValue("lastStart", strconv.Itoa(c.Desktop.VisitCount))
	},
}

func TestMain(m *testing.M) {
	if dir := os.Getenv(dirVariable); dir != "" {
		os.Exit(otherProgram(dir, increments[os.Getenv(fieldVariable)]))
	}
	os.Exit(m.Run())
}

// otherProgram waits until its input is closed, opens the store of dir, makes
// change many times when there is one, and prints the device identifier.
func otherProgram(dir string, change func(*Config)) int {
	os.Stdout.WriteString("ready\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
	s := Open(Options{Dir: dir})
	if change != nil && !repeat(s, change) {
		return 1
	}
	os.Stdout.WriteString(s.Config().DeviceID + "\n")
	return 0
}

// repeat makes change many times. The pause lets the other writer take the lock,
// which is polled and therefore not fair.
func repeat(s *Store, change func(*Config)) bool {
	for range changes {
		if s.Update(change) != nil {
			return false
		}
		time.Sleep(2 * lockRetry)
	}
	return true
}

// runTogether starts one program for each field, lets all begin at once and
// returns the identifiers they printed.
func runTogether(t *testing.T, dir string, fields ...string) []string {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	children := make([]*exec.Cmd, len(fields))
	inputs := make([]io.Closer, len(fields))
	outputs := make([]*bufio.Reader, len(fields))
	for i, field := range fields {
		child := exec.Command(program)
		child.Env = append(os.Environ(), dirVariable+"="+dir, fieldVariable+"="+field)
		child.Stderr = os.Stderr
		if inputs[i], err = child.StdinPipe(); err != nil {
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
		children[i], outputs[i] = child, bufio.NewReader(stdout)
		if line, err := outputs[i].ReadString('\n'); err != nil {
			t.Fatalf("child: %q, %v", line, err)
		}
	}
	for _, input := range inputs {
		if err := input.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var ids []string
	for i, child := range children {
		line, err := outputs[i].ReadString('\n')
		if err != nil {
			t.Fatalf("child: %q, %v", line, err)
		}
		if err := child.Wait(); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, strings.TrimSpace(line))
	}
	return ids
}

func checkNoChangeLost(t *testing.T, dir string) {
	t.Helper()
	got := Open(Options{Dir: dir}).Config()
	if got.CLI.VisitCount != changes || got.TransferStats.UploadFiles != changes {
		t.Fatalf("visits = %d, uploads = %d, want %d of each",
			got.CLI.VisitCount, got.TransferStats.UploadFiles, changes)
	}
}

func TestTwoStoresChangeTheFileAtOnce(t *testing.T) {
	dir := t.TempDir()
	var group sync.WaitGroup
	for _, change := range increments {
		s := Open(Options{Dir: dir})
		group.Go(func() {
			if !repeat(s, change) {
				t.Error("update failed")
			}
		})
	}
	group.Wait()

	checkNoChangeLost(t, dir)
}

func TestTwoProgramsChangeTheFileAtOnce(t *testing.T) {
	dir := t.TempDir()

	ids := runTogether(t, dir, "visits", "uploads")

	checkNoChangeLost(t, dir)
	if ids[0] != ids[1] {
		t.Fatalf("identifiers = %v", ids)
	}
}

func TestCLIAndDesktopAppChangeTheFileAtOnce(t *testing.T) {
	dir := t.TempDir()

	runTogether(t, dir, "visits", "desktop")

	got := Open(Options{Dir: dir}).Config()
	if got.CLI.VisitCount != changes || got.Desktop.VisitCount != changes {
		t.Fatalf("visits of the CLI = %d, of the app = %d, want %d of each",
			got.CLI.VisitCount, got.Desktop.VisitCount, changes)
	}
	if last := got.Desktop.PageValues["lastStart"]; last != strconv.Itoa(changes) {
		t.Fatalf("page value = %q", last)
	}
}

func TestSimultaneousFirstStarts(t *testing.T) {
	for range 20 {
		dir := filepath.Join(t.TempDir(), "Drop")
		var ids [2]string
		var group sync.WaitGroup
		for i := range ids {
			group.Go(func() { ids[i] = Open(Options{Dir: dir}).Config().DeviceID })
		}
		group.Wait()

		if ids[0] != ids[1] || readJSON(t, dir)["deviceId"] != ids[0] {
			t.Fatalf("identifiers = %v", ids)
		}
	}
	dir := t.TempDir()
	if ids := runTogether(t, dir, "", ""); ids[0] != ids[1] || readJSON(t, dir)["deviceId"] != ids[0] {
		t.Fatalf("identifiers of two programs = %v", ids)
	}
}

func TestLockThatCannotBeTakenIsSkipped(t *testing.T) {
	o := testOptions(t)
	s := Open(o)
	holder, err := os.OpenFile(filepath.Join(o.Dir, lockName), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if err := filelock.TryLock(holder); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()

		update(t, s, func(c *Config) { c.DeviceName = "Ana" })

		if waited := time.Since(start); waited < lockWait || waited > lockWait+lockRetry {
			t.Fatalf("waited %v", waited)
		}
	})
	if got := readJSON(t, o.Dir)["deviceName"]; got != "Ana" {
		t.Fatalf("deviceName = %v", got)
	}
}

func TestLockFileThatCannotBeCreated(t *testing.T) {
	dir := t.TempDir()
	// A directory in its place cannot be opened for writing.
	if err := os.Mkdir(filepath.Join(dir, lockName), 0o700); err != nil {
		t.Fatal(err)
	}

	s := Open(Options{Dir: dir})

	update(t, s, func(c *Config) { c.DeviceName = "Ana" })
	if got := readJSON(t, dir)["deviceName"]; got != "Ana" || s.InMemory() {
		t.Fatalf("deviceName = %v", got)
	}
}
