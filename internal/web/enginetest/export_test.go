package enginetest

import (
	"context"
	"testing"
)

// What the end-to-end tests, in package enginetest_test, take from
// download_browsers_test.go.

// SavedDownload is a download as the browser itself shows it.
type SavedDownload = saved

// ContextOf returns the context of the browser itself, for its own events and
// commands.
func ContextOf(b *Browser) context.Context { return b.ctx }

// StopWorkers ends the service workers of Chrome at once.
func StopWorkers(t *testing.T, b *Browser) {
	t.Helper()
	(&chromeDownloads{browser: b}).stopWorkers(t)
}

// StopWorkersInFirefox is StopWorkers for Firefox.
func StopWorkersInFirefox(t *testing.T, f *Firefox) {
	t.Helper()
	(&firefoxDownloads{f}).stopWorkers(t)
}

// DownloadsInFirefox returns the downloads that Firefox shows its user, in the
// order of their start. The names are those in its download folder.
func DownloadsInFirefox(t *testing.T, f *Firefox) []SavedDownload {
	t.Helper()
	return (&firefoxDownloads{f}).list(t)
}
