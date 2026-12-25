package window

import (
	"os"
	"os/exec"
)

// linuxBrowsers lists the names of the browsers on Linux in the order in which
// they are tried.
var linuxBrowsers = []struct {
	kind Kind
	name string
}{
	{Chrome, "google-chrome"},
	{Chrome, "google-chrome-stable"},
	{Chromium, "chromium"},
	{Chromium, "chromium-browser"},
	{Edge, "microsoft-edge-stable"},
}

// Find returns the installed browsers in the order in which they should be
// tried. It does not start them, so one of them may still be unusable.
func Find() []Browser {
	var candidates []Browser
	for _, browser := range linuxBrowsers {
		if path, err := exec.LookPath(browser.name); err == nil {
			candidates = append(candidates, Browser{browser.kind, path})
		}
	}
	return distinct(candidates, os.Stat)
}
