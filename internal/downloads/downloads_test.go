package downloads

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"testing/fstest"

	"drop/internal/build"
)

const secret = "package main"

// cliOnly is a build without the desktop app, with files beside the programs
// that no request may reach.
func cliOnly() fstest.MapFS {
	return fstest.MapFS{
		LinuxCLI:    {Data: []byte("\x7fELF linux cli")},
		WindowsCLI:  {Data: []byte("MZ windows cli")},
		"README.md": {Data: []byte(secret)},
		"main.go":   {Data: []byte(secret)},
	}
}

// request sends one request to h. Headers are pairs of name and value.
func request(h http.Handler, method, target string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func checkHeaders(t *testing.T, w *httptest.ResponseRecorder, want map[string]string) {
	t.Helper()
	for name, value := range want {
		if got := w.Header().Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
}

func checkNotFound(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusNotFound {
		t.Errorf("status %d, want 404", w.Code)
	}
	if bytes.Contains(w.Body.Bytes(), []byte(secret)) {
		t.Errorf("the body holds a file: %q", w.Body)
	}
	checkHeaders(t, w, map[string]string{
		"Cache-Control":       "no-store",
		"Content-Disposition": "",
		"ETag":                "",
	})
}

func setVersion(t *testing.T, version string) {
	old := build.Version
	build.Version = version
	t.Cleanup(func() { build.Version = old })
}

func TestDownloadOfTheCLI(t *testing.T) {
	setVersion(t, "abc123")
	files := cliOnly()
	w := request(New(files), http.MethodGet, "/downloads/Drop-cli-win_x64.exe")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", w.Code)
	}
	if want := files[WindowsCLI].Data; !bytes.Equal(w.Body.Bytes(), want) {
		t.Errorf("body %q, want %q", w.Body, want)
	}
	checkHeaders(t, w, map[string]string{
		"Content-Type":        "application/octet-stream",
		"Content-Disposition": `attachment; filename="Drop-cli-win_x64.exe"`,
		"Content-Length":      strconv.Itoa(len(files[WindowsCLI].Data)),
		"ETag":                `"abc123"`,
		"Cache-Control":       "no-cache",
		"Accept-Ranges":       "bytes",
	})
}

func TestNewRelease(t *testing.T) {
	const target = "/downloads/" + LinuxCLI
	setVersion(t, "old")
	before := New(fstest.MapFS{LinuxCLI: {Data: []byte("old binary")}})
	etag := request(before, http.MethodGet, target).Header().Get("ETag")

	if w := request(before, http.MethodGet, target, "If-None-Match", etag); w.Code != http.StatusNotModified {
		t.Errorf("same release: status %d, want 304", w.Code)
	}
	build.Version = "new"
	after := New(fstest.MapFS{LinuxCLI: {Data: []byte("new binary")}})
	w := request(after, http.MethodGet, target, "If-None-Match", etag)
	if w.Code != http.StatusOK || w.Body.String() != "new binary" {
		t.Errorf("new release: %d %q, want 200 %q", w.Code, w.Body, "new binary")
	}
}

// Two local builds have the same name, so neither a 304 nor a part of the file may
// follow from it.
func TestLocalBuildHasNoETag(t *testing.T) {
	setVersion(t, "dev")
	h := New(fstest.MapFS{LinuxCLI: {Data: []byte("new binary")}})
	for _, headers := range [][]string{
		nil,
		{"If-None-Match", `"dev"`},
		{"Range", "bytes=4-", "If-Range", `"dev"`},
	} {
		w := request(h, http.MethodGet, Prefix+LinuxCLI, headers...)
		if w.Code != http.StatusOK || w.Body.String() != "new binary" || w.Header().Values("ETag") != nil {
			t.Errorf("%q: %d %q, ETag %q", headers, w.Code, w.Body, w.Header().Values("ETag"))
		}
	}
}

func TestDesktopAppNotBuiltYet(t *testing.T) {
	h := New(cliOnly())
	for _, name := range []string{LinuxApp, WindowsApp} {
		t.Run(name, func(t *testing.T) {
			checkNotFound(t, request(h, http.MethodGet, Prefix+name))
			checkNotFound(t, request(h, http.MethodHead, Prefix+name))
		})
	}
}

func TestOtherFile(t *testing.T) {
	h := New(cliOnly())
	for _, target := range []string{"/downloads/README.md", "/downloads/../main.go", "/downloads/main.go", "/downloads/"} {
		t.Run(target, func(t *testing.T) {
			checkNotFound(t, request(h, http.MethodGet, target))
		})
	}
}

func TestPathTricks(t *testing.T) {
	h := New(cliOnly())
	for _, target := range []string{
		"/downloads/%2e%2e/main.go",
		"/downloads/..%2Fmain.go",
		"/downloads/x/../" + LinuxCLI,
		"/downloads/x%2F..%2F" + LinuxCLI,
		"/downloads/./" + LinuxCLI,
		"/downloads//" + LinuxCLI,
		"/downloads/%2F" + LinuxCLI,
		"/downloads/" + LinuxCLI + "/",
		"/downloads/" + LinuxCLI + "%2F",
		"/downloads/" + LinuxCLI + "%00",
		"/downloads/drop-cli-linux_x64",
		"/downloads/DROP-CLI-LINUX_X64",
		"/downloads/Drop-cli-win_x64.EXE",
		"/Downloads/" + LinuxCLI,
		"/downloads",
		"/" + LinuxCLI,
	} {
		t.Run(target, func(t *testing.T) {
			checkNotFound(t, request(h, http.MethodGet, target))
		})
	}
}

func TestContinuedDownload(t *testing.T) {
	content := append(bytes.Repeat([]byte{'a'}, 1_000_000), "the end"...)
	h := New(fstest.MapFS{LinuxCLI: {Data: content}})
	w := request(h, http.MethodGet, Prefix+LinuxCLI, "Range", "bytes=1000000-")
	if w.Code != http.StatusPartialContent || w.Body.String() != "the end" {
		t.Errorf("%d %q, want 206 %q", w.Code, w.Body, "the end")
	}
	checkHeaders(t, w, map[string]string{
		"Content-Range":  "bytes 1000000-1000006/1000007",
		"Content-Length": "7",
		"Content-Type":   "application/octet-stream",
	})
}

func TestRangeOutsideTheFile(t *testing.T) {
	h := New(cliOnly())
	w := request(h, http.MethodGet, Prefix+LinuxCLI, "Range", "bytes=1000-")
	if w.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("status %d, want 416", w.Code)
	}
	checkHeaders(t, w, map[string]string{"Content-Range": "bytes */14"})
}

func TestReleaseChangedInBetween(t *testing.T) {
	setVersion(t, "new")
	h := New(cliOnly())
	want := string(cliOnly()[LinuxCLI].Data)
	w := request(h, http.MethodGet, Prefix+LinuxCLI, "Range", "bytes=5-", "If-Range", `"old"`)
	if w.Code != http.StatusOK || w.Body.String() != want {
		t.Errorf("old ETag: %d %q, want 200 %q", w.Code, w.Body, want)
	}
	w = request(h, http.MethodGet, Prefix+LinuxCLI, "Range", "bytes=5-", "If-Range", `"new"`)
	if w.Code != http.StatusPartialContent || w.Body.String() != want[5:] {
		t.Errorf("same ETag: %d %q, want 206 %q", w.Code, w.Body, want[5:])
	}
}

func TestHead(t *testing.T) {
	files := cliOnly()
	w := request(New(files), http.MethodHead, Prefix+LinuxCLI)
	if w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Errorf("%d with %d bytes, want 200 with none", w.Code, w.Body.Len())
	}
	checkHeaders(t, w, map[string]string{
		"Content-Length":      strconv.Itoa(len(files[LinuxCLI].Data)),
		"Content-Disposition": `attachment; filename="Drop-cli-linux_x64"`,
	})
}

func TestWrongMethod(t *testing.T) {
	h := New(cliOnly())
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodOptions} {
		t.Run(method, func(t *testing.T) {
			w := request(h, method, Prefix+LinuxCLI)
			if w.Code != http.StatusMethodNotAllowed {
				t.Errorf("status %d, want 405", w.Code)
			}
			checkHeaders(t, w, map[string]string{"Allow": "GET, HEAD", "Content-Disposition": ""})
		})
	}
}

func TestAvailable(t *testing.T) {
	tests := []struct {
		name  string
		files fstest.MapFS
		want  []string
	}{
		{"none", fstest.MapFS{"README.md": {}}, nil},
		{"command-line clients", cliOnly(), []string{LinuxCLI, WindowsCLI}},
		{
			"all",
			fstest.MapFS{LinuxApp: {}, WindowsApp: {}, LinuxCLI: {}, WindowsCLI: {}},
			[]string{LinuxApp, WindowsApp, LinuxCLI, WindowsCLI},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := New(tt.files).Available(); !slices.Equal(got, tt.want) {
				t.Errorf("Available = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEmbeddedFiles(t *testing.T) {
	h := New(nil)
	checkNotFound(t, request(h, http.MethodGet, Prefix+"README.md"))
	if present := h.Available(); len(present) > 0 {
		t.Skipf("programs are built into files/: %q", present)
	}
	for _, name := range names {
		checkNotFound(t, request(h, http.MethodGet, Prefix+name))
	}
}
