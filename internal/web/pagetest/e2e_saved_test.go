package pagetest

import (
	"archive/zip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

// The downloads of the browser in the end-to-end tests.

const (
	// downloadPrefix begins the addresses that the service worker answers.
	downloadPrefix = "/__download__/"
	// memoryPrefix begins those of files that the page itself held.
	memoryPrefix = "blob:"
)

// begunDownload is a download that the browser has begun.
type begunDownload struct{ id, name, address string }

// watchDownloads keeps the downloads that begin.
func (p *livePage) watchDownloads() {
	p.t.Helper()
	err := chromedp.ListenBrowser(p.Context(), func(ev any) {
		if ev, ok := ev.(*browser.EventDownloadWillBegin); ok {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.begun = append(p.begun, begunDownload{ev.GUID, ev.SuggestedFilename, ev.URL})
		}
	})
	if err != nil {
		p.t.Fatal(err)
	}
}

// waitBegun waits until the browser has begun so many downloads of a name, and
// returns the last one.
func (p *livePage) waitBegun(name string, count int) begunDownload {
	p.t.Helper()
	var last begunDownload
	p.waitUntil(func() (string, bool) {
		p.mu.Lock()
		defer p.mu.Unlock()
		found := 0
		for _, each := range p.begun {
			if each.name == name {
				found++
				last = each
			}
		}
		return "", found >= count
	}, "the download of "+name)
	return last
}

// cancelInBrowser is the user who cancels the last download of a name in the list
// of the browser.
func (p *livePage) cancelInBrowser(name string, count int) {
	p.t.Helper()
	params := browser.CancelDownloadParams{GUID: p.waitBegun(name, count).id}
	if _, err := chromedp.CallBrowser(p.Context(), browser.CancelDownload, params); err != nil {
		p.t.Fatal(err)
	}
}

// finished waits for the next finished download, which came through the service
// worker, or from the memory of a page without one.
func (p *livePage) finished() enginetest.Download {
	p.t.Helper()
	got := p.browser.Download(p.t)
	id := filepath.Base(got.Path)
	p.taken = append(p.taken, id)
	want := p.site.url + downloadPrefix
	if p.inMemory {
		want = memoryPrefix
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.ContainsFunc(p.begun, func(each begunDownload) bool {
		return each.id == id && strings.HasPrefix(each.address, want)
	}) {
		p.t.Errorf("%s did not come from %s: %+v", got.Name, want, p.begun)
	}
	return got
}

// saved waits for a download of the browser with this name and the content of a
// file.
func (p *livePage) saved(name, content string) {
	p.t.Helper()
	got := p.finished()
	if got.Name != name {
		p.t.Errorf("the browser saved %q, want %q", got.Name, name)
	}
	wantSame(p.t, got.Path, content)
}

// savedZip waits for a download that is a zip of files below dir, with these
// names, and returns the name of the zip.
func (p *livePage) savedZip(dir string, names ...string) string {
	p.t.Helper()
	got := p.finished()
	wantZip(p.t, got.Path, dir, names...)
	return got.Name
}

// wantZip wants a zip with exactly these files, which have the content of those
// below dir.
func wantZip(t *testing.T, path, dir string, names ...string) {
	t.Helper()
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	defer archive.Close()
	var entries []string
	for _, entry := range archive.File {
		entries = append(entries, entry.Name)
		if !slices.Contains(names, entry.Name) {
			continue
		}
		content, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		if hashOf(t, content) != hashOfFile(t, filepath.Join(dir, filepath.FromSlash(entry.Name))) {
			t.Errorf("%s in the zip has another content", entry.Name)
		}
		content.Close()
	}
	slices.Sort(entries)
	if !slices.Equal(entries, slices.Sorted(slices.Values(names))) {
		t.Errorf("the zip holds %q, want %q", entries, names)
	}
}

// waitCut waits until the browser has ended a download early. Everything else
// that went wrong in the browser fails the test.
func (p *livePage) waitCut(name string) {
	p.t.Helper()
	isCut := false
	p.waitUntil(func() (string, bool) {
		for _, problem := range p.browser.Problems() {
			if problem == "download canceled: "+name && !isCut {
				isCut = true
			} else {
				p.t.Error(problem)
			}
		}
		return "", isCut
	}, "the end of the download of "+name)
}

// wantOnlySaved waits until the download folder holds the finished downloads that
// the test looked at, and nothing else, such as a part of a cut one.
func (p *livePage) wantOnlySaved() {
	p.t.Helper()
	want := slices.Sorted(slices.Values(p.taken))
	p.waitUntil(func() (string, bool) {
		entries, err := os.ReadDir(p.folder)
		if err != nil {
			p.t.Fatal(err)
		}
		var found []string
		for _, entry := range entries {
			found = append(found, entry.Name())
		}
		return strings.Join(found, ", "), slices.Equal(found, want)
	}, "the download folder with "+strings.Join(want, ", "))
}
