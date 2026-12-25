package config

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// baseDir returns %LocalAppData%, which os.UserCacheDir names. The directory of
// os.UserConfigDir roams between computers, which would then share a deviceId.
func baseDir() (string, error) {
	return os.UserCacheDir()
}

// inUse reports whether err means that another program, such as a second Drop or
// a virus scanner, has the file open just now.
func inUse(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
