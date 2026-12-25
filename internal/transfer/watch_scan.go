package transfer

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fsnotify/fsnotify"
)

// step takes what arrived since the last tick and looks at the pending paths.
func (w *Watcher) step() {
	w.mu.Lock()
	events, lost, written, recheck := w.events, w.lost, w.written, w.recheck
	w.events, w.lost, w.written, w.recheck = map[string]fsnotify.Op{}, false, nil, nil
	w.mu.Unlock()

	for _, f := range written {
		w.exempt(resolveParent(f.path), f.fileStamp)
	}
	for _, f := range recheck {
		if known := w.files[f.path]; known != nil && known.reported && known.same(f.fileStamp) {
			known.settled, known.since, known.delay = false, w.now(), f.delay
			w.pending[f.path] = true
		}
	}
	for name, op := range events {
		w.pending[name] = true
		// A directory that was removed, renamed or replaced leaves watches that
		// are dead or carry old paths. Only a new scan sorts that out.
		if w.dirs[name] && op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
			lost = true
		}
	}
	polling := !w.single && w.notify == nil
	if lost || polling && w.now().Sub(w.scanned) >= w.pollInterval {
		w.rescan()
	}
	// Decided before the files are looked at, so that each file of the first
	// scan has had a full settle time when WatchReady follows them.
	due := !w.ready && !w.scanEnd.IsZero() && w.now().Sub(w.scanEnd) >= settleTime
	for _, name := range slices.Sorted(maps.Keys(w.pending)) {
		if w.stopped() {
			return
		}
		if !w.check(name) {
			delete(w.pending, name)
		}
	}
	switch {
	case w.scanEnd.IsZero():
		w.scanEnd = w.now()
	case due:
		w.ready = true
		w.emit(WatchReady, w.root, fileStamp{})
	}
}

// exempt notes a file that the caller wrote, and takes its report back if that
// came first.
func (w *Watcher) exempt(name string, stamp fileStamp) {
	w.stored[name] = stamp
	if f := w.files[name]; f != nil && f.reported && f.same(stamp) {
		f.reported = false
		w.emit(WatchRemoved, name, fileStamp{})
	}
}

// rescan watches and reads everything anew. It is the first scan, the one
// after lost events and the poll. Every file found becomes pending, and every
// known file that was not found is forgotten, unless its folder cannot be read.
func (w *Watcher) rescan() {
	if w.notify != nil {
		for dir := range w.dirs {
			// It fails when the system has already dropped the watch.
			_ = w.notify.Remove(dir)
		}
	}
	clear(w.dirs)
	clear(w.pending)
	w.unread = nil
	w.scanned = w.now()
	if w.single {
		w.pending[w.root] = true
		return
	}
	switch info, err := w.lstat(w.root); {
	case err == nil && info.IsDir():
		w.scan(w.root)
	case err == nil || errors.Is(err, fs.ErrNotExist):
		// The watches went with the folder, so only polling finds a new one.
		w.stopNotify()
	default:
		w.unread = append(w.unread, w.root)
		w.noteProblem(w.root, err)
	}
	for _, name := range slices.Sorted(maps.Keys(w.files)) {
		if !w.pending[name] && !w.belowUnread(name) {
			w.forget(name)
		}
	}
}

// belowUnread reports whether name lies in a folder that the last scan could
// not read, so nothing says that it is gone.
func (w *Watcher) belowUnread(name string) bool {
	return slices.ContainsFunc(w.unread, func(dir string) bool {
		sep := string(filepath.Separator)
		return strings.HasPrefix(name, strings.TrimSuffix(dir, sep)+sep)
	})
}

// scan watches dir and then reads it, so that an entry created in between is
// found by one of the two.
func (w *Watcher) scan(dir string) {
	w.dirs[dir] = true
	var watchErr error
	if w.notify != nil {
		watchErr = w.notify.Add(dir)
	}
	entries, readErr := os.ReadDir(dir)
	if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
		w.unread = append(w.unread, dir)
	}
	w.noteProblem(dir, errors.Join(watchErr, readErr))
	for _, entry := range entries {
		if w.stopped() {
			return
		}
		if hidden(entry.Name()) {
			continue
		}
		name := filepath.Join(dir, entry.Name())
		switch {
		case entry.IsDir():
			w.scan(name)
		case entry.Type().IsRegular():
			w.pending[name] = true
		}
	}
}

// noteProblem turns to polling when a folder cannot be watched or read, and
// reports the folder once, until it works again.
func (w *Watcher) noteProblem(dir string, err error) {
	switch {
	case err == nil:
		delete(w.failed, dir)
	case errors.Is(err, fs.ErrNotExist): // it is gone, which is no problem
		if dir == w.root {
			w.stopNotify() // renamed or removed since rescan found it
		}
	default:
		w.stopNotify()
		if !w.failed[dir] {
			w.failed[dir] = true
			w.emit(WatchFailed, dir, fileStamp{})
		}
	}
}

// check looks at one path and reports whether it must be looked at again.
func (w *Watcher) check(name string) bool {
	isRoot := name == w.root
	// Below a folder, the parent must be a scanned directory, so that nothing is
	// reached through a symbolic link. The added path is exempt from the dot rule.
	if !isRoot && (!w.dirs[filepath.Dir(name)] || hidden(filepath.Base(name))) {
		if !w.belowUnread(name) {
			w.forget(name)
		}
		return false
	}
	info, err := w.lstat(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return true // the file may well be there
	}

	var stamp fileStamp
	var mode fs.FileMode
	switch {
	case err == nil && info.Mode().IsRegular() && isRoot == w.single:
		stamp, mode = fileStamp{info.Size(), info.ModTime()}, info.Mode()
	case w.single:
		// An editor can remove a file for a moment while it saves it, so a
		// single file must also stay missing to count as removed.
		stamp = fileStamp{size: missingSize}
	default:
		w.forget(name)
		if err == nil && info.IsDir() && !w.dirs[name] {
			w.scan(name)
		}
		return false
	}

	f := w.files[name]
	rechecked := f != nil && f.reported && !f.settled
	switch {
	case f == nil || !f.same(stamp) || rechecked && f.mode != mode:
		if f != nil && f.reported {
			w.emit(WatchChanged, name, fileStamp{})
		}
		w.files[name] = &watchedFile{fileStamp: stamp, mode: mode, since: w.now(), delay: settleTime}
		return true
	case f.settled:
		return false
	case w.now().Sub(f.since) < f.delay || stamp.size != missingSize && w.writing(name):
		return true
	}
	f.settled = true
	if f.size == missingSize {
		w.emit(WatchRemoved, name, fileStamp{})
		return false
	}
	if stored, ok := w.stored[name]; !ok || !stored.same(stamp) {
		f.reported = true
		w.emit(WatchSettled, name, stamp)
	}
	return false
}

// forget drops what is known about a file that is gone.
func (w *Watcher) forget(name string) {
	f := w.files[name]
	delete(w.files, name)
	if f != nil && f.reported {
		w.emit(WatchRemoved, name, fileStamp{})
	}
}

func (w *Watcher) emit(kind WatchKind, name string, stamp fileStamp) {
	// A scan that Close cut short did not find files that are still there.
	if w.stopped() {
		return
	}
	// Rel cannot fail: every path is the root or was joined to it.
	rel, _ := filepath.Rel(w.root, name)
	w.report(WatchEvent{
		Kind: kind,
		// A name that is not valid UTF-8 cannot be sent as it is.
		Name:    strings.ToValidUTF8(path.Join(w.base, filepath.ToSlash(rel)), "\uFFFD"),
		Path:    name,
		Size:    stamp.size,
		ModTime: stamp.modTime,
	})
}

func hidden(name string) bool {
	return strings.HasPrefix(name, ".")
}

// resolveParent returns name as the watcher spells paths: absolute, and without
// symbolic links on the way to the file.
func resolveParent(name string) string {
	if abs, err := filepath.Abs(name); err == nil {
		name = abs
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(name)); err == nil {
		name = filepath.Join(dir, filepath.Base(name))
	}
	return name
}
