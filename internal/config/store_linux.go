package config

import "os"

// baseDir returns $XDG_CONFIG_HOME or ~/.config.
func baseDir() (string, error) {
	return os.UserConfigDir()
}

// inUse reports whether err means that another program has the file open. On
// Linux that never stands in the way of reading or replacing it.
func inUse(error) bool {
	return false
}
