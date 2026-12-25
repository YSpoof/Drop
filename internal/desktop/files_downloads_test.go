package desktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/text"
	"drop/internal/transfer"
)

func TestDownloadFolder(t *testing.T) {
	t.Run("Folder of the system", func(t *testing.T) {
		ft := startFilesTest(t, nil)
		p := ft.attached()
		want(t, p.seen[1:2], ft.info(ft.downloads, false, true))
		ft.storesIn(p, ft.downloads, "a.txt")
	})
	t.Run("Chosen and reset", func(t *testing.T) { // also "Shared with the CLI"
		dir := folderWith(t, "drop")
		ft := startFilesTest(t, nil)
		p := ft.attached()
		ft.opens(p, pickDownloadDirCommand{}, text.ChooseDownloadDir, ft.downloads)
		ft.choose(dir)
		p.want(ft.info(dir, true, true))
		eventually(t, "stored folder", func() bool { return ft.stored().DownloadDir == dir })
		ft.storesIn(p, dir, "a.txt")
		p.send(openDownloadsCommand{})
		if shown := receive(t, "file manager", ft.shown); shown != dir {
			t.Errorf("shown %q", shown)
		}

		p.send(resetDownloadDirCommand{})
		until(p, func(e desktopInfoEvent) bool { return e == ft.info(ft.downloads, false, true) })
		eventually(t, "no stored folder", func() bool { return ft.stored().DownloadDir == "" })
		ft.storesIn(p, ft.downloads, "b.txt")
	})
	t.Run("Reset while a choice is still to be stored", func(t *testing.T) {
		dir := folderWith(t, "drop")
		ft := startFilesTest(t, nil)
		p := ft.attached()
		release := make(chan struct{})
		ft.wait(func() { ft.store(func() error { <-release; return nil }) })
		ft.opens(p, pickDownloadDirCommand{}, text.ChooseDownloadDir, ft.downloads)
		ft.choose(dir)
		p.want(ft.info(dir, true, true))
		p.send(resetDownloadDirCommand{})
		p.want(ft.info(ft.downloads, false, true))
		close(release)
		ft.end() // writes what is to be stored
		if dir := ft.stored().DownloadDir; dir != "" {
			t.Errorf("stored folder %q", dir)
		}
	})
	t.Run("Chosen in an earlier run", func(t *testing.T) {
		dir := folderWith(t, "drop")
		ft := startFilesTest(t, stored(t, dir))
		want(t, ft.attached().seen[1:2], ft.info(dir, true, true))
	})
	t.Run("During a session", func(t *testing.T) {
		ft := startFilesTest(t, withSession(t))
		p := ft.attached()
		ft.opens(p, pickDownloadDirCommand{}, text.ChooseDownloadDir, ft.downloads)
		p.send(hostCommand{})
		until[codeEvent](p, nil)
		ft.choose(t.TempDir())
		p.want(commandFailedEvent{Command: "pickDownloadDir", Reason: reasonState})
		p.refuses(pickDownloadDirCommand{}, reasonState)
		p.refuses(resetDownloadDirCommand{}, reasonState)
		if len(ft.asked) != 0 {
			t.Error("a dialog opened")
		}
		p.send(endCommand{})
		p.want(sessionEndedEvent{Outcome: rtc.OutcomeEnded})
		ft.storesIn(p, ft.downloads, "a.txt")
	})
	t.Run("With an open item", func(t *testing.T) {
		first, second := folderWith(t, "first"), folderWith(t, "second")
		ft := startFilesTest(t, stored(t, first))
		p := ft.attached()
		sink := &ft.files.sink
		if _, err := sink.Open("id", memFile{"a.txt", "abc"}.Content()); err != nil {
			t.Fatal(err)
		}
		ft.opens(p, pickDownloadDirCommand{}, text.ChooseDownloadDir, first)
		ft.choose(second)
		p.want(commandFailedEvent{Command: "pickDownloadDir", Reason: reasonState})
		p.send(resetDownloadDirCommand{})
		p.want(commandFailedEvent{Command: "resetDownloadDir", Reason: reasonState})
		if dir := ft.stored().DownloadDir; dir != first {
			t.Errorf("stored folder %q", dir)
		}
		if err := sink.Suspend("id"); err != nil {
			t.Fatal(err)
		}
		ft.opens(p, pickDownloadDirCommand{}, text.ChooseDownloadDir, first)
		ft.choose(second)
		p.want(ft.info(second, true, true))
	})
}

// stored makes the configuration hold a download folder before the start.
func stored(t *testing.T, dir string) func(*filesTest, *feedConfig) {
	return func(_ *filesTest, cfg *feedConfig) {
		if err := cfg.store.Update(func(c *config.Config) { c.DownloadDir = dir }); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDownloadFolderThatCannotBeUsed(t *testing.T) {
	chmod := func(t *testing.T, dir string, mode os.FileMode) {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		breakIt, repair func(t *testing.T, dir string)
	}{
		"Read-only": {
			func(t *testing.T, dir string) {
				if os.Geteuid() == 0 {
					t.Skip("root can write everywhere")
				}
				chmod(t, dir, 0o500)
				t.Cleanup(func() { chmod(t, dir, 0o700) })
			},
			func(t *testing.T, dir string) { chmod(t, dir, 0o700) },
		},
		"File in its place": {
			func(t *testing.T, dir string) { remove(t, dir); put(t, dir) },
			remove,
		},
		"External disk is missing": {
			func(t *testing.T, dir string) {
				remove(t, filepath.Dir(dir))
				put(t, filepath.Dir(dir))
			},
			func(t *testing.T, dir string) { remove(t, filepath.Dir(dir)); makeFolder(t, dir) },
		},
	} {
		// The session starts only after the folder is back, and files arrive then.
		comesBack := func(ft *filesTest, p *testPage, dir string) {
			ft.Helper()
			p.send(hostCommand{})
			until(p, func(e commandFailedEvent) bool { return e == commandFailedEvent{Command: "host", Reason: reasonFolder} })
			p = ft.attached()
			want(ft.T, p.seen[1:2], ft.info(dir, true, false))
			c.repair(ft.T, dir)
			p.send(hostCommand{})
			p.want(ft.info(dir, true, true), sessionStartedEvent{Role: signaling.RoleHost})
			until[codeEvent](p, nil)
			p.send(endCommand{})
			until[sessionEndedEvent](p, nil)
			ft.storesIn(p, dir, "back.txt")
		}
		t.Run(name+" at the start", func(t *testing.T) {
			dir := folderWith(t, "disk/drop")
			c.breakIt(t, dir)
			session := withSession(t)
			ft := startFilesTest(t, func(ft *filesTest, cfg *feedConfig) {
				session(ft, cfg)
				stored(t, dir)(ft, cfg)
			})
			p := ft.attached()
			want(t, p.seen[1:2], ft.info(dir, true, false))
			ft.failsToStore(p, "a.txt")
			// Scenario "Files added before".
			ft.opens(p, pickFilesCommand{}, text.ChooseFiles, "")
			ft.choose(writeFile(t, "a.txt", "a"), writeFile(t, "b.txt", "b"))
			wantNames(t, itemNames(p, 2), "a.txt", "b.txt")
			comesBack(ft, p, dir)
		})
		t.Run(name+" while the app runs", func(t *testing.T) {
			dir := folderWith(t, "disk/drop")
			session := withSession(t)
			ft := startFilesTest(t, func(ft *filesTest, cfg *feedConfig) {
				session(ft, cfg)
				stored(t, dir)(ft, cfg)
			})
			p := ft.attached()
			ft.storesIn(p, dir, "a.txt")
			c.breakIt(t, dir)
			ft.failsToStore(p, "b.txt")
			comesBack(ft, p, dir)
		})
	}
	t.Run("Chosen", func(t *testing.T) {
		file := writeFile(t, "file", "")
		ft := startFilesTest(t, nil)
		p := ft.attached()
		ft.opens(p, pickDownloadDirCommand{}, text.ChooseDownloadDir, ft.downloads)
		ft.choose(file)
		p.want(ft.info(file, true, false))
		ft.failsToStore(p, "a.txt")
	})
	t.Run("Relative path", func(t *testing.T) {
		ft := startFilesTest(t, stored(t, "drop"))
		want(t, ft.attached().seen[1:2], ft.info("drop", true, false))
		if _, err := os.Lstat("drop"); err == nil {
			t.Error("a folder was created in the working directory")
		}
	})
}

// Received files are not offered back through a watched download folder.
func TestDownloadFolderThatIsWatched(t *testing.T) {
	ft := startFilesTest(t, nil)
	p := ft.attached()
	ft.files.addPaths(t.Context(), []string{ft.downloads})
	until[desktopFolderEvent](p, nil)
	ft.storesIn(p, ft.downloads, "received.txt")
	put(t, filepath.Join(ft.downloads, "own.txt"))
	wantNames(t, itemNames(p, 1), "Downloads/own.txt")
	want(t, only[ownItemEvent](p.sync()))
}

// firstFinish hangs in the first final step until release is closed.
type firstFinish struct {
	transfer.Sink
	later              *atomic.Bool // the first final step has begun
	finishing, release chan struct{}
	discarded          chan error // gets the result of each Discard
}

func (s firstFinish) Finish(id string) (transfer.StoredFile, error) {
	if s.later.CompareAndSwap(false, true) {
		close(s.finishing)
		<-s.release
	}
	return s.Sink.Finish(id)
}

func (s firstFinish) Discard(id string, c transfer.Content) error {
	err := s.Sink.Discard(id, c)
	s.discarded <- err
	return err
}

// Scenario "Slow disk" with a peer that joins again and offers the file that the
// earlier engine is still storing, under the same identifier.
func TestDownloadSinkAfterAClear(t *testing.T) {
	const content = "0123456789"
	for name, c := range map[string]struct {
		act    func(ft *filesTest, p *testPage, sink firstFinish, id string)
		stored []string
	}{
		"Pull": {func(ft *filesTest, p *testPage, _ firstFinish, id string) {
			p.send(pullCommand{IDs: []string{id}})
			e := until(p, func(e receivedStateEvent) bool {
				return e.State == transfer.StateDone || e.State == transfer.StateFailed
			})
			if e.State != transfer.StateDone {
				ft.Errorf("got %+v", e)
			}
		}, []string{"a (1).txt", "a.txt"}},
		"Dismiss": {func(ft *filesTest, p *testPage, sink firstFinish, id string) {
			p.send(dismissCommand{IDs: []string{id}})
			if err := receive(ft.T, "end of the item", sink.discarded); err != nil {
				ft.Error(err)
			}
		}, []string{"a.txt"}},
	} {
		t.Run(name, func(t *testing.T) {
			ft := startFilesTest(t, nil)
			sink := firstFinish{&ft.files.sink, new(atomic.Bool), make(chan struct{}), make(chan struct{}), make(chan error, 10)}
			release := sync.OnceFunc(func() { close(sink.release) })
			t.Cleanup(release)
			ft.wait(func() { // before the engine has been used
				ft.closeEngine()
				ft.cfg.sink = sink
				ft.startEngine()
			})
			peer := transfer.NewEngine(transfer.Config{DeviceID: "peer", Sink: newTestSink(t), OnEvent: func(transfer.Event) {}})
			defer peer.Close()
			peer.AddSource(memFile{"a.txt", content})
			link := func() (unlink func()) {
				var engine *transfer.Engine
				ft.wait(func() { engine = ft.engine })
				ctx, cancel := context.WithCancel(context.Background())
				a, b := newTestLinks()
				var serving sync.WaitGroup
				serving.Go(func() { _ = engine.Serve(ctx, a, nil) })
				serving.Go(func() { _ = peer.Serve(ctx, b, nil) })
				return func() { cancel(); serving.Wait() }
			}

			p := ft.attached()
			unlink := link()
			id := until[offerReceivedEvent](p, nil).ID
			p.send(pullCommand{IDs: []string{id}})
			receive(t, "the final step", sink.finishing)
			unlink()
			p.send(clearCommand{})
			until[resetEndEvent](p, nil)
			unlink = link()
			defer unlink()
			if again := until[offerReceivedEvent](p, nil).ID; again != id {
				t.Fatalf("offered as %s, before as %s", again, id)
			}
			c.act(ft, p, sink, id)

			// The file of the earlier engine still keeps the folder in use.
			ft.opens(p, pickDownloadDirCommand{}, text.ChooseDownloadDir, ft.downloads)
			ft.choose(t.TempDir())
			until(p, func(e commandFailedEvent) bool {
				return e == commandFailedEvent{Command: "pickDownloadDir", Reason: reasonState}
			})
			release()
			ft.wait(func() {})
			ft.engines.Wait()
			ft.files.sink.items.Lock()
			if open := ft.files.sink.open; len(open) != 0 {
				t.Errorf("still open: %v", open)
			}
			ft.files.sink.items.Unlock()
			var names []string
			files, err := filepath.Glob(filepath.Join(ft.downloads, "*.txt"))
			for _, file := range files {
				data, err := os.ReadFile(file)
				if err != nil || string(data) != content {
					t.Errorf("%s has %q, %v", file, data, err)
				}
				names = append(names, filepath.Base(file))
			}
			if err != nil || !slices.Equal(names, c.stored) {
				t.Errorf("stored %q, want %q, %v", names, c.stored, err)
			}
		})
	}
}

func TestDownloadSink(t *testing.T) {
	file := memFile{"a.txt", "abc"}.Content()

	t.Run("Without a folder", func(t *testing.T) {
		var sink downloadSink
		if _, found := sink.Find(file); found || sink.Held(file) != 0 {
			t.Error("it holds a file")
		}
		_, open := sink.Open("id", file)
		_, finish := sink.Finish("id")
		for _, err := range []error{open, finish, sink.Write("id", []byte("abc"))} {
			if !errors.Is(err, transfer.ErrWrite) {
				t.Errorf("got %v", err)
			}
		}
		if err := errors.Join(sink.Suspend("id"), sink.Discard("id", file)); err != nil {
			t.Error(err)
		}
	})
	t.Run("In use until each item has ended", func(t *testing.T) {
		folder, err := openDownloadFolder(t.Context(), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		sink := downloadSink{folder: folder}
		defer sink.close()
		inUse := func() bool {
			return errors.Is(sink.replace(downloadFolder{}, func(func()) error { return nil }), errInSession)
		}
		for name, end := range map[string]func() error{
			"Finish":  func() error { _, err := sink.Finish("id"); return err },
			"Suspend": func() error { return sink.Suspend("id") },
			"Discard": func() error { return sink.Discard("id", file) },
		} {
			if _, err := sink.Open("id", file); err != nil {
				t.Fatal(err)
			}
			if _, err := sink.Finish("id"); !errors.Is(err, transfer.ErrSize) {
				t.Errorf("got %v", err)
			}
			if _, err := sink.Open("id", file); err == nil {
				t.Error("the item was opened twice")
			}
			if err := sink.Write("id", []byte("abc")); err != nil {
				t.Fatal(err)
			}
			if !inUse() {
				t.Errorf("%s: free before it", name)
			}
			if err := end(); err != nil || inUse() {
				t.Errorf("%s: %v, or still in use", name, err)
			}
			if err := sink.Discard("id", file); err != nil { // what Suspend kept
				t.Fatal(err)
			}
		}
		if err := sink.Write("id", nil); err == nil || inUse() {
			t.Errorf("an item that is not open: %v, or in use", err)
		}
	})
	t.Run("Same item of two engines", func(t *testing.T) {
		for name, end := range map[string]func(second engineSink) error{
			"Suspend": func(second engineSink) error { return second.Suspend("id") },
			"Discard": func(second engineSink) error { return second.Discard("id", file) },
		} {
			dir := t.TempDir()
			folder, err := openDownloadFolder(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			sink := downloadSink{folder: folder}
			defer sink.close()
			first, second := engineSink{&sink, 1}, engineSink{&sink, 2}
			_, err = first.Open("id", file)
			if err = errors.Join(err, first.Write("id", []byte("abc")), end(second)); err != nil { // not open there
				t.Errorf("%s: %v", name, err)
			}
			_, err = second.Open("id", file)
			if err = errors.Join(err, second.Write("id", []byte("a")), end(second)); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			if _, err := first.Finish("id"); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			if data, err := os.ReadFile(filepath.Join(dir, "a.txt")); err != nil || string(data) != "abc" {
				t.Errorf("%s: stored %q, %v", name, data, err)
			}
			if len(sink.open) != 0 {
				t.Errorf("%s: still open: %v", name, sink.open)
			}
		}
	})
	t.Run("Folder replaced by a link during a transfer", func(t *testing.T) {
		dir, other := folderWith(t, "drop"), folderWith(t, "other")
		folder, err := openDownloadFolder(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		sink := downloadSink{folder: folder}
		defer sink.close()
		if _, err := sink.Open("id", file); err != nil {
			t.Fatal(err)
		}
		if err := sink.Write("id", []byte("a")); err != nil {
			t.Fatal(err)
		}
		moved := dir + ".moved"
		if err := os.Rename(dir, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, dir); err != nil {
			t.Fatal(err)
		}
		err = sink.Write("id", []byte("bc"))
		if err == nil {
			_, err = sink.Finish("id")
		}
		if err == nil {
			_, err = os.Stat(filepath.Join(moved, "a.txt"))
		} else if errors.Is(err, transfer.ErrWrite) {
			err = nil
		}
		if err != nil {
			t.Error(err)
		}
		if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
			t.Errorf("the other folder has %v, %v", entries, err)
		}
	})
}
