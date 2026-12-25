// Package downloads serves the client programs that are part of the server
// binary. scripts/build-clients.sh writes them into files/ before the server is
// built. Without them files/ holds only README.md.
package downloads

import (
	"embed"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"time"

	"drop/internal/build"
)

// Prefix is the address below which the programs are served.
const Prefix = "/downloads/"

// The names of the four programs, in files/ and below Prefix.
const (
	LinuxApp   = "Drop-linux_x64"
	WindowsApp = "Drop-win_x64.exe"
	LinuxCLI   = "Drop-cli-linux_x64"
	WindowsCLI = "Drop-cli-win_x64.exe"
)

var names = []string{LinuxApp, WindowsApp, LinuxCLI, WindowsCLI}

//go:embed files
var embedded embed.FS

// Handler answers the requests below Prefix.
type Handler struct {
	files fs.FS
	etag  string // "" when the build has no name of its own
}

// New returns a handler for the programs in the root of files. A nil files
// stands for the programs embedded in this binary.
func New(files fs.FS) *Handler {
	if files == nil {
		// Sub fails only for a malformed directory name.
		files, _ = fs.Sub(embedded, "files")
	}
	h := &Handler{files: files}
	// All local builds are called dev, so that name does not tell them apart.
	if build.Version != "dev" {
		h.etag = `"` + build.Version + `"`
	}
	return h
}

// Available returns the names of the programs that are present.
func (h *Handler) Available() []string {
	var present []string
	for _, name := range names {
		if _, err := fs.Stat(h.files, name); err == nil {
			present = append(present, name)
		}
	}
	return present
}

// ServeHTTP answers a GET or HEAD request for Prefix followed by the name of a
// program that is present, and answers 404 for every other address.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	header := w.Header()
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		header.Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	name, below := strings.CutPrefix(r.URL.Path, Prefix)
	if !below || !slices.Contains(names, name) {
		notFound(w, r)
		return
	}
	file, err := http.FS(h.files).Open(name)
	if err != nil {
		notFound(w, r)
		return
	}
	defer file.Close()
	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	header.Set("Cache-Control", "no-cache")
	if h.etag != "" {
		header.Set("ETag", h.etag)
	}
	// The zero time leaves out Last-Modified: the ETag alone names the build.
	http.ServeContent(w, r, name, time.Time{}, file)
}

func notFound(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	http.NotFound(w, r)
}
