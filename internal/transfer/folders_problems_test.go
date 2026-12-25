package transfer

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Design D12: the reasons "watch" and "read" of a folder.
func TestFolderProblems(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, func(cfg *Config) {
			cfg.watch = func(c *WatcherConfig) {
				c.newNotify = func() (*fsnotify.Watcher, error) { return nil, syscall.EMFILE }
			}
		})
		p := et.handshake()
		p.take()

		missing := filepath.Join(t.TempDir(), "missing")
		file := writeSource(t, nil)
		for _, path := range []string{missing, file} {
			addedID := et.engine.AddFolder(path)
			et.expectEvents(AddedProblem{AddedID: addedID, Path: path, Reason: ReasonRead})
		}

		root := tree(t, "a", "secret")
		if err := os.Chmod(filepath.Join(root, "secret"), 0); err != nil {
			t.Fatal(err)
		}
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatal(err)
		}
		addedID := et.engine.AddFolder(root)
		time.Sleep(noticeTime)
		events := et.takeEvents()
		want := []AddedProblem{{addedID, resolved, ReasonWatch}, {addedID, filepath.Join(resolved, "secret"), ReasonRead}}
		if os.Geteuid() == 0 {
			t.Skip("root can read every file")
		}
		if got := pick[AddedProblem](events); !slices.Equal(got, want) {
			t.Errorf("problems %+v, want %+v", got, want)
		}
		expectNames(t, p.take(), "a")
		write(t, filepath.Join(root, "b"), "b")
		time.Sleep(noticeTime)
		expectNames(t, p.take(), "b")
	})
}

// A file that cannot be read is reported once and offered when it can be read,
// although its size and time are as before.
func TestFolderFileBecomesReadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read every file")
	}
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "a.jpg")
		chmod := func(mode os.FileMode) {
			if err := os.Chmod(f.path("secret"), mode); err != nil {
				t.Fatal(err)
			}
		}
		write(t, f.path("secret"), "secret")
		chmod(0)
		time.Sleep(3 * noticeTime)
		problem := only[AddedProblem](t, f.takeEvents())
		if problem.AddedID != f.addedID || filepath.Base(problem.Path) != "secret" || problem.Reason != ReasonRead {
			t.Errorf("problem %+v", problem)
		}
		f.peer.expect()

		chmod(0o600)
		f.expectOffers("secret")
		f.expectOffers()

		// It was readable in between, so this is another problem.
		write(t, f.path("secret"), "longer content")
		chmod(0)
		if problems := pick[AddedProblem](f.takeItems()); !slices.Equal(problems, []AddedProblem{problem}) {
			t.Errorf("problems %+v, want %+v", problems, problem)
		}
	})
}

// Requirement "Folder added twice", scenario "Same folder again".
func TestScenarioFolderAddedTwice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := addFolder(t, "a.jpg", "trip/b.jpg")
		alias := filepath.Join(t.TempDir(), "alias")
		symlink(t, f.root, alias)
		for _, path := range []string{f.root, alias} {
			again := f.engine.AddFolder(path)
			time.Sleep(noticeTime)
			f.expectEvents(AddedProblem{AddedID: again, Path: path, Reason: ReasonDuplicate})
			f.engine.Remove(again)
			f.expectEvents()
		}
		f.peer.expect()
		write(t, f.path("c.jpg"), "c") // still followed, once
		f.expectOffers("c.jpg")

		// A folder inside it is another folder.
		nested := f.engine.AddFolder(f.path("trip"))
		if item := only[OwnItem](t, f.takeItems()); item.AddedID != nested || item.Name != "trip/b.jpg" {
			t.Errorf("item %+v", item)
		}
		f.peer.take()

		f.engine.Remove(f.addedID)
		f.takeEvents()
		f.peer.take()
		f.engine.AddFolder(f.root)
		f.expectOffers("a.jpg", "c.jpg", "trip/b.jpg")
	})
}

// Both are added before there is a link, and the second one does not hold back
// the end of the first offers.
func TestFolderAddedTwiceAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		et := newEngineTest(t, pollFolders)
		root := tree(t, "a.jpg")
		et.engine.AddFolder(root)
		again := et.engine.AddFolder(root)
		p := et.handshake()
		et.expectEvents(AddedProblem{AddedID: again, Path: root, Reason: ReasonDuplicate})
		time.Sleep(noticeTime)
		messages := p.take()
		expectNames(t, messages, "a.jpg")
		if len(messages) != 2 || messages[1] != (OffersEnd{}) {
			t.Errorf("received %+v", messages)
		}
	})
}
