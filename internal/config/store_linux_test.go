package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// chmod changes the mode of path for the rest of the test.
func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, info.Mode()); err != nil {
			t.Error(err)
		}
	})
}

func skipAsRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores file modes")
	}
}

func TestFirstStartOnLinux(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")

	s := Open(Options{})

	got := readJSON(t, filepath.Join(home, ".config", "Drop"))
	if got["deviceId"] != s.Config().DeviceID || s.Config().DeviceID == "" {
		t.Fatalf("file = %v", got)
	}
}

func TestXDGConfigHome(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", base)

	Open(Options{})

	readJSON(t, filepath.Join(base, "Drop"))
}

func TestV1FilePresent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	v1 := filepath.Join(home, ".dropConfig")
	const content = `{"deviceName": "old name"}`
	writeFile(t, v1, content)

	s := Open(Options{})

	if got := s.Config(); got.DeviceName != "" {
		t.Fatalf("config = %+v", got)
	}
	if got := readFile(t, v1); got != content {
		t.Fatalf("v1 file = %s", got)
	}
}

func TestNoConfigurationDirectory(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")

	s := Open(Options{})

	if !s.InMemory() || s.Config().DeviceID == "" {
		t.Fatalf("in memory %t, config = %+v", s.InMemory(), s.Config())
	}
	if s.Update(func(c *Config) { c.DeviceName = "Ana" }) == nil {
		t.Fatal("no error")
	}
	if got := s.Config().DeviceName; got != "Ana" {
		t.Fatalf("deviceName = %q", got)
	}
}

func TestReadOnlyDirectory(t *testing.T) {
	skipAsRoot(t)
	dir := t.TempDir()
	const content = `{"deviceId":"` + testID + `","deviceName":"Ana"}`
	writeFile(t, filepath.Join(dir, fileName), content)
	chmod(t, dir, 0o500)
	s := Open(Options{Dir: dir})

	if got := s.Config(); got.DeviceID != testID || got.DeviceName != "Ana" {
		t.Fatalf("last known config = %+v", got)
	}
	for range 2 {
		if s.Update(func(c *Config) { c.CLI.VisitCount++ }) == nil {
			t.Fatal("no error")
		}
	}
	if got := s.Config(); got.CLI.VisitCount != 2 || !s.InMemory() {
		t.Fatalf("config = %+v, in memory %t", got, s.InMemory())
	}
	if got := readFile(t, filepath.Join(dir, fileName)); got != content {
		t.Fatalf("file = %s", got)
	}
}

func TestDirectoryThatCannotBeCreated(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	writeFile(t, blocker, "")

	s := Open(Options{Dir: filepath.Join(blocker, "Drop")})

	if !s.InMemory() || s.Config().DeviceID == "" {
		t.Fatalf("in memory %t, config = %+v", s.InMemory(), s.Config())
	}
}

func TestUnsavedChangesAreSavedOnceTheFileCanBeWritten(t *testing.T) {
	skipAsRoot(t)
	dir := t.TempDir()
	s := Open(Options{Dir: dir})
	other := Open(Options{Dir: dir})
	chmod(t, dir, 0o500)
	if s.Update(func(c *Config) { c.CLI.VisitCount++ }) == nil {
		t.Fatal("no error")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	update(t, other, func(c *Config) { c.DownloadDir = "/other" })

	update(t, s, func(c *Config) { c.DeviceName = "Ana" })

	got := Open(Options{Dir: dir}).Config()
	if got.CLI.VisitCount != 1 || got.DownloadDir != "/other" || got.DeviceName != "Ana" || s.InMemory() {
		t.Fatalf("config = %+v", got)
	}
}

func TestUnreadableFileIsNotReplaced(t *testing.T) {
	skipAsRoot(t)
	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	const content = `{"deviceName":"Ana"}`
	writeFile(t, path, content)
	chmod(t, path, 0)

	s := Open(Options{Dir: dir})

	if s.Update(func(c *Config) { c.DeviceName = "Bia" }) == nil {
		t.Fatal("no error")
	}
	if !s.InMemory() || s.Config().DeviceID == "" || s.Config().DeviceName != "Bia" {
		t.Fatalf("in memory %t, config = %+v", s.InMemory(), s.Config())
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != content {
		t.Fatalf("file = %s", got)
	}
}

func TestFailedWriteLeavesNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	// A directory in the place of the file makes the rename fail.
	if err := os.Mkdir(filepath.Join(dir, "target"), 0o700); err != nil {
		t.Fatal(err)
	}

	if replaceFile(filepath.Join(dir, "target"), []byte("x")) == nil {
		t.Fatal("no error")
	}

	if names := fileNames(t, dir); !slices.Equal(names, []string{"target"}) {
		t.Fatalf("files = %v", names)
	}
}

func TestUnencodableChangeKeepsTheUnsavedOnes(t *testing.T) {
	skipAsRoot(t)
	o := testOptions(t)
	s := Open(o)
	chmod(t, o.Dir, 0o500)
	if s.Update(func(c *Config) { c.CLI.CountStart() }) == nil {
		t.Fatal("no error")
	}
	s.AddUpload(5)
	if s.Update(func(c *Config) { c.DownloadDir = "/\xff" }) == nil {
		t.Fatal("no error")
	}
	if err := os.Chmod(o.Dir, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	got := Open(o).Config()
	if got.CLI.VisitCount != 1 || got.TransferStats.UploadFiles != 1 || got.DownloadDir != "" {
		t.Fatalf("config = %+v", got)
	}
}
