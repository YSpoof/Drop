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
	events, lost, written := w.events, w.lost, w.written
	w.events, w.lost, w.written = map[string]fsnotify.Op{}, false, nil
	w.mu.Unlock()

	for _, f := range written {
		w.stored[resolveParent(f.path)] = f.fileStamp
	}
	for name, op := range events {
		w.pending[name] = true
		// A directory that was removed, renamed or replaced leaves watches that
		// are dead or carry old paths. Only a new scan sorts that out.
		if w.dirs[name] && op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
			lost = true
		}
	}
	if lost {
		w.rescan()
	}
	for _, name := range slices.Sorted(maps.Keys(w.pending)) {
		if !w.check(name) {
			delete(w.pending, name)
		}
	}
}

// rescan watches and reads everything anew. Every file found becomes pending,
// and every known file that was not found is forgotten.
func (w *Watcher) rescan() {
	for dir := range w.dirs {
		// It fails when the system has already dropped the watch.
		_ = w.notify.Remove(dir)
	}
	clear(w.dirs)
	clear(w.pending)
	if w.single {
		w.pending[w.root] = true
		return
	}
	if info, err := os.Lstat(w.root); err == nil && info.IsDir() {
		w.scan(w.root)
	}
	for _, name := range slices.Sorted(maps.Keys(w.files)) {
		if !w.pending[name] {
			w.forget(name)
		}
	}
}

// scan watches dir and then reads it, so that an entry created in between is
// found by one of the two.
func (w *Watcher) scan(dir string) {
	w.dirs[dir] = true
	watchErr := w.notify.Add(dir)
	entries, readErr := os.ReadDir(dir)
	w.noteProblem(dir, errors.Join(watchErr, readErr))
	for _, entry := range entries {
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

// noteProblem reports a folder once, until it works again.
func (w *Watcher) noteProblem(dir string, err error) {
	switch {
	case err == nil:
		delete(w.failed, dir)
	case errors.Is(err, fs.ErrNotExist): // it is gone, which is no problem
	case !w.failed[dir]:
		w.failed[dir] = true
		w.emit(WatchFailed, dir, fileStamp{})
	}
}

// check looks at one path and reports whether it must be looked at again.
func (w *Watcher) check(name string) bool {
	info, err := os.Lstat(name)
	isRoot := name == w.root
	// Below a folder, the parent must be a scanned directory, so that nothing is
	// reached through a symbolic link. The added path is exempt from the dot rule.
	inTree := isRoot || w.dirs[filepath.Dir(name)] && !hidden(filepath.Base(name))

	var stamp fileStamp
	switch {
	case inTree && err == nil && info.Mode().IsRegular() && isRoot == w.single:
		stamp = fileStamp{info.Size(), info.ModTime()}
	case w.single:
		// An editor can remove a file for a moment while it saves it, so a
		// single file must also stay missing to count as removed.
		stamp = fileStamp{size: missingSize}
	default:
		w.forget(name)
		if inTree && err == nil && info.IsDir() && !w.dirs[name] {
			w.scan(name)
		}
		return false
	}

	f := w.files[name]
	switch {
	case f == nil || !f.same(stamp):
		if f != nil && f.reported {
			w.emit(WatchChanged, name, fileStamp{})
		}
		w.files[name] = &watchedFile{fileStamp: stamp, since: w.now()}
		return true
	case f.settled:
		return false
	case w.now().Sub(f.since) < settleTime:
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
