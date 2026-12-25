package web

import (
	"slices"
	"strings"
	"testing"

	"github.com/yspoof/templstack/ui/uitest"

	"drop/internal/downloads"
)

// Covers "Install sheet" with every combination of missing downloads.
func TestClients(t *testing.T) {
	all := []string{downloads.WindowsApp, downloads.LinuxApp, downloads.WindowsCLI, downloads.LinuxCLI}
	if downloadsPath != downloads.Prefix {
		t.Errorf("the programs are below %s, want %s", downloadsPath, downloads.Prefix)
	}
	for set := range 1 << len(all) {
		var present []string
		for i, name := range all {
			if set&(1<<i) != 0 {
				present = append(present, name)
			}
		}
		var links []string
		rows := clientsOf(present)
		for _, row := range rows {
			for _, file := range row.files {
				links = append(links, file.name)
			}
		}
		if !slices.Equal(links, present) {
			t.Errorf("with %q the sheet links %q", present, links)
		}
		page := uitest.New(t, New(Config{Downloads: present})).Get("/").Body
		for _, name := range all {
			if got := strings.Contains(page, `href="`+downloads.Prefix+name+`"`); got != slices.Contains(present, name) {
				t.Errorf("with %q the page links %s: %v", present, name, got)
			}
		}
	}
}
