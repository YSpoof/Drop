package assets

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/yspoof/templstack/ui"
)

const immutable = "public, max-age=31536000, immutable"

func get(t *testing.T, set http.Handler, address string) *http.Response {
	t.Helper()
	recorder := httptest.NewRecorder()
	set.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, address, nil))
	return recorder.Result()
}

func TestEveryFileIsVersioned(t *testing.T) {
	types := map[string]string{
		".js":    "text/javascript",
		".css":   "text/css",
		".svg":   "image/svg+xml",
		".png":   "image/png",
		".webp":  "image/webp",
		".woff2": "font/woff2",
		".txt":   "text/plain",
	}
	err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		answer := get(t, Static, Static.URL(name))
		if answer.StatusCode != http.StatusOK || answer.Header.Get("Cache-Control") != immutable {
			t.Errorf("%s: %d, Cache-Control %q", name, answer.StatusCode, answer.Header.Get("Cache-Control"))
		}
		want, known := types[path.Ext(name)]
		if got := answer.Header.Get("Content-Type"); !known || !strings.HasPrefix(got, want) {
			t.Errorf("%s: Content-Type %q, want %q", name, got, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Two builds that differ in one file: what a module names by a relative path is
// the file of its own build, and the other build does not have it.
func TestBuildsDoNotMix(t *testing.T) {
	build := func(worker string) *ui.FileSet {
		return ui.Files(Path, fstest.MapFS{
			"ui/web.js":         {Data: []byte(`import "../js/feed.js";`)},
			"js/feed.js":        {Data: []byte(`new Worker(new URL("./storeWorker.js", import.meta.url));`)},
			"js/storeWorker.js": {Data: []byte(worker)},
		})
	}
	older, newer := build("older"), build("newer")
	resolve := func(base, reference string) string {
		address, err := url.Parse(base)
		if err != nil {
			t.Fatal(err)
		}
		address, err = address.Parse(reference)
		if err != nil {
			t.Fatal(err)
		}
		return address.String()
	}

	feed := resolve(older.URL("ui/web.js"), "../js/feed.js")
	worker := resolve(feed, "./storeWorker.js")
	if feed != older.URL("js/feed.js") || worker != older.URL("js/storeWorker.js") {
		t.Errorf("relative addresses leave the build: %s, %s", feed, worker)
	}
	if feed == newer.URL("js/feed.js") {
		t.Error("an unchanged file keeps its address although another file changed")
	}
	for _, address := range []string{feed, worker} {
		if answer := get(t, older, address); answer.StatusCode != http.StatusOK || answer.Header.Get("Cache-Control") != immutable {
			t.Errorf("own build, %s: %d, %q", address, answer.StatusCode, answer.Header.Get("Cache-Control"))
		}
		if answer := get(t, newer, address); answer.StatusCode != http.StatusNotFound || answer.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("other build, %s: %d, %q", address, answer.StatusCode, answer.Header.Get("Cache-Control"))
		}
	}
}
