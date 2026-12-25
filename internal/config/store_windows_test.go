package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFirstStartOnWindows(t *testing.T) {
	local, roaming := t.TempDir(), t.TempDir()
	t.Setenv("LocalAppData", local)
	t.Setenv("AppData", roaming)

	Open(Options{})

	readJSON(t, filepath.Join(local, "Drop"))
	if entries, err := os.ReadDir(roaming); err != nil || len(entries) != 0 {
		t.Fatalf("%%AppData%% = %v, %v", entries, err)
	}
}

func TestSaveWaitsForAReader(t *testing.T) {
	dir := t.TempDir()
	s := Open(Options{Dir: dir})
	reader, err := os.Open(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(100*time.Millisecond, func() { _ = reader.Close() })

	update(t, s, func(c *Config) { c.DeviceName = "Ana" })
}
