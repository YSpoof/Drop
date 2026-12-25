package desktop

import (
	"net/http"

	"drop/internal/config"
	"drop/internal/web"
	"drop/internal/web/assets"
)

// newPage returns the handler of the page and its files, which is that of the web
// app with another entry script. Its share links and QR codes lead to the public
// site. The listen step puts it behind the checks of the local server, which also
// sets the headers.
func newPage(server config.Server) http.Handler {
	return web.New(web.Config{
		Entry:  assets.Static.URL("ui/desktop.js"),
		Origin: func(*http.Request) string { return server.Origin() },
	})
}
