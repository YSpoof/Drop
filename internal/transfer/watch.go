package transfer

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	watchTick = 250 * time.Millisecond
	// settleTime is how long size and modification time must stay equal before
	// a file is settled.
	settleTime = time.Second
	// missingSize stands for a single file that is not there.
	missingSize = -1
)

// WatchKind says what a WatchEvent reports.
type WatchKind int

const (
	// WatchSettled reports a file that has not changed for a second.
	WatchSettled WatchKind = iota + 1
	// WatchChanged reports that a settled file changed. It is reported as
	// settled again once it stops changing.
	WatchChanged
	// WatchRemoved reports that a settled file was removed or renamed.
	WatchRemoved
	// WatchFailed reports a folder that cannot be watched. The files found in
	// it are still reported.
	WatchFailed
)

// WatchEvent is one fact about an added path.
type WatchEvent struct {
	Kind WatchKind
	// Name starts with the name of the added path and has "/" separators.
	Name string
	// Path is absolute and leads through no symbolic link.
	Path string
	// Size and ModTime are set for WatchSettled only.
	Size    int64
	ModTime time.Time
}

// WatcherConfig configures a Watcher.
type WatcherConfig struct {
	// Path is the added folder or file.
	Path string
	// Report receives the events, one call at a time, from the goroutine of the
	// watcher. Close waits for a running call, so Report must neither call Close
	// nor wait for a goroutine that is calling it.
	Report func(WatchEvent)
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// Ticks makes the watcher look at the files that are not settled. Nil means
	// a tick every 250 milliseconds.
	Ticks <-chan time.Time
}

// Watcher reports the files of an added path once they are settled.
//
// A folder is watched with its subfolders until Close. Entries whose name
// begins with a dot, symbolic links and special files are skipped. A renamed
// file is reported as removed and as a new file. When the folder itself is
// removed or renamed, its files are reported as removed and nothing follows.
//
// A single file is not watched for changes. It is reported once, as settled, or
// as removed when it stayed missing for the settle time.
type Watcher struct {
	root   string // absolute, without symbolic links
	base   string // first segment of every name
	single bool
	report func(WatchEvent)
	now    func() time.Time
	notify *fsnotify.Watcher // nil for a single file

	stop     chan struct{}
	stopOnce sync.Once
	running  sync.WaitGroup

	mu      sync.Mutex // guards events, lost and written
	events  map[string]fsnotify.Op
	lost    bool // the next tick scans everything again
	written []writtenFile

	// The goroutine of run owns the fields below.
	files   map[string]*watchedFile
	pending map[string]bool // paths to look at on the next tick
	dirs    map[string]bool // the directories of the last scan
	failed  map[string]bool // directories reported with WatchFailed
	stored  map[string]fileStamp
}

// fileStamp is what tells whether a file changed.
type fileStamp struct {
	size    int64
	modTime time.Time
}

func (s fileStamp) same(o fileStamp) bool {
	return s.size == o.size && s.modTime.Equal(o.modTime)
}

type watchedFile struct {
	fileStamp
	since    time.Time // when the stamp was first seen
	settled  bool
	reported bool
}

type writtenFile struct {
	path string
	fileStamp
}

// NewWatcher starts watching a folder or a file. The first scan runs in the
// background, and its files are reported as they settle.
func NewWatcher(cfg WatcherConfig) (*Watcher, error) {
	chosen, err := filepath.Abs(cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("watch %s: %w", cfg.Path, err)
	}
	// The chosen path may be a symbolic link. Its name stays the one of the link.
	root, err := filepath.EvalSymlinks(chosen)
	if err != nil {
		return nil, fmt.Errorf("watch %s: %w", cfg.Path, err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("watch %s: %w", cfg.Path, err)
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("watch %s: not a file or folder", cfg.Path)
	}
	base := filepath.Base(chosen)
	if base == string(filepath.Separator) {
		base = "" // the root of a file system has no name
	}
	w := &Watcher{
		root:    root,
		base:    base,
		single:  !info.IsDir(),
		report:  cfg.Report,
		now:     cfg.Now,
		stop:    make(chan struct{}),
		events:  map[string]fsnotify.Op{},
		lost:    true, // the first scan
		files:   map[string]*watchedFile{},
		pending: map[string]bool{},
		dirs:    map[string]bool{},
		failed:  map[string]bool{},
		stored:  map[string]fileStamp{},
	}
	if w.now == nil {
		w.now = time.Now
	}
	if !w.single {
		if w.notify, err = fsnotify.NewWatcher(); err != nil {
			return nil, fmt.Errorf("watch %s: %w", cfg.Path, err)
		}
		w.running.Go(w.collect)
	}
	w.running.Go(func() { w.run(cfg.Ticks) })
	return w, nil
}

// Written tells the watcher that the caller stored the file at name, which has
// this size and modification time on disk. The watcher does not report the
// file while it keeps them. Written does not block and may be called from
// Report.
func (w *Watcher) Written(name string, size int64, modTime time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.written = append(w.written, writtenFile{name, fileStamp{size, modTime}})
}

// Close stops the watcher and waits until its goroutines have ended. No call of
// Report follows.
func (w *Watcher) Close() {
	w.stopOnce.Do(func() { close(w.stop) })
	w.running.Wait()
}

// collect only records what fsnotify says, so that a long scan does not make
// the system lose events. It ends when fsnotify is closed.
func (w *Watcher) collect() {
	for {
		select {
		case event, ok := <-w.notify.Events:
			if !ok {
				return
			}
			w.mu.Lock()
			w.events[filepath.Clean(event.Name)] |= event.Op
			w.mu.Unlock()
		case _, ok := <-w.notify.Errors:
			if !ok {
				return
			}
			// An overflow or any other error can mean lost events.
			w.rescanOnNextTick()
		}
	}
}

func (w *Watcher) rescanOnNextTick() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lost = true
}

func (w *Watcher) run(ticks <-chan time.Time) {
	if w.notify != nil {
		defer w.notify.Close()
	}
	if ticks == nil {
		ticker := time.NewTicker(watchTick)
		defer ticker.Stop()
		ticks = ticker.C
	}
	for {
		w.step()
		select {
		case <-w.stop:
			return
		case <-ticks:
		}
	}
}
