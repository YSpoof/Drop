// Package assets holds the files that the pages load: the browser engine in
// js/, the scripts of the interface in ui/, and font, icons and images in
// media/. A file is found by adding it to its folder.
package assets

import (
	"embed"
	"io/fs"

	"github.com/yspoof/templstack/ui"
)

//go:embed js ui media
var files embed.FS

// Path is where Static has to be mounted.
const Path = "/static/"

// Static serves the files. Static.URL gives the address of one, which holds a
// hash of the whole set, so that a relative import stays in its own build.
var Static = ui.Files(Path, files)

// Names returns the name of every file of Static, such as ui/web.js.
func Names() []string {
	var names []string
	err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			names = append(names, name)
		}
		return err
	})
	if err != nil {
		panic(err) // the files are part of the program
	}
	return names
}
