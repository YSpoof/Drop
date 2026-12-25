package desktop

import (
	"embed"
	"io/fs"
	"net/http"

	"drop/internal/config"
)

// standIn is a small page that connects to the feed, as desktopFeed.js does.
//
//go:embed testdata/page
var standIn embed.FS

// newPage returns the handler of the page and its files. The listen step puts it
// behind the checks of the local server, which also sets the headers.
//
// It is the one place where the interface goes in: web.New(web.Config{Entry:
// <address of desktop.js>, Origin: <server.Origin() for every request>}), with
// the other fields left out. Until then the stand-in is served.
func newPage(_ config.Server) http.Handler {
	files, err := fs.Sub(standIn, "testdata/page")
	if err != nil {
		panic(err) // the path is valid
	}
	return http.FileServerFS(files)
}
