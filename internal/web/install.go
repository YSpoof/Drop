package web

import (
	"slices"

	"drop/internal/text"
)

// downloadsPath is the address below which cmd/server serves the client
// programs. internal/downloads has it and the names below too, but the desktop
// app contains this package and must not contain the programs.
const downloadsPath = "/downloads/"

// client is a client program with the systems for which the server has it.
type client struct {
	icon, title, hint string
	files             []clientFile
}

type clientFile struct{ system, name string }

var clients = []client{
	{"monitor", text.InstallApp, text.InstallAppHint, []clientFile{
		{text.InstallWindows, "Drop-win_x64.exe"}, {text.InstallLinux, "Drop-linux_x64"},
	}},
	{"terminal", text.InstallCLI, text.InstallCLIHint, []clientFile{
		{text.InstallWindows, "Drop-cli-win_x64.exe"}, {text.InstallLinux, "Drop-cli-linux_x64"},
	}},
}

// clientsOf returns the programs of which the server has at least one file, with
// the files that it has.
func clientsOf(names []string) []client {
	var present []client
	for _, c := range clients {
		c.files = slices.DeleteFunc(slices.Clone(c.files), func(f clientFile) bool {
			return !slices.Contains(names, f.name)
		})
		if len(c.files) > 0 {
			present = append(present, c)
		}
	}
	return present
}
