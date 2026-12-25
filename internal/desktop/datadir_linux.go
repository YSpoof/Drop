package desktop

import (
	"errors"
	"path/filepath"
)

// dataDir returns $XDG_DATA_HOME/Drop, or ~/.local/share/Drop. As the XDG
// specification asks, a relative XDG_DATA_HOME is ignored.
func dataDir(getenv func(string) string) (string, error) {
	base := getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(base) {
		home := getenv("HOME")
		if !filepath.IsAbs(home) {
			return "", errors.New("desktop: HOME is not set")
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "Drop"), nil
}
