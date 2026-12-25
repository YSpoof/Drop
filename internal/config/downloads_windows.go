package config

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// defaultDownloadDir returns the known folder Downloads, wherever the user
// moved it, also when it does not exist: PrepareDownloadDir creates it.
func defaultDownloadDir(Options) (string, error) {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_Downloads, windows.KF_FLAG_DONT_VERIFY)
	if err != nil {
		return "", fmt.Errorf("config: Downloads folder: %w", err)
	}
	return dir, nil
}
