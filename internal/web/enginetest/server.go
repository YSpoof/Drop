// Package enginetest tests the browser engine from Go: it serves the modules of
// internal/web/assets and drives them in headless Chrome.
//
// The tests of the engine lie in this directory as package enginetest_test;
// their test modules and pages lie in testdata. Every test that needs a server
// or a browser is skipped unless DROP_WEB_TESTS=1 is set.
package enginetest

import (
	"embed"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"testing"
)

// AssetPath is the path of one build on the test server, with the build
// identifier in it as in production. Below it, js/ holds the engine modules,
// ui/ the interface modules, test/ the testdata of the running test and
// harness/ the unit page. So a test module imports "../js/name.js" and
// "../harness/assert.js".
const AssetPath = "/assets/testbuild/"

//go:embed harness
var harness embed.FS

// vectors maps the names below /vectors/ to the shared example files.
var vectors = map[string]string{
	"signaling.json": "internal/signaling/testdata/messages.json",
	"transfer.json":  "internal/transfer/testdata/messages.json",
	"names.json":     "internal/transfer/testdata/names.json",
	"signals.json":   "internal/rtc/testdata/signals.json",
}

var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".json": "application/json",
}

// Server is the test server. It listens on 127.0.0.1, which a browser treats as
// a secure context.
type Server struct {
	// URL is the origin of the server, without a slash at the end.
	URL string
	mux *http.ServeMux
}

// NewServer starts a test server that is closed at the end of the test.
func NewServer(t testing.TB) *Server {
	t.Helper()
	skipWithoutWeb(t)
	root := moduleRoot(t)
	mux := http.NewServeMux()
	// The whole folder, as in production. A test that adds a handler for a path
	// below it, such as ui/, replaces that part.
	assets := os.DirFS(filepath.Join(root, "internal/web/assets"))
	mux.Handle(AssetPath, http.StripPrefix(AssetPath, http.FileServerFS(assets)))
	mux.Handle(AssetPath+"test/", http.StripPrefix(AssetPath+"test/", http.FileServerFS(os.DirFS("testdata"))))
	mux.Handle(AssetPath+"harness/", http.StripPrefix(AssetPath, http.FileServerFS(harness)))
	// The scripts of the service worker, below the address that they import each
	// other from. A test adds serviceWorkerBuild.js, which the web app makes.
	worker := http.StripPrefix("/worker/", http.FileServerFS(os.DirFS(filepath.Join(root, "internal/web/worker"))))
	mux.HandleFunc("/worker/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Service-Worker-Allowed", "/")
		worker.ServeHTTP(w, r)
	})
	for name, file := range vectors {
		mux.HandleFunc("/vectors/"+name, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFile(w, r, filepath.Join(root, file))
		})
	}
	// Chrome asks for it on its own, and a missing one is a failed request.
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		// The types of the system's mime.types must not decide this.
		if contentType, ok := contentTypes[path.Ext(r.URL.Path)]; ok {
			w.Header().Set("Content-Type", contentType)
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return &Server{URL: server.URL, mux: mux}
}

// Handle adds a handler, such as the signaling server or a stand-in for another
// service.
func (s *Server) Handle(pattern string, handler http.Handler) {
	s.mux.Handle(pattern, handler)
}

func skipWithoutWeb(t testing.TB) {
	t.Helper()
	if os.Getenv("DROP_WEB_TESTS") != "1" {
		t.Skip("browser tests run with make test-web (DROP_WEB_TESTS=1)")
	}
}

// moduleRoot returns the closest directory above the package of the test that
// holds go.mod.
func moduleRoot(t testing.TB) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		if dir == filepath.Dir(dir) {
			t.Fatal("no go.mod above the test directory")
		}
		dir = filepath.Dir(dir)
	}
}
