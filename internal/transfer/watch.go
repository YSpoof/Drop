package transfer

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	watchTick = 250 * time.Millisecond
	// pollInterval is how often a folder without fsnotify is scanned.
	pollInterval = 2 * time.Second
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
	// settled again once it stops changing. New permissions count as a change
	// while the file waits for a Recheck.
	WatchChanged
	// WatchRemoved reports that a settled file was removed or renamed, or that
	// Written named it after it was reported.
	WatchRemoved
	// WatchFailed reports a folder that cannot be watched or read. The added
	// folder is polled from then on.
	WatchFailed
	// WatchReady comes once, a settle time after the first scan: every file of
	// that scan was then reported as settled or is still changing.
	WatchReady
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
	// Poll scans a folder again and again instead of using fsnotify. It is
	// always on for Windows, where an fsnotify watch holds the folder open.
	Poll bool
	// PollInterval is the time between two such scans. Zero means 2 seconds.
	PollInterval time.Duration

	// onPanic is what guard needs, or nil.
	onPanic func(value any)

	// Tests replace these.
	newNotify func() (*fsnotify.Watcher, error)
	lstat     func(string) (fs.FileInfo, error)
	writing   func(string) bool
}

// Watcher reports the files of an added path once they are settled.
//
// A folder is watched with its subfolders until Close, with fsnotify or by
// polling. A folder that cannot be read keeps its files. Entries whose name
// begins with a dot, symbolic links and special files are skipped. A renamed
// file is reported as removed and as a new file. When the folder itself is
// removed or renamed, its files are reported as removed, and a folder that
// appears at its path later is found by polling.
//
// A single file is not watched for changes. It is reported once, as settled, or
// as removed when it stayed missing for the settle time.
type Watcher struct {
	root         string // absolute, without symbolic links
	base         string // first segment of every name
	single       bool
	report       func(WatchEvent)
	now          func() time.Time
	pollInterval time.Duration
	lstat        func(string) (fs.FileInfo, error)
	writing      func(string) bool

	stop     chan struct{}
	stopOnce sync.Once
	running  sync.WaitGroup

	mu      sync.Mutex // guards events, lost, written and recheck
	events  map[string]fsnotify.Op
	lost    bool // the next tick scans everything again
	written []reportedFile
	recheck []recheckedFile

	// The goroutine of run owns the fields below.
	notify  *fsnotify.Watcher // nil for a single file and when polling
	scanned time.Time         // when the last scan of everything began
	scanEnd time.Time         // when the first scan ended
	ready   bool              // WatchReady was reported
	unread  []string          // directories the last scan could not read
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
	mode     fs.FileMode   // when the stamp was first seen
	since    time.Time     // when the stamp was first seen, or the last recheck
	delay    time.Duration // from since until the file is settled
	settled  bool
	reported bool // stays true during a recheck
}

// reportedFile is a file as the caller of the watcher knows it.
type reportedFile struct {
	path string
	fileStamp
}

// recheckedFile is a file to report again after the delay.
type recheckedFile struct {
	reportedFile
	delay time.Duration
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
		root:         root,
		base:         base,
		single:       !info.IsDir(),
		report:       cfg.Report,
		now:          cfg.Now,
		pollInterval: cfg.PollInterval,
		lstat:        cfg.lstat,
		writing:      cfg.writing,
		stop:         make(chan struct{}),
		events:       map[string]fsnotify.Op{},
		lost:         true, // the first scan
		files:        map[string]*watchedFile{},
		pending:      map[string]bool{},
		dirs:         map[string]bool{},
		failed:       map[string]bool{},
		stored:       map[string]fileStamp{},
	}
	if w.now == nil {
		w.now = time.Now
	}
	if w.pollInterval == 0 {
		w.pollInterval = pollInterval
	}
	if w.lstat == nil {
		w.lstat = os.Lstat
	}
	if w.writing == nil {
		w.writing = heldByWriter
	}
	var startErr error
	if !w.single && !cfg.Poll && runtime.GOOS != "windows" {
		newNotify := cfg.newNotify
		if newNotify == nil {
			newNotify = fsnotify.NewWatcher
		}
		var notify *fsnotify.Watcher
		if notify, startErr = newNotify(); startErr == nil {
			w.notify = notify
			w.running.Go(func() {
				defer guard(cfg.onPanic)
				w.collect(notify)
			})
		}
	}
	w.running.Go(func() {
		defer guard(cfg.onPanic)
		w.run(cfg.Ticks, startErr)
	})
	return w, nil
}

// Written tells the watcher that the caller stored the file at name, which has
// this size and modification time on disk. The watcher does not report the
// file while it keeps them, and reports it as removed if it did so already.
// Written does not block and may be called from Report.
func (w *Watcher) Written(name string, size int64, modTime time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.written = append(w.written, reportedFile{name, fileStamp{size, modTime}})
}

// Recheck tells the watcher that the caller found the file at the path of a
// WatchSettled event different from that event, or not there. The watcher
// reports the file as settled again after the settle time, also when it is as
// before by then. If it has seen the change itself, it goes on as usual.
// Recheck does not block and may be called from Report.
func (w *Watcher) Recheck(path string, size int64, modTime time.Time) {
	w.recheckAfter(path, fileStamp{size, modTime}, settleTime)
}

// recheckAfter is Recheck with another time than the settle time. A change ends
// the delay.
func (w *Watcher) recheckAfter(path string, stamp fileStamp, delay time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.recheck = append(w.recheck, recheckedFile{reportedFile{path, stamp}, delay})
}

// Close stops the watcher and waits until its goroutines have ended. No call of
// Report follows.
func (w *Watcher) Close() {
	w.stopOnce.Do(func() { close(w.stop) })
	w.running.Wait()
}

// stopped reports whether Close was called.
func (w *Watcher) stopped() bool {
	select {
	case <-w.stop:
		return true
	default:
		return false
	}
}

// collect only records what fsnotify says, so that a long scan does not make
// the system lose events. It ends when fsnotify is closed.
func (w *Watcher) collect(notify *fsnotify.Watcher) {
	for {
		select {
		case event, ok := <-notify.Events:
			if !ok {
				return
			}
			w.mu.Lock()
			w.events[filepath.Clean(event.Name)] |= event.Op
			w.mu.Unlock()
		case _, ok := <-notify.Errors:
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

// stopNotify closes fsnotify, if it is in use. A folder is then polled.
func (w *Watcher) stopNotify() {
	if w.notify != nil {
		_ = w.notify.Close()
		w.notify = nil
	}
}

func (w *Watcher) run(ticks <-chan time.Time, startErr error) {
	defer w.stopNotify()
	w.noteProblem(w.root, startErr)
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
