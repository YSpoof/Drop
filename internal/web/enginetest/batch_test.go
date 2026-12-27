package enginetest_test

import (
	"os"
	"path/filepath"
	"testing"

	"drop/internal/web/enginetest"
)

func TestBatch(t *testing.T) {
	enginetest.Unit(t, "batch_test.js")
}

// The zip of one pull, read by another implementation of the format.
func TestBatchZip(t *testing.T) {
	made := enginetest.Eval[streamedZip](t, openZipStream(t),
		`import("../test/batchPulls.js").then((m) => m.pullZip())`)
	path := filepath.Join(t.TempDir(), "photos.zip")
	if err := os.WriteFile(path, made.Zip, 0o600); err != nil {
		t.Fatal(err)
	}
	checkZip(t, path, made.savedZip)
	checkDescriptors(t, made)
}
