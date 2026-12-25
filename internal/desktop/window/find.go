// Package window shows a page in a window of a browser that is already
// installed on the computer. It finds the browser, starts it with a profile of
// its own, controls it over Chrome's DevTools pipe and ends it.
package window

import (
	"io/fs"
	"os"
	"slices"
	"strings"
)

// Kind is the kind of a browser. Each kind has its own profile, because a
// profile that one of them wrote is not safe to open with another one.
type Kind string

// The kinds of browsers that can show the window.
const (
	Chrome   Kind = "chrome"
	Chromium Kind = "chromium"
	Edge     Kind = "edge"
)

// Browser is an installed browser.
type Browser struct {
	Kind Kind
	Path string
}

// distinct returns the candidates that exist, in order. Of several names of one
// file only the first one stays.
func distinct(candidates []Browser, stat func(string) (fs.FileInfo, error)) []Browser {
	var found []Browser
	var files []fs.FileInfo
	for _, candidate := range candidates {
		info, err := stat(candidate.Path)
		if err != nil || info.IsDir() {
			continue
		}
		if slices.ContainsFunc(files, func(seen fs.FileInfo) bool { return os.SameFile(seen, info) }) {
			continue
		}
		found = append(found, candidate)
		files = append(files, info)
	}
	return found
}

// windowsBrowsers lists the browsers on Windows in the order in which they are
// tried, with their program and their folder below an installation folder.
var windowsBrowsers = []struct {
	kind        Kind
	exe, folder string
}{
	{Chrome, "chrome.exe", `\Google\Chrome\Application\`},
	{Chromium, "chrome.exe", `\Chromium\Application\`},
	{Edge, "msedge.exe", `\Microsoft\Edge\Application\`},
}

// windowsCandidates returns the places where a browser can be on Windows. The
// paths that are registered for a program, which appPaths returns, come before
// the usual installation folders. It is here and not in find_windows.go so that
// its test runs on every system.
func windowsCandidates(getenv func(string) string, appPaths func(exe string) []string) []Browser {
	var candidates []Browser
	for _, browser := range windowsBrowsers {
		for _, path := range appPaths(browser.exe) {
			if registeredKind(path) == browser.kind {
				candidates = append(candidates, Browser{browser.kind, path})
			}
		}
		for _, variable := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if base := getenv(variable); base != "" {
				candidates = append(candidates, Browser{browser.kind, base + browser.folder + browser.exe})
			}
		}
	}
	return candidates
}

// registeredKind tells the browser of a registered path. Chrome and Chromium
// register the same program name, so only the folder tells them apart.
func registeredKind(path string) Kind {
	path = strings.ToLower(path)
	switch {
	case strings.HasSuffix(path, `\msedge.exe`):
		return Edge
	case strings.Contains(path, `\chromium\`):
		return Chromium
	}
	return Chrome
}
