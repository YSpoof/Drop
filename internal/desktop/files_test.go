package desktop

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"drop/internal/config"
	"drop/internal/desktop/dialog"
	"drop/internal/desktop/instance"
	"drop/internal/desktop/window"
	"drop/internal/text"
	"drop/internal/transfer"
)

// filesTest is a feed that startFiles started, with dialogs that the test
// answers.
type filesTest struct {
	*feedTest
	app   *app
	files *desktopFiles
	// home is the home folder. Its folder Downloads is the one of the system.
	home string
	// asked gets the title and the folder of each dialog that opens.
	asked chan [2]string
	// chosen answers the open dialog.
	chosen chan []string
	// shown gets what the opener is to show.
	shown chan string
}

// startFilesTest starts the feed. edit changes the app, the configuration of the
// feed and the stored one before that, and may be nil.
func startFilesTest(t *testing.T, edit func(ft *filesTest, cfg *feedConfig)) *filesTest {
	t.Helper()
	checkGoroutines(t)
	ft := &filesTest{
		feedTest: &feedTest{T: t, configDir: t.TempDir(), quits: make(chan struct{}, 10)},
		home:     t.TempDir(),
		asked:    make(chan [2]string, 10), chosen: make(chan []string), shown: make(chan string, 10),
	}
	ft.downloads = filepath.Join(ft.home, "Downloads")
	ft.app = &app{log: slog.New(slog.DiscardHandler), cancel: func(error) { ft.quits <- struct{}{} }}
	server, err := config.ParseServer(func(string) string { return "ws://127.0.0.1:1/ws" })
	if err != nil {
		t.Fatal(err)
	}
	cfg := feedConfig{
		store: config.Open(config.Options{
			Dir: ft.configDir, Home: ft.home, Getenv: func(string) string { return "" },
		}),
		server: server, addressService: "http://127.0.0.1:1/", info: newDesktopInfo(server),
	}
	fake := dialogs{
		files: ft.answer,
		folder: func(ctx context.Context, title, dir string) (string, error) {
			paths, err := ft.answer(ctx, title, dir)
			return strings.Join(paths, ""), err
		},
	}
	if edit != nil {
		edit(ft, &cfg)
	}
	show := opener{run: func(_ context.Context, cmd *exec.Cmd) error {
		ft.shown <- cmd.Args[len(cmd.Args)-1]
		return nil
	}}
	mux := http.NewServeMux()
	ft.files = ft.app.startFiles(t.Context(), mux, cfg, show, fake)
	ft.feed = ft.files.feed
	if ft.srv, err = NewServer(mux, ft.app.log); err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- ft.srv.Serve() }()
	t.Cleanup(func() {
		ft.end()
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	return ft
}

// end ends the feed as the app does, and then the server.
func (ft *filesTest) end() {
	if ft.over {
		return
	}
	ft.over = true
	ctx, cancel := context.WithTimeout(context.Background(), feedLimit)
	defer cancel()
	if !ft.app.startedEnds().run(ctx) {
		ft.Error("the end took too long")
	}
	ft.srv.Shutdown(ctx)
}

// answer is a dialog.
func (ft *filesTest) answer(ctx context.Context, title, dir string) ([]string, error) {
	ft.asked <- [2]string{title, dir}
	select {
	case paths := <-ft.chosen:
		return paths, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// opens sends a command and waits for its dialog.
func (ft *filesTest) opens(p *testPage, command feedMessage, title, dir string) {
	ft.Helper()
	p.send(command)
	if got := receive(ft.T, "dialog", ft.asked); got != [2]string{title, dir} {
		ft.Errorf("dialog %q, want %q in %q", got, title, dir)
	}
}

// choose answers the open dialog and waits until its command is done.
func (ft *filesTest) choose(paths ...string) {
	ft.Helper()
	select {
	case ft.chosen <- paths:
	case <-time.After(feedLimit):
		ft.Fatal("no dialog is open")
	}
	eventually(ft.T, "closed dialog", func() (closed bool) {
		ft.wait(func() { closed = !ft.dialogOpen })
		return closed
	})
}

// info is the desktopInfo with this download folder.
func (ft *filesTest) info(dir string, chosen, usable bool) desktopInfoEvent {
	info := ft.cfg.info
	info.DownloadDir, info.DownloadDirSet, info.DownloadDirOK = dir, chosen, usable
	return info
}

// receives makes a peer offer a file, which is downloaded automatically, and
// returns its last state.
func (ft *filesTest) receives(p *testPage, name string) receivedStateEvent {
	ft.Helper()
	p.send(setAutoDownloadCommand{On: true})
	unlink := ft.linkTo(memFile{name, "content of " + name})
	defer unlink()
	return until(p, func(e receivedStateEvent) bool {
		return e.State == transfer.StateDone || e.State == transfer.StateFailed
	})
}

// storesIn checks that a received file arrives in dir.
func (ft *filesTest) storesIn(p *testPage, dir, name string) {
	ft.Helper()
	if e := ft.receives(p, name); e.State != transfer.StateDone {
		ft.Fatalf("got %+v", e)
	}
	if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != "content of "+name {
		ft.Errorf("stored %q, %v", data, err)
	}
}

// failsToStore checks that a download fails because of the folder.
func (ft *filesTest) failsToStore(p *testPage, name string) {
	ft.Helper()
	if e := ft.receives(p, name); e.State != transfer.StateFailed || e.Reason != transfer.ReasonWrite {
		ft.Errorf("got %+v", e)
	}
}

// itemNames reads the names of the next n own items, sorted.
func itemNames(p *testPage, n int) []string {
	p.t.Helper()
	var names []string
	for range n {
		names = append(names, until[ownItemEvent](p, nil).Name)
	}
	slices.Sort(names)
	return names
}

func wantNames(t *testing.T, got []string, names ...string) {
	t.Helper()
	if !slices.Equal(got, names) {
		t.Errorf("items %q, want %q", got, names)
	}
}

// folderWith creates a folder with files whose content is their name.
func folderWith(t *testing.T, name string, files ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	makeFolder(t, dir)
	for _, file := range files {
		makeFolder(t, filepath.Dir(filepath.Join(dir, file)))
		put(t, filepath.Join(dir, file))
	}
	return dir
}

func makeFolder(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func put(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(filepath.Base(path)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func withSession(t *testing.T) func(*filesTest, *feedConfig) {
	edit := withSignaling(t)
	return func(_ *filesTest, cfg *feedConfig) {
		changed := &feedTest{feed: &feed{}}
		edit(changed)
		cfg.server = changed.cfg.server
	}
}

func TestChoosingFiles(t *testing.T) {
	t.Run("Three files", func(t *testing.T) {
		dir := folderWith(t, "x", "a.txt", "a+b %20 ç.txt", "b.txt")
		ft := startFilesTest(t, nil)
		p := ft.attached()
		ft.opens(p, pickFilesCommand{}, text.ChooseFiles, "")
		ft.choose(filepath.Join(dir, "a.txt"), filepath.Join(dir, "a+b %20 ç.txt"), filepath.Join(dir, "b.txt"))
		wantNames(t, itemNames(p, 3), "a+b %20 ç.txt", "a.txt", "b.txt")
		want(t, p.sync())
	})
	t.Run("Cancelled", func(t *testing.T) {
		ft := startFilesTest(t, nil)
		p := ft.attached()
		ft.opens(p, pickFilesCommand{}, text.ChooseFiles, "")
		ft.choose()
		ft.opens(p, pickFolderCommand{}, text.ChooseFolder, "")
		ft.choose()
		ft.opens(p, pickDownloadDirCommand{}, text.ChooseDownloadDir, ft.downloads)
		ft.choose()
		want(t, p.sync())
		if ft.stored().DownloadDir != "" {
			t.Error("a download folder was stored")
		}
	})
	t.Run("Two dialogs", func(t *testing.T) {
		ft := startFilesTest(t, nil)
		p := ft.attached()
		ft.opens(p, pickFilesCommand{}, text.ChooseFiles, "")
		for _, c := range []feedMessage{pickFilesCommand{}, pickFolderCommand{}, pickDownloadDirCommand{}} {
			p.refuses(c, reasonBusy)
		}
		ft.choose(writeFile(t, "a.txt", "a")) // The first one is still open.
		wantNames(t, itemNames(p, 1), "a.txt")
		if len(ft.asked) != 0 {
			t.Error("a second dialog opened")
		}
	})
	t.Run("Window closed with an open dialog", func(t *testing.T) {
		ft := startFilesTest(t, nil)
		ft.opens(ft.attached(), pickFilesCommand{}, text.ChooseFiles, "")
		ft.end() // The goroutine of the dialog must be gone after it.
	})
	t.Run("No dialog possible", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("this system always has a dialog")
		}
		t.Setenv("PATH", t.TempDir())
		ft := startFilesTest(t, nil)
		ft.files.dialogs = systemDialogs(func() dialog.System { return dialog.System{} })
		p := ft.attached()
		for _, c := range []feedMessage{pickFilesCommand{}, pickFolderCommand{}} {
			p.send(c)
			p.want(commandFailedEvent{Command: c.messageType(), Reason: reasonSystem})
		}
	})
}

func TestChoosingAFolder(t *testing.T) {
	t.Run("Folder with subfolders", func(t *testing.T) {
		ft := startFilesTest(t, nil)
		p := ft.attached()
		ft.opens(p, pickFolderCommand{}, text.ChooseFolder, "")
		ft.choose(folderWith(t, "fotos", "a.jpg", "viagem/b.jpg"))
		if e := p.next().(desktopFolderEvent); e.Name != "fotos" || e.Removed {
			t.Errorf("got %+v", e)
		}
		wantNames(t, itemNames(p, 2), "fotos/a.jpg", "fotos/viagem/b.jpg")
	})
	t.Run("Added folders", func(t *testing.T) { // "Empty folder" and "Folder removed"
		dir := folderWith(t, "fotos")
		ft := startFilesTest(t, nil)
		p := ft.attached()
		ft.opens(p, pickFolderCommand{}, text.ChooseFolder, "")
		ft.choose(dir)
		folder := p.next().(desktopFolderEvent)
		want(t, p.sync())
		p = ft.attached()
		if !slices.Contains(p.seen, feedMessage(folder)) {
			t.Errorf("a later page did not get %+v", folder)
		}
		put(t, filepath.Join(dir, "a.jpg"))
		item := until[ownItemEvent](p, nil)
		p.send(removeCommand{IDs: []string{folder.AddedID}})
		folder.Removed = true
		p.want(folder, ownItemRemovedEvent{ID: item.ID, AddedID: folder.AddedID})
	})
}

func TestPathsGivenAtTheStart(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "x.txt")

	t.Run("First start", func(t *testing.T) {
		folder := folderWith(t, "fotos", "a.jpg")
		file := writeFile(t, "a.txt", "a")
		ft := startFilesTest(t, func(ft *filesTest, _ *feedConfig) {
			ft.app.paths = []string{missing, folder, os.DevNull, file}
		})
		eventually(t, "added paths", func() (added bool) {
			ft.wait(func() { added = len(ft.state.items) == 2 && len(ft.state.problems) == 2 })
			return added
		})
		p := ft.attached()
		p.want(addedProblemEvent{Path: missing, Reason: transfer.ReasonRead},
			addedProblemEvent{Path: os.DevNull, Reason: transfer.ReasonRead})
		var names []string
		for _, m := range p.seen {
			switch e := m.(type) {
			case ownItemEvent:
				names = append(names, e.Name)
			case desktopFolderEvent:
				names = append(names, e.Name)
			case sessionStartedEvent:
				t.Error("a session started")
			}
		}
		slices.Sort(names)
		wantNames(t, names, "a.txt", "fotos", "fotos/a.jpg")
		want(t, ft.attached().sync()) // The problems are not sent again.
	})
	t.Run("Second start", func(t *testing.T) {
		ft := startFilesTest(t, nil)
		p := ft.attached()
		dir := t.TempDir()
		running, err := instance.Start(t.Context(), dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := running.SocketError(); err != nil { // such as a path that is too long
			t.Fatal(err)
		}
		served := make(chan struct{})
		go func() {
			defer close(served)
			for request := range running.Requests() {
				ft.files.addRequested(request)
			}
		}()
		defer func() { running.Release(); <-served }()
		paths := []string{writeFile(t, "a.txt", "a"), folderWith(t, "fotos", "b.jpg"), missing}
		if _, err := instance.Start(t.Context(), dir, paths); !errors.Is(err, instance.ErrHandedOver) {
			t.Fatal(err)
		}
		var names []string
		for problem := false; !problem || len(names) < 2; {
			switch e := p.next().(type) {
			case ownItemEvent:
				names = append(names, e.Name)
			case addedProblemEvent:
				problem = e == addedProblemEvent{Path: missing, Reason: transfer.ReasonRead}
			}
		}
		slices.Sort(names)
		wantNames(t, names, "a.txt", "fotos/b.jpg")
	})
	t.Run("Second start at the end", func(t *testing.T) {
		ft := startFilesTest(t, nil)
		ft.end()
		ft.files.addRequested(instance.Request{Paths: []string{missing}, Done: func() {
			t.Error("the paths were taken")
		}})
	})
}

// Requirements "Dropped files and folders", "Drop message" and "Drop without a
// path", with the paths that the window has read.
func TestDroppedFiles(t *testing.T) {
	var paths []string
	var failure error
	var log logBuffer
	ft := startFilesTest(t, func(ft *filesTest, cfg *feedConfig) {
		ft.app.log = slog.New(slog.NewTextHandler(&log, nil))
		// As Window.DroppedPaths answers.
		droppedPaths := func(context.Context, int64, int) ([]string, error) { return paths, failure }
		cfg.dropped = func(ctx context.Context, batch int64, count int) []int {
			paths, err := droppedPaths(ctx, batch, count)
			return ft.files.addDropped(ctx, paths, err)
		}
	})
	p := ft.attached()
	drop := func(batch int64, refused ...int) {
		t.Helper()
		p.send(droppedCommand{Batch: batch, Count: len(paths)})
		got := until[dropResultEvent](p, nil)
		if got.Batch != batch || !slices.Equal(got.Refused, refused) {
			t.Errorf("got %+v, want %v refused", got, refused)
		}
	}
	folder := folderWith(t, "fotos", "a.jpg")
	seen := len(p.seen)
	paths = []string{writeFile(t, "a.txt", "a"), folder, writeFile(t, "b.txt", "b")}
	drop(1)
	names := func(n int) (names []string) {
		eventually(t, "added items", func() (added bool) {
			ft.wait(func() { added = len(ft.state.items) == n })
			return added
		})
		p.sync()
		for _, item := range only[ownItemEvent](p.seen[seen:]) {
			names = append(names, item.(ownItemEvent).Name)
		}
		slices.Sort(names)
		return names
	}
	wantNames(t, names(3), "a.txt", "b.txt", "fotos/a.jpg")
	if folders := only[desktopFolderEvent](p.seen); len(folders) != 1 {
		t.Errorf("folders %v", folders)
	}

	seen = len(p.seen)
	deleted := writeFile(t, "deleted.txt", "")
	remove(t, deleted)
	paths = []string{"", writeFile(t, "c.txt", "c"), deleted, os.DevNull}
	failure = errors.New("the page was loaded again")
	drop(2, 0, 2, 3)
	wantNames(t, names(4), "c.txt")
	if problems := only[addedProblemEvent](p.seen); len(problems) != 0 {
		t.Errorf("the page got %v besides dropResult", problems)
	}
	if !strings.Contains(log.String(), failure.Error()) {
		t.Errorf("log: %s", log.String())
	}

	// The window itself, which has no browser to ask.
	over, cancel := context.WithCancel(t.Context())
	cancel()
	read, err := new(window.Window).DroppedPaths(over, 3, 2)
	if err == nil {
		t.Error("a window without a browser told paths")
	}
	if refused := ft.files.addDropped(t.Context(), read, err); !slices.Equal(refused, []int{0, 1}) {
		t.Errorf("%v refused", refused)
	}
}

// hangs makes the check of path wait until the test ends.
func (ft *filesTest) hangs(path string) {
	release := make(chan struct{})
	ft.Cleanup(func() { close(release) })
	ft.files.stat = func(p string) (fs.FileInfo, error) {
		if p == path {
			<-release
		}
		return os.Stat(p)
	}
}

func TestPathsOnADiskThatHangs(t *testing.T) {
	hung := writeFile(t, "hung.txt", "")
	problem := addedProblemEvent{Path: hung, Reason: transfer.ReasonRead}

	t.Run("Dropped with others", func(t *testing.T) {
		slow, good := writeFile(t, "slow.txt", ""), writeFile(t, "good.txt", "")
		ft := startFilesTest(t, func(ft *filesTest, cfg *feedConfig) {
			cfg.dropped = func(ctx context.Context, _ int64, _ int) []int {
				return ft.files.addDropped(ctx, []string{hung, slow, good}, nil)
			}
		})
		ft.hangs(hung)
		check, checked := ft.files.stat, make(chan struct{})
		ft.files.stat = func(path string) (fs.FileInfo, error) {
			switch path {
			case slow:
				<-checked
			case good:
				defer close(checked)
			}
			return check(path)
		}
		p := ft.attached()
		p.send(droppedCommand{Batch: 1, Count: 3})
		var names []string
		for result := false; !result || len(names) < 2; {
			switch e := p.next().(type) {
			case ownItemEvent:
				names = append(names, e.Name)
			case dropResultEvent:
				result = true
				if !slices.Equal(e.Refused, []int{0}) {
					t.Errorf("%v refused", e.Refused)
				}
			}
		}
		wantNames(t, names, "slow.txt", "good.txt") // in the order of the drop
	})
	t.Run("Second start", func(t *testing.T) {
		ft := startFilesTest(t, nil)
		ft.hangs(hung)
		p := ft.attached()
		dir := t.TempDir()
		running, err := instance.Start(t.Context(), dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := running.SocketError(); err != nil { // such as a path that is too long
			t.Fatal(err)
		}
		defer running.Release()
		go func() { ft.files.addRequested(<-running.Requests()) }()
		_, err = instance.Start(t.Context(), dir, []string{hung, writeFile(t, "a.txt", "a")})
		if !errors.Is(err, instance.ErrHandedOver) {
			t.Errorf("got %v", err)
		}
		until(p, func(e addedProblemEvent) bool { return e == problem })
	})
	t.Run("Next dialog", func(t *testing.T) {
		ft := startFilesTest(t, nil)
		ft.hangs(hung)
		p := ft.attached()
		ft.opens(p, pickFilesCommand{}, text.ChooseFiles, "")
		ft.choose(hung)
		ft.opens(p, pickFolderCommand{}, text.ChooseFolder, "")
		want(t, p.sync()) // The path is still being checked.
		ft.choose()
		p.want(problem)
	})
	t.Run("End of the app", func(t *testing.T) {
		ft := startFilesTest(t, nil)
		ft.hangs(hung)
		checked := make(chan struct{})
		go func() {
			defer close(checked)
			ft.files.addRequested(instance.Request{Paths: []string{hung}, Done: func() { t.Error("the path was taken") }})
		}()
		ft.end()
		receive(t, "end of the check", checked)
	})
}

func TestPathsCheckedAtOnce(t *testing.T) {
	var running, most atomic.Int64
	d := &desktopFiles{stat: func(path string) (fs.FileInfo, error) {
		now := running.Add(1)
		defer running.Add(-1)
		for seen := most.Load(); now > seen && !most.CompareAndSwap(seen, now); seen = most.Load() {
		}
		return os.Stat(path)
	}}
	paths := slices.Repeat([]string{t.TempDir()}, 5000)
	if i := slices.Index(d.check(t.Context(), paths), nil); i >= 0 {
		t.Errorf("path %d was not checked", i)
	}
	if n := most.Load(); n > maxChecks {
		t.Errorf("%d checks at once", n)
	}
}

// Scenario "File dropped there" of the default browser.
func TestDroppedFilesWithoutAWindow(t *testing.T) {
	p := startFilesTest(t, nil).attached()
	p.send(droppedCommand{Batch: 7, Count: 3})
	p.want(dropResultEvent{Batch: 7, Refused: []int{0, 1, 2}})
}
