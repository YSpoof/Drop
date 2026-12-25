package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const downloadVariable = "XDG_DOWNLOAD_DIR"

// defaultDownloadDir returns XDG_DOWNLOAD_DIR from the environment, else from
// user-dirs.dirs, else ~/Downloads.
func defaultDownloadDir(o Options) (string, error) {
	if dir := o.Getenv(downloadVariable); usableDir(dir, o.Home) {
		return dir, nil
	}
	configDir := o.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(configDir) {
		configDir = filepath.Join(o.Home, ".config")
	}
	if dir := userDirsDownload(filepath.Join(configDir, "user-dirs.dirs"), o.Home); usableDir(dir, o.Home) {
		return dir, nil
	}
	if o.Home == "" {
		return "", errors.New("config: no download folder: the home folder is unknown")
	}
	return filepath.Join(o.Home, "Downloads"), nil
}

// usableDir reports whether dir names a download folder. The home folder itself
// is how a user switches the folder off.
func usableDir(dir, home string) bool {
	return filepath.IsAbs(dir) && filepath.Clean(dir) != filepath.Clean(home)
}

// userDirsDownload returns the download folder that the file at path assigns,
// or "" without one. The file holds shell-like lines; nothing is executed.
func userDirsDownload(path, home string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var dir string
	for line := range strings.Lines(string(data)) {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), downloadVariable+`="`)
		if !ok {
			continue
		}
		rest, fromHome := strings.CutPrefix(value, "$HOME")
		if fromHome {
			value = rest
		}
		value, ok = unquote(value)
		switch {
		case !ok:
		case !fromHome:
			dir = value
		case home != "" && (value == "" || value[0] == '/'):
			dir = filepath.Join(home, value)
		}
	}
	return dir
}

// unquote returns the text up to the closing quote, with each backslash escape
// resolved. It fails without a closing quote.
func unquote(s string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			return b.String(), true
		case '\\':
			if i++; i == len(s) {
				return "", false
			}
		}
		b.WriteByte(s[i])
	}
	return "", false
}
