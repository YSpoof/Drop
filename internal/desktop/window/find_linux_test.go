package window

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLinuxLookup(t *testing.T) {
	// A name with a target is a link, the others are programs.
	type entry struct{ name, target string }
	tests := []struct {
		name    string
		entries []entry
		want    []Browser // with the path relative to the folder of PATH
	}{
		{name: "nothing installed"},
		{
			name:    "all in order",
			entries: []entry{{name: "microsoft-edge-stable"}, {name: "chromium-browser"}, {name: "chromium"}, {name: "google-chrome-stable"}, {name: "google-chrome"}},
			want:    []Browser{{Chrome, "google-chrome"}, {Chrome, "google-chrome-stable"}, {Chromium, "chromium"}, {Chromium, "chromium-browser"}, {Edge, "microsoft-edge-stable"}},
		},
		{
			name:    "two names of one program",
			entries: []entry{{name: "google-chrome-stable"}, {"google-chrome", "google-chrome-stable"}, {name: "chromium"}},
			want:    []Browser{{Chrome, "google-chrome"}, {Chromium, "chromium"}},
		},
		{
			name:    "link to nothing",
			entries: []entry{{"google-chrome", "removed"}, {name: "microsoft-edge-stable"}},
			want:    []Browser{{Edge, "microsoft-edge-stable"}},
		},
		{name: "other browsers", entries: []entry{{name: "firefox"}, {name: "microsoft-edge-dev"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, e := range test.entries {
				path := filepath.Join(dir, e.name)
				if e.target == "" {
					writeFile(t, path)
					continue
				}
				if err := os.Symlink(e.target, path); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", dir)
			for i := range test.want {
				test.want[i].Path = filepath.Join(dir, test.want[i].Path)
			}
			if got := Find(); !slices.Equal(got, test.want) {
				t.Errorf("found %q, want %q", got, test.want)
			}
		})
	}
}

func TestLookupSkipsFilesThatAreNoPrograms(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(first, "chromium"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want := []Browser{{Chromium, writeFile(t, filepath.Join(second, "chromium"))}}
	t.Setenv("PATH", first+":"+second)
	if got := Find(); !slices.Equal(got, want) {
		t.Errorf("found %q, want %q", got, want)
	}
}
