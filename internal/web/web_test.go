package web

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yspoof/templstack/ui/uitest"

	"drop/internal/text"
	"drop/internal/web/assets"
)

func TestPage(t *testing.T) {
	page := uitest.New(t, New(Config{})).Get("/")
	if page.Status != http.StatusOK {
		t.Fatalf("status %d", page.Status)
	}
	for _, want := range []string{
		`<html lang="pt-BR"`,
		"<title>" + text.AppName + "</title>",
		`src="` + assets.Static.URL("ui/web.js") + `"`,
		`href="` + assets.Static.URL("media/font.css") + `"`,
		`id="trays"`,
		`<template id="fileRow">`,
	} {
		if !strings.Contains(page.Body, want) {
			t.Errorf("the page has no %s", want)
		}
	}
}

// Received files go to the downloads folder by themselves, so nothing in the page or
// in the words of its scripts speaks of saving them or of copies in the browser.
func TestNoWordsOfStoredCopies(t *testing.T) {
	sources := map[string]string{}
	for name, entry := range map[string]string{"web app": "", "desktop app": assets.Static.URL("ui/desktop.js")} {
		sources[name] = uitest.New(t, New(Config{Entry: entry})).Get("/").Body
	}
	scripts, err := filepath.Glob("assets/ui/*.js")
	if err != nil || len(scripts) == 0 {
		t.Fatal("no scripts", err)
	}
	for _, name := range scripts {
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		sources[name] = string(source)
	}
	for name, source := range sources {
		for _, gone := range []string{
			"Salvar de novo", "Salvar todos", "toca em Salvar", "não foi salvo", "não foram salvos", "não aceita compartilhar",
			"navegador Safari", "guardar os arquivos", "saveAgain", "saveAll", "saveByTap", "copyState", "nsaved",
		} {
			if strings.Contains(source, gone) {
				t.Errorf("%s still has %q", name, gone)
			}
		}
	}
	if !strings.Contains(sources["web app"], text.ActionDownloadAgain) {
		t.Errorf("the page has no %q", text.ActionDownloadAgain)
	}
}

func TestUnknownAddress(t *testing.T) {
	client := uitest.New(t, New(Config{}))
	page := client.Get("/abc")
	if page.Status != http.StatusNotFound || page.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("status %d, Cache-Control %q", page.Status, page.Header.Get("Cache-Control"))
	}
	body := page.Clean()
	for _, want := range []string{`<html lang="pt-BR"`, text.WebProblem(http.StatusNotFound), text.WebHome, `href="/"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the error page has no %s", want)
		}
	}
	if strings.Contains(body, `id="trays"`) {
		t.Error("the error page is the app")
	}
}

// A script asks with Accept: */* and gets no page.
func TestMissingScript(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/old/app.js", nil)
	r.Header.Set("Accept", "*/*")
	answer := uitest.New(t, New(Config{})).Do(r)
	if answer.Status != http.StatusNotFound || strings.Contains(answer.Body, "<html") {
		t.Errorf("status %d, body %q", answer.Status, answer.Body)
	}
}

// Covers the page of a configuration with everything off, and "Web manifest"
// and "Link preview" for the head of the page.
func TestSwitches(t *testing.T) {
	link := `<link rel="manifest" href="/manifest.json"`
	off := uitest.New(t, New(Config{}))
	page := off.Get("/").Body
	for _, unwanted := range []string{"manifest", "google", "analytics", "data-templstack-worker", "service-worker", "Drop-"} {
		if strings.Contains(page, unwanted) {
			t.Errorf("the page with everything off names %s", unwanted)
		}
	}
	if answer := off.Get("/manifest.json"); answer.Status != http.StatusNotFound {
		t.Errorf("manifest that is off: status %d", answer.Status)
	}
	if !strings.Contains(uitest.New(t, New(Config{Manifest: true})).Get("/").Body, link) {
		t.Errorf("the page has no %s", link)
	}
}

func TestEntry(t *testing.T) {
	page := uitest.New(t, New(Config{Entry: "/other/entry.js"})).Get("/").Body
	if !strings.Contains(page, `src="/other/entry.js"`) || strings.Contains(page, "ui/web.js") {
		t.Error("the page does not load the entry of the configuration alone")
	}
}

// Covers "Old link" of the requirement "Addresses of v1".
func TestAddressesOfV1(t *testing.T) {
	client := uitest.New(t, New(Config{}))
	for _, address := range []string{"/share", "/share/", "/share?code=0312", "/share/?hostid=abc&code=0312"} {
		answer := client.Get(address)
		if answer.Status != http.StatusFound || answer.Header.Get("Location") != "/" || answer.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d to %q, Cache-Control %q", address, answer.Status, answer.Header.Get("Location"), answer.Header.Get("Cache-Control"))
		}
	}
	if answer := client.Get("/share/x"); answer.Status != http.StatusNotFound {
		t.Errorf("/share/x: status %d", answer.Status)
	}
}

// Covers "Download addresses of the service worker", in every configuration.
func TestDownloadAddressThatPassedTheWorker(t *testing.T) {
	for _, cfg := range []Config{{}, {Manifest: true, ServiceWorker: true}} {
		for _, path := range []string{"/__download__/abc", "/__download__/", "/__download__/a/b.html"} {
			answer := uitest.New(t, New(cfg)).Get(path)
			if answer.Status != http.StatusNotFound || answer.Header.Get("Cache-Control") != "no-store" {
				t.Errorf("%s: %d, %q", path, answer.Status, answer.Header.Get("Cache-Control"))
			}
			if strings.Contains(answer.Body, "<html") || answer.Header.Get("Content-Disposition") != "" {
				t.Errorf("%s: answered with a page or a file: %.80q", path, answer.Body)
			}
		}
	}
}

// Covers an open page of v1 of the requirement "Addresses of v1", which asks for
// the version of the site in every configuration.
func TestVersionForV1(t *testing.T) {
	for _, cfg := range []Config{{}, {Manifest: true, ServiceWorker: true}} {
		answer := uitest.New(t, New(cfg)).Get("/_app/version.json")
		if answer.Status != http.StatusOK || answer.Header.Get("Cache-Control") != "no-store" || answer.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%d, %q, %q", answer.Status, answer.Header.Get("Cache-Control"), answer.Header.Get("Content-Type"))
		}
		var body struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal([]byte(answer.Body), &body); err != nil || body.Version != "v2" {
			t.Errorf("body %q: %v", answer.Body, err)
		}
	}
}

// Covers "Files that must stay current" for the files that exist.
func TestFixedFiles(t *testing.T) {
	client := uitest.New(t, New(Config{Manifest: true, ServiceWorker: true}))
	for address, contentType := range map[string]string{
		"/service-worker.js":                 "text/javascript; charset=utf-8",
		"/_templstack/serviceWorker.js":      "text/javascript; charset=utf-8",
		"/_templstack/serviceWorkerBuild.js": "text/javascript; charset=utf-8",
		"/manifest.json":                     "application/manifest+json",
		"/robots.txt":                        "text/plain; charset=utf-8",
	} {
		answer := client.Get(address)
		if answer.Status != http.StatusOK || answer.Header.Get("Cache-Control") != "no-cache" || answer.Header.Get("Content-Type") != contentType {
			t.Errorf("%s: %d, %q, %q", address, answer.Status, answer.Header.Get("Cache-Control"), answer.Header.Get("Content-Type"))
		}
	}
	if body := client.Get("/robots.txt").Body; body != "User-agent: *\nDisallow:\n" {
		t.Errorf("robots.txt %q", body)
	}
}

// Covers "Link in a messenger": the preview is complete without a script and
// holds no code.
func TestLinkPreview(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/?c=4821", nil)
	r.Host = "drop.example"
	r.Header.Set("X-Forwarded-Proto", "https")
	w := httptest.NewRecorder()
	h := New(Config{Manifest: true})
	h.ServeHTTP(w, r)
	page := w.Body.String()
	image := assets.Static.URL("media/preview.webp")
	for _, want := range []string{
		"<title>Drop</title>",
		`<meta name="description" content="` + text.WebDescription + `"`,
		`<meta property="og:title" content="Drop"`,
		`<meta property="og:description" content="` + text.WebDescription + `"`,
		`<meta property="og:image" content="https://drop.example` + image + `"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %s", want)
		}
	}
	head, _, _ := strings.Cut(page, "</head>")
	if strings.Contains(head, "4821") {
		t.Error("the head holds the code")
	}
	if answer := uitest.New(t, h).Get(image); answer.Status != http.StatusOK || answer.Header.Get("Content-Type") != "image/webp" {
		t.Errorf("preview image: %d, %q", answer.Status, answer.Header.Get("Content-Type"))
	}
}

// The desktop app imports this package and must not carry the client programs.
func TestImports(t *testing.T) {
	deps, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	packages := strings.Fields(string(deps))
	if !slices.Contains(packages, "drop/internal/web/assets") {
		t.Fatalf("unexpected list: %q", packages)
	}
	if slices.Contains(packages, "drop/internal/downloads") {
		t.Error("internal/web imports internal/downloads")
	}
}
