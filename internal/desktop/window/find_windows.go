package window

import (
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// Find returns the installed browsers in the order in which they should be
// tried. It does not start them, so one of them may still be unusable.
func Find() []Browser {
	return distinct(windowsCandidates(os.Getenv, appPaths), os.Stat)
}

// appPaths returns the paths that are registered for a program, that of the
// user before that of the computer.
func appPaths(exe string) []string {
	var paths []string
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		if path := appPath(root, exe); path != "" {
			paths = append(paths, path)
		}
	}
	return paths
}

func appPath(root registry.Key, exe string) string {
	key, err := registry.OpenKey(root, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\`+exe, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	path, kind, err := key.GetStringValue("")
	if err == nil && kind == registry.EXPAND_SZ {
		path, err = registry.ExpandString(path)
	}
	if err != nil {
		return ""
	}
	return strings.Trim(path, `"`)
}
