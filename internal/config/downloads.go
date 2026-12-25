package config

import (
	"cmp"
	"fmt"
	"os"
)

// DownloadDir returns the folder for received files: out, the folder of this
// run, when it is set, else the configured folder, both as given, else the
// default download folder of the system. It does not create the folder.
func (s *Store) DownloadDir(out string) (string, error) {
	if dir := cmp.Or(out, s.Config().DownloadDir); dir != "" {
		return dir, nil
	}
	return s.DefaultDownloadDir()
}

// DefaultDownloadDir returns the default download folder of the system,
// whatever folder is configured.
func (s *Store) DefaultDownloadDir() (string, error) {
	return defaultDownloadDir(s.options)
}

// PrepareDownloadDir creates dir when it is missing and checks that a file can
// be created in it.
func PrepareDownloadDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("config: download folder %s: %w", dir, err)
	}
	probe, err := os.CreateTemp(dir, ".drop-*.tmp")
	if err != nil {
		return fmt.Errorf("config: download folder %s: %w", dir, err)
	}
	if err := probe.Close(); err != nil {
		return fmt.Errorf("config: download folder %s: %w", dir, err)
	}
	return os.Remove(probe.Name())
}
