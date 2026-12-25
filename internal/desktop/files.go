package desktop

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"drop/internal/config"
	"drop/internal/desktop/dialog"
	"drop/internal/desktop/instance"
	"drop/internal/text"
	"drop/internal/transfer"
)

// maxChecks is how many added paths are checked at once. A check that hangs keeps
// its place until the others give up.
const maxChecks = 64

// errStoring refuses another download folder while a file goes into this one.
var errStoring = fmt.Errorf("desktop: a file is still being stored: %w", errInSession)

// dialogs are the file dialogs. A result is empty when the user chose nothing.
type dialogs struct {
	files  func(ctx context.Context, title, dir string) ([]string, error)
	folder func(ctx context.Context, title, dir string) (string, error)
}

// systemDialogs returns the dialogs of the system. system is called for each
// dialog, because the window can be another one after a crash of the browser.
func systemDialogs(system func() dialog.System) dialogs {
	return dialogs{
		files: func(ctx context.Context, title, dir string) ([]string, error) {
			return dialog.Files(ctx, system(), title, dir)
		},
		folder: func(ctx context.Context, title, dir string) (string, error) {
			return dialog.Folder(ctx, system(), title, dir)
		},
	}
}

// desktopFiles adds what the user chose to the list and keeps the download
// folder. Its methods can wait for a disk or a dialog, so the loop of the feed
// must not call them.
type desktopFiles struct {
	feed    *feed
	store   *config.Store
	log     *slog.Logger
	dialogs dialogs
	sink    downloadSink
	stat    func(path string) (fs.FileInfo, error) // os.Stat except in tests
}

// startFiles starts the feed with the configured download folder, adds the paths
// of the arguments, and sets the ends of all this. It waits for the disk of the
// download folder, but not longer than folderLimit. The caller fills in the
// fields of cfg that have nothing to do with files.
func (a *app) startFiles(ctx context.Context, mux *http.ServeMux, cfg feedConfig, open opener, dialogs dialogs) *desktopFiles {
	d := &desktopFiles{store: cfg.store, log: a.log, dialogs: dialogs, stat: os.Stat}
	dir, err := cfg.store.DownloadDir("")
	if err == nil {
		d.sink.folder, err = openDownloadFolder(ctx, dir)
	}
	if err != nil {
		a.log.Warn("download folder", "err", text.ErrorDetail(err))
	}
	cfg.info.DownloadDir, cfg.info.DownloadDirOK = dir, err == nil
	cfg.info.DownloadDirSet = cfg.store.Config().DownloadDir != ""

	cfg.sink, cfg.prepareDownloads = &d.sink, d.prepareDownloads
	cfg.pickFiles, cfg.pickFolder = d.pickFiles, d.pickFolder
	cfg.pickDownloadDir, cfg.resetDownloadDir = d.pickDownloadDir, d.resetDownloadDir
	cfg.showInFolder, cfg.openDownloads, cfg.openLink = open.showInFolder, open.openDownloads, open.openLink
	if cfg.dropped == nil {
		cfg.dropped = refuseDropped
	}
	f := a.startFeed(mux, cfg)
	f.wait(func() { d.feed = f }) // in the loop, which starts everything that uses it
	a.atEnd(func(e *ends) {
		closeEngine := e.closeEngine
		e.closeEngine = func() { closeEngine(); d.sink.close() }
	})
	// The window does not wait for the disks of the paths too.
	go d.addPaths(f.actions, a.paths)
	return d
}

// refuseDropped refuses all objects of a batch, as in the default browser, which
// does not tell their paths.
func refuseDropped(_ context.Context, _ int64, count int) []int {
	refused := make([]int, count)
	for i := range refused {
		refused[i] = i
	}
	return refused
}

// check returns what each path leads to, or nil when it leads to nothing or its
// disk does not answer. It takes at most folderLimit, which leaves a second start
// enough time to get its answer.
func (d *desktopFiles) check(ctx context.Context, paths []string) []fs.FileInfo {
	ctx, cancel := context.WithTimeout(ctx, folderLimit)
	defer cancel()
	infos := make([]fs.FileInfo, len(paths))
	var next atomic.Int64
	var checks sync.WaitGroup
	for range min(maxChecks, len(paths)) {
		checks.Go(func() {
			for i := next.Add(1) - 1; i < int64(len(paths)); i = next.Add(1) - 1 {
				var info fs.FileInfo
				err := runUntil(ctx, func(context.Context) (err error) {
					info, err = d.stat(paths[i])
					return err
				})
				if err == nil {
					infos[i] = info
				}
			}
		})
	}
	checks.Wait()
	return infos
}

// add adds files and folders in their order. It returns the positions of the
// paths that lead to neither.
func (d *desktopFiles) add(ctx context.Context, paths []string) (refused []int) {
	for i, info := range d.check(ctx, paths) {
		switch {
		case info != nil && info.IsDir():
			d.feed.addFolder(paths[i])
		case info != nil && info.Mode().IsRegular():
			d.feed.addFile(paths[i])
		default:
			refused = append(refused, i)
		}
	}
	return refused
}

// addPaths adds files and folders, and tells the page which paths lead to
// neither.
func (d *desktopFiles) addPaths(ctx context.Context, paths []string) {
	for _, i := range d.add(ctx, paths) {
		d.feed.do(func() {
			d.feed.onEvent(d.feed.state.engine, transfer.AddedProblem{Path: paths[i], Reason: transfer.ReasonRead})
		})
	}
}

// addDropped adds what the user dropped into the window and returns the
// positions of what it did not add. A path is empty when the browser told none;
// err is why, and the other paths are valid all the same.
func (d *desktopFiles) addDropped(ctx context.Context, paths []string, err error) (refused []int) {
	if err != nil {
		d.log.Warn("dropped files", "err", text.ErrorDetail(err))
	}
	return d.add(ctx, paths)
}

// addRequested adds the paths of a second start and then answers it. A second
// start that gets no answer because the app ends becomes the app itself.
func (d *desktopFiles) addRequested(request instance.Request) {
	ctx := d.feed.actions
	d.addPaths(ctx, request.Paths)
	// The answer comes when the loop has taken the paths.
	if d.feed.wait(func() {}) && ctx.Err() == nil {
		request.Done()
	}
}

func (d *desktopFiles) pickFiles(ctx context.Context) error {
	paths, err := d.dialogs.files(ctx, text.ChooseFiles, "")
	if err != nil {
		return err
	}
	go d.addPaths(ctx, paths) // The dialog is closed.
	return nil
}

func (d *desktopFiles) pickFolder(ctx context.Context) error {
	path, err := d.dialogs.folder(ctx, text.ChooseFolder, "")
	if err != nil || path == "" {
		return err
	}
	go d.addPaths(ctx, []string{path}) // The dialog is closed.
	return nil
}

func (d *desktopFiles) pickDownloadDir(ctx context.Context) error {
	dir, err := d.dialogs.folder(ctx, text.ChooseDownloadDir, d.sink.current().dir)
	if err != nil || dir == "" {
		return err
	}
	if !utf8.ValidString(dir) {
		return errors.New("desktop: the configuration cannot hold the path of the chosen folder")
	}
	return d.changeDownloads(ctx, dir, true)
}

func (d *desktopFiles) resetDownloadDir(ctx context.Context) error {
	dir, err := d.store.DefaultDownloadDir()
	if err != nil {
		return err
	}
	return d.changeDownloads(ctx, dir, false)
}

// changeDownloads makes dir the download folder, also when it cannot be used:
// the page then says so.
func (d *desktopFiles) changeDownloads(ctx context.Context, dir string, chosen bool) error {
	next, err := openDownloadFolder(ctx, dir)
	if ctx.Err() != nil {
		next.close()
		return ctx.Err()
	}
	if err != nil {
		d.log.Warn("download folder", "err", text.ErrorDetail(err))
	}
	return d.sink.replace(next, func(swap func()) error {
		return d.feed.setDownloads(dir, chosen, next.files != nil, swap)
	})
}

// prepareDownloads checks the download folder before a session. It opens the
// folder again when another one has its path now, such as after its disk was
// away.
func (d *desktopFiles) prepareDownloads(ctx context.Context) error {
	folder := d.sink.current()
	if folder.inPlace() {
		return checkDownloadDir(folder.dir)
	}
	next, err := openDownloadFolder(ctx, folder.dir)
	if err != nil {
		return err
	}
	return d.sink.replace(next, func(swap func()) error {
		if ctx.Err() == nil {
			swap()
		}
		return ctx.Err()
	})
}

// downloadFolder is a download folder. Without files it cannot be used.
type downloadFolder struct {
	dir   string
	root  *os.Root // what dir led to when files was opened
	files *transfer.FileSink
}

// checkDownloadDir creates dir when it is missing and checks that it can be
// written. A relative path would lead to another folder after each start.
func checkDownloadDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("desktop: the path of the download folder is not absolute")
	}
	return config.PrepareDownloadDir(dir)
}

// openDownloadFolder checks and opens dir. It waits for the disk until ctx ends,
// but not longer than folderLimit. The result always has its dir.
func openDownloadFolder(ctx context.Context, dir string) (downloadFolder, error) {
	ctx, cancel := context.WithTimeout(ctx, folderLimit)
	defer cancel()
	type result struct {
		folder downloadFolder
		err    error
	}
	opened := make(chan result)
	go func() {
		folder, err := openNow(dir)
		select {
		case opened <- result{folder, err}:
		case <-ctx.Done():
			folder.close()
		}
	}()
	select {
	case r := <-opened:
		return r.folder, r.err
	case <-ctx.Done():
		return downloadFolder{dir: dir}, ctx.Err()
	}
}

func openNow(dir string) (downloadFolder, error) {
	unusable := downloadFolder{dir: dir}
	if err := checkDownloadDir(dir); err != nil {
		return unusable, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return unusable, err
	}
	files, err := transfer.NewFileSink(dir, time.Now())
	if err != nil {
		root.Close()
		return unusable, err
	}
	return downloadFolder{dir, root, files}, nil
}

// inPlace reports whether dir still leads to the folder that is open.
func (f downloadFolder) inPlace() bool {
	if f.files == nil {
		return false
	}
	opened, err := f.root.Stat(".")
	if err != nil {
		return false
	}
	now, err := os.Stat(f.dir)
	return err == nil && os.SameFile(opened, now)
}

func (f downloadFolder) close() {
	if f.files != nil {
		f.files.Close()
		f.root.Close()
	}
}

// downloadSink is the Sink behind those of all engines. It passes everything on to the file
// sink of the download folder. While that folder cannot be used, it holds
// nothing and fails to store anything.
type downloadSink struct {
	mu     sync.RWMutex // guards folder; held for reading while the folder is used
	folder downloadFolder

	items sync.Mutex      // guards open
	open  map[string]bool // the items that are open in folder
}

func (s *downloadSink) current() downloadFolder {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.folder
}

// replace closes the folder and puts next in its place when change calls swap.
// While the folder is in use, or when change fails, it closes next instead and
// returns the error. No item can be opened while change runs.
func (s *downloadSink) replace(next downloadFolder, change func(swap func()) error) error {
	unused, err := next, errStoring
	if s.mu.TryLock() {
		if len(s.open) == 0 {
			err = change(func() { unused, s.folder = s.folder, next })
		}
		s.mu.Unlock()
	}
	unused.close()
	return err
}

func (s *downloadSink) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.folder.close()
	s.folder.files = nil
}

// use calls do with the file sink of the folder, unless it cannot be used.
func (s *downloadSink) use(do func(files *transfer.FileSink)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.folder.files != nil {
		do(s.folder.files)
	}
}

// setOpen notes whether an item is open. Only what use runs may call it.
func (s *downloadSink) setOpen(id string, open bool) {
	s.items.Lock()
	defer s.items.Unlock()
	if !open {
		delete(s.open, id)
		return
	}
	if s.open == nil {
		s.open = map[string]bool{}
	}
	s.open[id] = true
}

// Find implements transfer.Sink.
func (s *downloadSink) Find(c transfer.Content) (file transfer.StoredFile, found bool) {
	s.use(func(files *transfer.FileSink) { file, found = files.Find(c) })
	return file, found
}

// Held implements transfer.Sink.
func (s *downloadSink) Held(c transfer.Content) (bytes int64) {
	s.use(func(files *transfer.FileSink) { bytes = files.Held(c) })
	return bytes
}

// Open implements transfer.Sink.
func (s *downloadSink) Open(id string, c transfer.Content) (offset int64, err error) {
	err = transfer.ErrWrite
	s.use(func(files *transfer.FileSink) {
		if offset, err = files.Open(id, c); err == nil {
			s.setOpen(id, true)
		}
	})
	return offset, err
}

// Write implements transfer.Sink.
func (s *downloadSink) Write(id string, data []byte) error {
	err := transfer.ErrWrite
	s.use(func(files *transfer.FileSink) { err = files.Write(id, data) })
	return err
}

// Finish implements transfer.Sink.
func (s *downloadSink) Finish(id string) (file transfer.StoredFile, err error) {
	err = transfer.ErrWrite
	s.use(func(files *transfer.FileSink) {
		if file, err = files.Finish(id); err == nil {
			s.setOpen(id, false)
		}
	})
	return file, err
}

// Suspend implements transfer.Sink.
func (s *downloadSink) Suspend(id string) (err error) {
	s.use(func(files *transfer.FileSink) {
		err = files.Suspend(id)
		s.setOpen(id, false)
	})
	return err
}

// Discard implements transfer.Sink.
func (s *downloadSink) Discard(id string, c transfer.Content) (err error) {
	s.use(func(files *transfer.FileSink) {
		err = files.Discard(id, c)
		s.setOpen(id, false)
	})
	return err
}

// engineSink is what one engine sees of the sink that all engines share. A peer
// chooses the identifiers of its items, so a new engine can get one that an
// earlier engine is still storing: here they are different items. They can hold
// the same content, which the file sink keeps apart. The number is that of the
// engine in the state.
type engineSink struct {
	transfer.Sink
	engine int
}

// item returns the identifier of an item among those of all engines.
func (s engineSink) item(id string) string { return strconv.Itoa(s.engine) + " " + id }

// Open implements transfer.Sink.
func (s engineSink) Open(id string, c transfer.Content) (offset int64, err error) {
	return s.Sink.Open(s.item(id), c)
}

// Write implements transfer.Sink.
func (s engineSink) Write(id string, data []byte) error { return s.Sink.Write(s.item(id), data) }

// Finish implements transfer.Sink.
func (s engineSink) Finish(id string) (transfer.StoredFile, error) { return s.Sink.Finish(s.item(id)) }

// Suspend implements transfer.Sink.
func (s engineSink) Suspend(id string) error { return s.Sink.Suspend(s.item(id)) }

// Discard implements transfer.Sink.
func (s engineSink) Discard(id string, c transfer.Content) error {
	return s.Sink.Discard(s.item(id), c)
}
