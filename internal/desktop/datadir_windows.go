package desktop

import (
	"errors"
	"path/filepath"
)

// dataDir returns %LocalAppData%\Drop.
func dataDir(getenv func(string) string) (string, error) {
	base := getenv("LocalAppData")
	if !filepath.IsAbs(base) {
		return "", errors.New("desktop: LocalAppData is not set")
	}
	return filepath.Join(base, "Drop"), nil
}
