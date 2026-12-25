package window

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWindowsLookup(t *testing.T) {
	const (
		programs     = `C:\Program Files`
		programs86   = `C:\Program Files (x86)`
		local        = `C:\Users\ana\AppData\Local`
		chrome       = programs + `\Google\Chrome\Application\chrome.exe`
		chromeUser   = local + `\Google\Chrome\Application\chrome.exe`
		chromiumUser = local + `\Chromium\Application\chrome.exe`
		edge         = programs86 + `\Microsoft\Edge\Application\msedge.exe`
	)
	folders := map[string]string{"ProgramFiles": programs, "ProgramFiles(x86)": programs86, "LocalAppData": local}
	tests := []struct {
		name       string
		installed  []string
		registered map[string][]string
		folders    map[string]string
		want       []Browser
	}{
		{name: "nothing installed", folders: folders},
		{
			name: "chrome before edge", folders: folders,
			installed: []string{edge, chrome},
			want:      []Browser{{Chrome, chrome}, {Edge, edge}},
		},
		{name: "only edge", folders: folders, installed: []string{edge}, want: []Browser{{Edge, edge}}},
		{
			name: "registered path before the usual folders", folders: folders,
			installed:  []string{chrome, `D:\Apps\chrome.exe`, `D:\Apps\msedge.exe`},
			registered: map[string][]string{"chrome.exe": {`D:\Apps\chrome.exe`}, "msedge.exe": {`D:\Apps\msedge.exe`}},
			want:       []Browser{{Chrome, `D:\Apps\chrome.exe`}, {Chrome, chrome}, {Edge, `D:\Apps\msedge.exe`}},
		},
		{
			name: "chromium registered under the name of chrome", folders: folders,
			installed:  []string{chromiumUser, chrome},
			registered: map[string][]string{"chrome.exe": {chromiumUser, chrome}},
			want:       []Browser{{Chrome, chrome}, {Chromium, chromiumUser}},
		},
		{
			name: "registered path of a removed program", folders: folders,
			installed:  []string{chromeUser},
			registered: map[string][]string{"chrome.exe": {chrome}},
			want:       []Browser{{Chrome, chromeUser}},
		},
		{
			name:       "no folders in the environment",
			installed:  []string{edge},
			registered: map[string][]string{"msedge.exe": {edge}},
			want:       []Browser{{Edge, edge}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// Each installed program is a real file under another name.
			files := map[string]string{}
			for i, path := range test.installed {
				files[path] = writeFile(t, filepath.Join(t.TempDir(), string(rune('a'+i))))
			}
			stat := func(path string) (fs.FileInfo, error) {
				if files[path] == "" {
					return nil, fs.ErrNotExist
				}
				return os.Stat(files[path])
			}
			getenv := func(name string) string { return test.folders[name] }
			appPaths := func(exe string) []string { return test.registered[exe] }
			got := distinct(windowsCandidates(getenv, appPaths), stat)
			if !slices.Equal(got, test.want) {
				t.Errorf("found %q, want %q", got, test.want)
			}
		})
	}
}

func TestDistinctIgnoresFolders(t *testing.T) {
	if got := distinct([]Browser{{Chrome, t.TempDir()}}, os.Stat); len(got) != 0 {
		t.Errorf("a folder was taken for a browser: %q", got)
	}
}

func writeFile(t *testing.T, path string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}
