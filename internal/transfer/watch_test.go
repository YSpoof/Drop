package transfer

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// watchRun drives a Watcher with a fake clock and hand-made ticks.
type watchRun struct {
	t       *testing.T
	w       *Watcher
	ticks   chan time.Time
	elapsed atomic.Int64
	events  chan WatchEvent
}

func startWatch(t *testing.T, path string) *watchRun {
	t.Helper()
	r := &watchRun{t: t, ticks: make(chan time.Time), events: make(chan WatchEvent, 1000)}
	w, err := NewWatcher(WatcherConfig{
		Path:   path,
		Report: func(e WatchEvent) { r.events <- e },
		Now:    func() time.Time { return time.Unix(0, r.elapsed.Load()) },
		Ticks:  r.ticks,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	r.w = w
	return r
}

// tick returns when the watcher has finished one tick: it takes the second one
// only after that.
func (r *watchRun) tick() {
	r.ticks <- time.Time{}
	r.ticks <- time.Time{}
}

// pass moves the clock forward, with the ticks on the way.
func (r *watchRun) pass(d time.Duration) {
	for d > 0 {
		step := min(d, watchTick)
		r.elapsed.Add(int64(step))
		r.tick()
		d -= step
	}
}

// notice gives the system time to deliver its events and lets one tick see them.
func (r *watchRun) notice() {
	time.Sleep(50 * time.Millisecond)
	r.tick()
}

func (r *watchRun) reports() []string {
	var got []string
	for {
		select {
		case e := <-r.events:
			got = append(got, describe(e))
		default:
			return got
		}
	}
}

func describe(e WatchEvent) string {
	switch e.Kind {
	case WatchSettled:
		return fmt.Sprintf("settled %s %d", e.Name, e.Size)
	case WatchChanged:
		return "changed " + e.Name
	case WatchRemoved:
		return "removed " + e.Name
	case WatchFailed:
		return "failed " + e.Name
	}
	return fmt.Sprintf("kind %d %s", e.Kind, e.Name)
}

// expect lets time pass until as many reports as wanted arrived, and compares
// them without regard to their order.
func (r *watchRun) expect(want ...string) {
	r.t.Helper()
	var got []string
	for deadline := time.Now().Add(5 * time.Second); len(got) < len(want) && time.Now().Before(deadline); {
		r.pass(watchTick)
		got = append(got, r.reports()...)
		time.Sleep(time.Millisecond)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		r.t.Fatalf("reports %q, want %q", got, want)
	}
}

// quiet checks that nothing more is reported.
func (r *watchRun) quiet() {
	r.t.Helper()
	r.notice()
	r.pass(3 * settleTime)
	if got := r.reports(); len(got) != 0 {
		r.t.Fatalf("unexpected reports %q", got)
	}
}

// tree creates the files below a new folder "photos" and returns its path. Each
// file holds its own relative name.
func tree(t *testing.T, names ...string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "photos")
	mkdir(t, root)
	for _, name := range names {
		write(t, filepath.Join(root, name), name)
	}
	return root
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symbolic links:", err)
	}
}

// Scenarios "Existing content" and "Hidden entries and links".
func TestWatchFirstScan(t *testing.T) {
	root := tree(t, "a.jpg", "trip/b.jpg", "trip/deep/c.jpg", ".env", ".git/config", "trip/.thumbs/t")
	outside := t.TempDir()
	write(t, filepath.Join(outside, "secret"), "secret")
	symlink(t, filepath.Join(root, "a.jpg"), filepath.Join(root, "latest"))
	symlink(t, outside, filepath.Join(root, "elsewhere"))
	socket, err := net.Listen("unix", filepath.Join(root, "socket"))
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()

	r := startWatch(t, root)
	r.tick()
	r.pass(settleTime - time.Millisecond)
	if got := r.reports(); len(got) != 0 {
		t.Fatalf("reported before the settle time: %q", got)
	}
	r.expect("settled photos/a.jpg 5", "settled photos/trip/b.jpg 10", "settled photos/trip/deep/c.jpg 15")
	write(t, filepath.Join(root, ".later"), "x")
	symlink(t, outside, filepath.Join(root, "later-link"))
	r.quiet()
}

// Scenario "Hidden entries and links": the chosen folder is exempt from the dot
// rule and may be a symbolic link.
func TestWatchChosenPathIsDottedLink(t *testing.T) {
	target := tree(t, "a.jpg")
	link := filepath.Join(t.TempDir(), ".album")
	symlink(t, target, link)

	r := startWatch(t, link)
	r.expect("settled .album/a.jpg 5")
}

// Scenario "Long copy": there is no upper limit, and the file is reported once
// with its final size.
func TestWatchLongCopy(t *testing.T) {
	root := tree(t)
	r := startWatch(t, root)
	r.tick()

	path := filepath.Join(root, "movie")
	content := "x"
	write(t, path, content)
	r.notice()
	for range 80 { // 60 seconds
		r.pass(750 * time.Millisecond)
		content += "x"
		write(t, path, content)
		r.tick()
	}
	r.pass(settleTime - time.Millisecond)
	if got := r.reports(); len(got) != 0 {
		t.Fatalf("reported while still changing: %q", got)
	}
	r.pass(time.Millisecond)

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-r.events:
		if describe(e) != "settled photos/movie 81" || e.Path != resolved || !e.ModTime.Equal(info.ModTime()) {
			t.Fatalf("event %+v", e)
		}
	default:
		t.Fatal("not reported after the settle time")
	}
	r.quiet()
}

// Scenarios "Edited after the offer" and "Edited after it was sent".
func TestWatchChangedFile(t *testing.T) {
	root := tree(t, "a.jpg")
	path := filepath.Join(root, "a.jpg")
	r := startWatch(t, root)
	r.expect("settled photos/a.jpg 5")

	// An event without a new size or time reports nothing.
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	r.quiet()

	write(t, path, "longer content")
	r.notice()
	if got := r.reports(); !slices.Equal(got, []string{"changed photos/a.jpg"}) {
		t.Fatalf("reports %q", got)
	}
	r.expect("settled photos/a.jpg 14")

	// Same size, other time.
	old := time.Date(2019, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	r.expect("changed photos/a.jpg", "settled photos/a.jpg 14")
	r.quiet()
}

// Scenario "Removed file", and a renamed file and a removed subfolder.
func TestWatchRemovedAndRenamed(t *testing.T) {
	root := tree(t, "a", "b", "sub/c", "sub/deep/d")
	r := startWatch(t, root)
	r.expect("settled photos/a 1", "settled photos/b 1", "settled photos/sub/c 5", "settled photos/sub/deep/d 10")

	remove(t, filepath.Join(root, "a"))
	r.expect("removed photos/a")
	rename(t, filepath.Join(root, "b"), filepath.Join(root, "B"))
	r.expect("removed photos/b", "settled photos/B 1")
	remove(t, filepath.Join(root, "sub"))
	r.expect("removed photos/sub/c", "removed photos/sub/deep/d")
	r.quiet()

	// A folder with the name of a removed one is watched again.
	write(t, filepath.Join(root, "sub/e"), "e")
	r.expect("settled photos/sub/e 1")
}

// Scenario "New subfolder": files created before the folder is watched are
// found too.
func TestWatchNewSubfolder(t *testing.T) {
	root := tree(t)
	r := startWatch(t, root)
	r.tick()

	write(t, filepath.Join(root, "new/c.jpg"), "c")
	write(t, filepath.Join(root, "new/nested/d.jpg"), "dd")
	r.expect("settled photos/new/c.jpg 1", "settled photos/new/nested/d.jpg 2")
	write(t, filepath.Join(root, "new/nested/e.jpg"), "eee")
	r.expect("settled photos/new/nested/e.jpg 3")
	r.quiet()
}

// Scenarios "New subfolder" and "Removed file" for moves into, out of and
// inside the folder.
func TestWatchMoves(t *testing.T) {
	root := tree(t)
	outside := t.TempDir()
	write(t, filepath.Join(outside, "file"), "f")
	write(t, filepath.Join(outside, "dir/sub/g"), "gg")
	r := startWatch(t, root)
	r.tick()

	rename(t, filepath.Join(outside, "file"), filepath.Join(root, "file"))
	rename(t, filepath.Join(outside, "dir"), filepath.Join(root, "dir"))
	r.expect("settled photos/file 1", "settled photos/dir/sub/g 2")

	rename(t, filepath.Join(root, "dir"), filepath.Join(root, "renamed"))
	r.expect("removed photos/dir/sub/g", "settled photos/renamed/sub/g 2")
	write(t, filepath.Join(root, "renamed/sub/h"), "h")
	r.expect("settled photos/renamed/sub/h 1")

	rename(t, filepath.Join(root, "file"), filepath.Join(outside, "file"))
	r.expect("removed photos/file")
	rename(t, filepath.Join(root, "renamed"), filepath.Join(outside, "dir"))
	r.expect("removed photos/renamed/sub/g", "removed photos/renamed/sub/h")
	write(t, filepath.Join(outside, "dir/sub/i"), "i")
	r.quiet()
}

// Scenario "Removed file" for the added folder itself.
func TestWatchFolderRemoved(t *testing.T) {
	for name, gone := range map[string]func(*testing.T, string){
		"removed": remove,
		"renamed": func(t *testing.T, root string) { rename(t, root, root+"-old") },
	} {
		t.Run(name, func(t *testing.T) {
			root := tree(t, "a", "sub/b")
			r := startWatch(t, root)
			r.expect("settled photos/a 1", "settled photos/sub/b 5")
			gone(t, root)
			r.expect("removed photos/a", "removed photos/sub/b")
			r.quiet()
		})
	}
}

// Scenario "Download directory is watched".
func TestWatchWrittenFiles(t *testing.T) {
	root := tree(t)
	alias := filepath.Join(t.TempDir(), "downloads")
	symlink(t, root, alias)
	r := startWatch(t, root)
	r.tick()

	// The caller may spell the download directory through a symbolic link.
	store := func(name, content string) {
		t.Helper()
		write(t, filepath.Join(root, name), content)
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		r.w.Written(filepath.Join(alias, name), info.Size(), info.ModTime())
	}
	store("got.jpg", "received")
	store("new/dir/got.jpg", "received")
	r.quiet()
	r.w.rescanOnNextTick()
	r.quiet()

	write(t, filepath.Join(root, "got.jpg"), "edited by the user")
	r.expect("settled photos/got.jpg 18")
	remove(t, filepath.Join(root, "new/dir/got.jpg"))
	r.quiet()
}

// Design D10: when events are lost, a full scan finds what they missed.
func TestWatchRescan(t *testing.T) {
	for name, lose := range map[string]func(*watchRun){
		"called":   func(r *watchRun) { r.w.rescanOnNextTick() },
		"overflow": func(r *watchRun) { r.w.notify.Errors <- fsnotify.ErrEventOverflow },
	} {
		t.Run(name, func(t *testing.T) {
			root := tree(t, "changes", "goes", "stays")
			r := startWatch(t, root)
			r.expect("settled photos/changes 7", "settled photos/goes 4", "settled photos/stays 5")

			if err := r.w.notify.Remove(r.w.root); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(root, "changes"), "changed content")
			remove(t, filepath.Join(root, "goes"))
			write(t, filepath.Join(root, "sub/comes"), "c")
			r.quiet()

			lose(r)
			r.expect("changed photos/changes", "settled photos/changes 15", "removed photos/goes", "settled photos/sub/comes 1")
			r.quiet()
			// The scan watches again.
			write(t, filepath.Join(root, "after"), "a")
			r.expect("settled photos/after 1")
		})
	}
}

// Design D12: a folder that cannot be watched is reported once, and its files
// are still reported.
func TestWatchProblem(t *testing.T) {
	root := tree(t, "a", "sub/b")
	r := startWatch(t, root)
	r.expect("settled photos/a 1", "settled photos/sub/b 5")

	// A closed fsnotify watcher refuses every directory.
	if err := r.w.notify.Close(); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "c"), "c")
	r.w.rescanOnNextTick()
	r.expect("failed photos", "failed photos/sub", "settled photos/c 1")
	r.w.rescanOnNextTick()
	r.quiet()
}

// Design D10: a single file settles again without a directory watch.
func TestWatchSingleFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".report.pdf")
	write(t, path, "abc")
	r := startWatch(t, path)
	if r.w.notify != nil {
		t.Fatal("a single file has a directory watch")
	}
	r.tick()
	r.pass(750 * time.Millisecond)
	write(t, path, "abcdef")
	r.tick()
	r.pass(settleTime - time.Millisecond)
	if got := r.reports(); len(got) != 0 {
		t.Fatalf("reported while still changing: %q", got)
	}
	r.expect("settled .report.pdf 6")
	r.quiet()
}

// Scenario "Removed file" for a single file, which may be missing for a moment.
func TestWatchSingleFileRemoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.pdf")
	write(t, path, "abc")
	r := startWatch(t, path)
	r.tick()

	remove(t, path)
	r.pass(500 * time.Millisecond)
	write(t, path, "saved")
	r.expect("settled report.pdf 5")

	other := filepath.Join(t.TempDir(), "other")
	write(t, other, "abc")
	r = startWatch(t, other)
	remove(t, other)
	r.expect("removed other")
	r.quiet()
}

func TestWatchMissingPath(t *testing.T) {
	_, err := NewWatcher(WatcherConfig{Path: filepath.Join(t.TempDir(), "none")})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("error %v", err)
	}
}

// Close ends every goroutine, also with the default clock and tick.
func TestWatchClose(t *testing.T) {
	root := tree(t, "a", "sub/b")
	before := runtime.NumGoroutine()
	var watchers []*Watcher
	for _, path := range []string{root, filepath.Join(root, "a")} {
		w, err := NewWatcher(WatcherConfig{Path: path, Report: func(WatchEvent) {}})
		if err != nil {
			t.Fatal(err)
		}
		watchers = append(watchers, w)
	}
	for _, w := range watchers {
		w.Close()
		w.Close()
	}
	// A goroutine can still be on its way out after it said that it is done.
	for deadline := time.Now().Add(time.Second); runtime.NumGoroutine() > before && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before {
		t.Fatalf("%d goroutines, %d before", after, before)
	}
}
