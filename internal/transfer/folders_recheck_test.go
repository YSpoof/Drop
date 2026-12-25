package transfer

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

// writeUnreadable puts a new file that nobody can read at path.
func writeUnreadable(t *testing.T, path, content string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can read every file")
	}
	remove(t, path)
	write(t, path, content)
	chmod(t, path, 0)
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// A file that is removed while it waits for its recheck is reported.
func TestWatchRemovedDuringRecheck(t *testing.T) {
	eachMode(t, func(t *testing.T, mode watchOption) {
		root := tree(t)
		r := startWatch(t, root, mode)
		r.quiet()
		path := filepath.Join(root, "a")
		write(t, path, "a")
		r.expect("settled photos/a 1")
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		r.w.Recheck(path, info.Size(), info.ModTime())
		r.pass(settleTime / 2)
		remove(t, path)
		r.expect("removed photos/a")
		r.quiet()
	})
}

// An unreadable file is deleted between two checks. A new one at its path is
// another problem.
func TestFolderUnreadableFileRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "a.jpg")
		for _, content := range []string{"first", "the second"} {
			writeUnreadable(t, f.path("secret"), content)
			if problem := only[AddedProblem](t, f.takeItems()); filepath.Base(problem.Path) != "secret" || problem.Reason != ReasonRead {
				t.Errorf("problem %+v", problem)
			}
			remove(t, f.path("secret"))
			f.expectOffers()
			f.expectEvents()
		}
	})
}

// An offered file becomes unreadable and is deleted. The identifier of its item
// does not stand for a later file at its path.
func TestFolderReplacedFileRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "a.jpg")
		old := f.items["a.jpg"]
		writeUnreadable(t, f.path("a.jpg"), "longer content")
		f.takeItems()
		f.peer.expect(Withdraw{ID: old.ID})
		remove(t, f.path("a.jpg"))
		f.expectOffers()
		f.engine.Remove(old.ID)
		write(t, f.path("a.jpg"), "a new file")
		f.expectOffers("a.jpg")
	})
}

// A file that stays unreadable is read less and less often, until it changes.
func TestFolderRechecksSlowDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reads := make(chan time.Time, 10000)
		et := newEngineTest(t, func(cfg *Config) {
			cfg.watch = func(c *WatcherConfig) {
				c.Poll = true
				report := c.Report
				c.Report = func(event WatchEvent) {
					if event.Kind == WatchSettled {
						reads <- time.Now()
					}
					report(event)
				}
			}
		})
		p := et.handshake()
		p.expect(OffersEnd{})
		path := filepath.Join(tree(t), "secret")
		writeUnreadable(t, path, "secret")
		et.engine.AddFolder(filepath.Dir(path))

		expectReads := func(seconds ...int) {
			t.Helper()
			last := <-reads
			for _, s := range seconds {
				next, want := <-reads, time.Duration(s)*time.Second
				if gap := next.Sub(last); gap < want || gap > want+3*watchTick {
					t.Fatalf("read again after %v, want %v", gap, want)
				}
				last = next
			}
		}
		expectReads(1, 2, 4, 8, 16, 32, 60, 60)
		writeUnreadable(t, path, "longer content")
		expectReads(1, 2, 4, 8, 16, 32, 60)
		only[AddedProblem](t, et.takeEvents()) // it was never readable

		// New permissions do not wait for the next read.
		chmod(t, path, 0o600)
		time.Sleep(noticeTime)
		expectNames(t, p.take(), "secret")
	})
}

// Requirement "Folder added twice" when the second watcher reports a problem
// before the engine knows that the folder is a duplicate.
func TestFolderProblemsBeforeItsStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, pollFolders)
		root := tree(t)
		start := func(addedID string) {
			et.inLoop(func(e *Engine) {
				e.startFolder(addedID, root)
				e.onWatch(addedID, WatchEvent{Kind: WatchFailed, Path: root})
			})
		}
		start("first")
		et.expectEvents(AddedProblem{AddedID: "first", Path: root, Reason: ReasonWatch})
		start("second")
		et.expectEvents(AddedProblem{AddedID: "second", Path: root, Reason: ReasonDuplicate})
	})
}
