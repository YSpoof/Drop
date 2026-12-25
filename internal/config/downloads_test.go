package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDownloadFolderOrder(t *testing.T) {
	o := testOptions(t)
	s := Open(o)
	update(t, s, func(c *Config) { c.DownloadDir = "/home/ana/Drop" })

	for _, test := range []struct{ out, want string }{
		{"/tmp/x", "/tmp/x"},
		{"relative/x", "relative/x"},
		{"", "/home/ana/Drop"},
	} {
		if got, err := s.DownloadDir(test.out); got != test.want || err != nil {
			t.Errorf("DownloadDir(%q) = %q, %v", test.out, got, err)
		}
	}
	if got := Open(o).Config().DownloadDir; got != "/home/ana/Drop" {
		t.Fatalf("downloadDir = %q", got)
	}
}

func TestPrepareDownloadDirCreatesAMissingFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")

	for range 2 {
		if err := PrepareDownloadDir(dir); err != nil {
			t.Fatal(err)
		}
	}

	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("entries = %v, %v", entries, err)
	}
}
