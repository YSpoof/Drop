package window

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// dropPage keeps dropped objects as desktopFeed.js does. Its promise dropped
// tells the number of the first batch of a drop.
const dropPage = `<!doctype html><title>Drop</title><body style="margin:0;min-height:100vh"><script>
const batchSize = 500;
const batches = globalThis.dropBatches = new Map();
let lastBatch = Date.now();
let dropped = Promise.withResolvers();
for (const type of ["dragenter", "dragover"]) addEventListener(type, (event) => event.preventDefault());
addEventListener("drop", (event) => {
	event.preventDefault();
	const first = lastBatch + 1;
	const objects = Array.from(event.dataTransfer.files);
	for (let start = 0; start < objects.length; start += batchSize) {
		batches.set(++lastBatch, objects.slice(start, start + batchSize));
	}
	dropped.resolve(String(first));
});
</script>`

// drop drops files and folders onto the page, as from a file manager, and
// returns the number of the batch that the page keeps.
func drop(t *testing.T, r *running, paths ...string) int64 {
	t.Helper()
	for _, kind := range []string{"dragEnter", "dragOver", "drop"} {
		params := map[string]any{
			"type": kind, "x": 100, "y": 100,
			"data": map[string]any{"items": []any{}, "files": paths, "dragOperationsMask": 1},
		}
		if err := r.pipe.call(t.Context(), r.session, "Input.dispatchDragEvent", params, nil); err != nil {
			t.Fatal(err)
		}
	}
	batch, err := strconv.ParseInt(evaluate(t, r, "dropped.promise"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	evaluate(t, r, "dropped = Promise.withResolvers(); ''")
	return batch
}

// newFiles creates empty files with these names in a folder of their own.
func newFiles(t *testing.T, names ...string) []string {
	t.Helper()
	dir := t.TempDir()
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = filepath.Join(dir, name)
		if err := os.WriteFile(paths[i], nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return paths
}

// expectPaths reads a batch and checks its paths.
func (s *shown) expectPaths(t *testing.T, batch int64, want ...string) {
	t.Helper()
	got, err := s.DroppedPaths(t.Context(), batch, len(want))
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("paths %q, %v; want %q", got, err, want)
	}
}

func TestDroppedFilesAndFolderGiveTheirPaths(t *testing.T) {
	s, _ := openReal(t, dropPage, nil)
	files := newFiles(t, "um arquivo.txt", "ação %20+.bin")
	folder := filepath.Dir(newFiles(t, "inside.txt")[0])
	want := append(files, folder)
	batch := drop(t, s.browserOf(t), want...)
	s.expectPaths(t, batch, want...)
	s.expectPaths(t, batch, want...) // the page still holds the batch
	s.end(t)
}

func TestDroppedBatchOf500IsReadWithin5Seconds(t *testing.T) {
	s, _ := openReal(t, dropPage, nil)
	names := make([]string, maxDropped)
	for i := range names {
		names[i] = strconv.Itoa(i) + ".bin"
	}
	files := newFiles(t, names...)
	batch := drop(t, s.browserOf(t), files...)
	start := time.Now()
	paths, err := s.DroppedPaths(t.Context(), batch, maxDropped+100)
	took := time.Since(start)
	t.Logf("%d paths in %v", len(paths), took)
	if err != nil || !slices.Equal(paths, files) {
		t.Errorf("%d paths, %v", len(paths), err)
	}
	if took > 5*time.Second {
		t.Errorf("500 files took %v", took)
	}
	s.end(t)
}

// TestDroppedObjectWithoutAPathIsEmpty also shows that the count of the caller
// rules when it does not match the batch.
func TestDroppedObjectWithoutAPathIsEmpty(t *testing.T) {
	s, _ := openReal(t, dropPage, nil)
	r := s.browserOf(t)
	file := newFiles(t, "normal.txt")[0]
	batch := drop(t, r, file)
	evaluate(t, r, "dropBatches.get("+strconv.FormatInt(batch, 10)+").push(new File(['x'], 'memory.txt'), 'text'); ''")
	s.expectPaths(t, batch, file, "", "")
	s.expectPaths(t, batch, file, "", "", "")
	s.expectPaths(t, batch, file)
	s.expectPaths(t, batch)
	s.end(t)
}

// The caller has to check whether the file is still there.
func TestDroppedPathOfADeletedFileIsStillReturned(t *testing.T) {
	s, _ := openReal(t, dropPage, nil)
	file := newFiles(t, "deleted.txt")[0]
	batch := drop(t, s.browserOf(t), file)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	s.expectPaths(t, batch, file)
	s.end(t)
}

func TestDroppedPathsAreEmptyAfterAReload(t *testing.T) {
	s, server := openReal(t, dropPage, nil)
	r := s.browserOf(t)
	batch := drop(t, r, newFiles(t, "a.txt", "b.txt")...)
	evaluate(t, r, "void location.reload()")
	server.expectLoad(t)
	paths, err := s.DroppedPaths(t.Context(), batch, 2)
	// The new document may not be there yet, so the reason can differ.
	if err == nil || !slices.Equal(paths, []string{"", ""}) {
		t.Errorf("paths %q, %v", paths, err)
	}
	s.end(t)
}

func TestDroppedPathsOfAnUnknownBatchAreEmpty(t *testing.T) {
	s, _ := openReal(t, dropPage, nil)
	for count, want := range map[int]int{-1: 0, 2: 2, maxDropped + 1: maxDropped} {
		paths, err := s.DroppedPaths(t.Context(), 7, count)
		if !errors.Is(err, errNoBatch) || !slices.Equal(paths, make([]string, want)) {
			t.Errorf("count %d: %d paths, %v", count, len(paths), err)
		}
	}
	s.end(t)
}

func TestDroppedObjectsAreReleased(t *testing.T) {
	s, _ := openReal(t, dropPage, nil)
	r := s.browserOf(t)
	batch := drop(t, r, newFiles(t, "a.txt")...)
	number := strconv.FormatInt(batch, 10)
	evaluate(t, r, "globalThis.kept = new WeakRef(dropBatches.get("+number+")[0]); ''")
	if _, err := s.DroppedPaths(t.Context(), batch, 1); err != nil {
		t.Fatal(err)
	}
	evaluate(t, r, "dropBatches.delete("+number+"); ''")
	eventually(t, "the object is collected", func() bool {
		if err := r.pipe.call(t.Context(), r.session, "HeapProfiler.collectGarbage", nil, nil); err != nil {
			t.Fatal(err)
		}
		return evaluate(t, r, "String(kept.deref() === undefined)") == "true"
	})
	s.end(t)
}

func TestDroppedPathsWhileTheBrowserIsStartedAgain(t *testing.T) {
	s, server := openReal(t, dropPage, nil)
	first := s.browserOf(t)
	batch := drop(t, first, newFiles(t, "a.txt")...)
	syscall.Kill(first.process.pid, syscall.SIGKILL)
	s.expect(t, BrowserLost)
	paths, err := s.DroppedPaths(t.Context(), batch, 1)
	if err == nil || !slices.Equal(paths, []string{""}) {
		t.Errorf("paths %q, %v", paths, err)
	}
	server.expectLoad(t)
	s.expect(t, Reopened)
	s.end(t)
	paths, err = s.DroppedPaths(context.Background(), batch, 1)
	if !errors.Is(err, errWindowGone) || !slices.Equal(paths, []string{""}) {
		t.Errorf("after the end: paths %q, %v", paths, err)
	}
}
