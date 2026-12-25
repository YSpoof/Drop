package transfer

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Design D10: without fsnotify the folder is polled.
func TestWatchNotifyCannotStart(t *testing.T) {
	root := tree(t, "a")
	r := startWatch(t, root, func(c *WatcherConfig) {
		c.newNotify = func() (*fsnotify.Watcher, error) { return nil, syscall.EMFILE }
	})
	r.expect("failed photos", "settled photos/a 1")
	write(t, filepath.Join(root, "b"), "b")
	r.expect("settled photos/b 1")
	r.quiet()
}

// Scenario "Removed file" for a change of case only, which a poll must see by
// the names as they are read.
func TestWatchCaseRename(t *testing.T) {
	root := tree(t, "b")
	r := startWatch(t, root, func(c *WatcherConfig) { c.Poll = true })
	r.expect("settled photos/b 1")
	rename(t, filepath.Join(root, "b"), filepath.Join(root, "B"))
	r.notice()
	if got := r.reports(); !slices.Equal(got, []string{"removed photos/b"}) {
		t.Fatalf("reports %q", got)
	}
	r.expect("settled photos/B 1")
	r.quiet()
}

// Scenario "New subfolder": a file created after its folder was read, while the
// scan runs, is found.
func TestWatchCreatedDuringScan(t *testing.T) {
	eachMode(t, func(t *testing.T, mode watchOption) {
		root := tree(t, "a")
		var once sync.Once
		r := startWatch(t, root, mode, func(c *WatcherConfig) {
			c.lstat = func(name string) (fs.FileInfo, error) {
				if filepath.Base(name) == "a" {
					once.Do(func() {
						if err := os.WriteFile(filepath.Join(root, "late"), []byte("late"), 0o600); err != nil {
							t.Error(err)
						}
					})
				}
				return os.Lstat(name)
			}
		})
		r.expect("settled photos/a 1", "settled photos/late 4")
		r.quiet()
	})
}

// Scenario "Download directory is watched": the file settled before the caller
// said that it wrote it.
func TestWatchWrittenLate(t *testing.T) {
	eachMode(t, func(t *testing.T, mode watchOption) {
		root := tree(t)
		r := startWatch(t, root, mode)
		r.tick()
		path := filepath.Join(root, "got")
		write(t, path, "received")
		r.expect("settled photos/got 8")

		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		r.w.Written(path, info.Size(), info.ModTime())
		r.expect("removed photos/got")
		r.w.rescanOnNextTick()
		r.quiet()

		write(t, path, "edited")
		r.expect("settled photos/got 6")
	})
}

// Scenario "Removed file": a read error is no removal.
func TestWatchReadError(t *testing.T) {
	for name, target := range map[string]struct {
		broken  string // base name that cannot be read
		reports []string
	}{
		"file":   {broken: "a"},
		"folder": {broken: "photos", reports: []string{"failed photos"}},
	} {
		t.Run(name, func(t *testing.T) {
			eachMode(t, func(t *testing.T, mode watchOption) {
				root := tree(t, "a", "b")
				var broken atomic.Bool
				r := startWatch(t, root, mode, brokenLstat(&broken, target.broken))
				r.expect("settled photos/a 1", "settled photos/b 1")
				broken.Store(true)
				r.w.rescanOnNextTick()
				r.expect(target.reports...)
				r.quiet()
				broken.Store(false)
				r.w.rescanOnNextTick()
				r.quiet()
				remove(t, filepath.Join(root, "a"))
				r.expect("removed photos/a")
			})
		})
	}
	t.Run("single file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "a")
		write(t, path, "a")
		var broken atomic.Bool
		r := startWatch(t, path, brokenLstat(&broken, "a"))
		r.expect("settled a 1")
		broken.Store(true)
		r.w.rescanOnNextTick()
		r.quiet()
		broken.Store(false)
		r.quiet()
	})
}

func brokenLstat(broken *atomic.Bool, base string) watchOption {
	return func(c *WatcherConfig) {
		c.lstat = func(name string) (fs.FileInfo, error) {
			if broken.Load() && filepath.Base(name) == base {
				return nil, &fs.PathError{Op: "lstat", Path: name, Err: syscall.EIO}
			}
			return os.Lstat(name)
		}
	}
}

// Scenario "Removed file": the files of a folder that cannot be read stay.
func TestWatchUnreadableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read every folder")
	}
	eachMode(t, func(t *testing.T, mode watchOption) {
		root := tree(t, "a", "sub/b", "sub/deep/c")
		r := startWatch(t, root, mode)
		r.expect("settled photos/a 1", "settled photos/sub/b 5", "settled photos/sub/deep/c 10")

		sub := filepath.Join(root, "sub")
		chmod := func(mode os.FileMode) {
			if err := os.Chmod(sub, mode); err != nil {
				t.Fatal(err)
			}
		}
		chmod(0)
		t.Cleanup(func() { chmod(0o700) })
		r.w.rescanOnNextTick()
		r.expect("failed photos/sub")
		remove(t, filepath.Join(root, "a"))
		r.expect("removed photos/a")
		// An event that was still on its way names a file in there.
		r.w.mu.Lock()
		r.w.events[filepath.Join(r.w.root, "sub/deep/c")] = fsnotify.Write
		r.w.mu.Unlock()
		r.quiet()

		chmod(0o700)
		write(t, filepath.Join(sub, "d"), "d")
		r.expect("settled photos/sub/d 1")
		r.quiet()
	})
}

// Design D6: the first offers are complete one settle time after the first scan.
func TestWatchReady(t *testing.T) {
	for name, c := range map[string]struct {
		files   []string
		single  bool
		changes bool
		want    []string
	}{
		"folder":        {files: []string{"a", "sub/b"}, want: []string{"settled photos/a 1", "settled photos/sub/b 5", "ready photos"}},
		"empty folder":  {want: []string{"ready photos"}},
		"single file":   {files: []string{"a"}, single: true, want: []string{"settled a 1", "ready a"}},
		"changing file": {files: []string{"log"}, changes: true, want: []string{"ready photos"}},
	} {
		t.Run(name, func(t *testing.T) {
			eachMode(t, func(t *testing.T, mode watchOption) {
				path := tree(t, c.files...)
				if c.single {
					path = filepath.Join(path, c.files[0])
				}
				r := startWatch(t, path, mode)
				r.tick()
				r.pass(500 * time.Millisecond)
				if c.changes {
					write(t, filepath.Join(path, "log"), "longer")
					r.tick()
				}
				r.pass(settleTime - 500*time.Millisecond - time.Millisecond)
				if got := r.drain(); len(got) != 0 {
					t.Fatalf("reported before the settle time: %q", got)
				}
				r.pass(time.Millisecond)
				got := r.drain()
				// The files come in any order, because the clock can move while the
				// watcher looks at them. Ready is always the last.
				slices.Sort(got[:max(0, len(got)-1)])
				if !slices.Equal(got, c.want) {
					t.Fatalf("reports %q, want %q", got, c.want)
				}
				r.w.rescanOnNextTick()
				r.pass(3 * settleTime)
				for _, report := range r.drain() {
					if strings.HasPrefix(report, "ready") {
						t.Fatal("ready twice")
					}
				}
			})
		})
	}
}

// Scenario "Long copy" on Windows: a file that a writer holds does not settle,
// even when its size and time stay equal.
func TestWatchHeldByWriter(t *testing.T) {
	root := tree(t, "a")
	var held atomic.Bool
	held.Store(true)
	r := startWatch(t, root, func(c *WatcherConfig) {
		c.writing = func(string) bool { return held.Load() }
	})
	r.tick()
	r.pass(3 * settleTime)
	if got := r.drain(); !slices.Equal(got, []string{"ready photos"}) {
		t.Fatalf("reports %q", got)
	}
	held.Store(false)
	r.expect("settled photos/a 1")
}
