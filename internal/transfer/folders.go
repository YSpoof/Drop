package transfer

import (
	"errors"
	"path/filepath"
	"time"
)

// maxRecheckDelay is the longest time between two reads of a file that cannot
// be read. The first one comes after the settle time, and each one doubles it.
const maxRecheckDelay = time.Minute

// ownFolder is a folder whose files this side offers. The loop owns it.
type ownFolder struct {
	addedID string
	watcher *Watcher // nil until it has started
	// early has the reports of a watcher that is not accepted yet.
	early []WatchEvent
	// files has the current version of each settled file, by path. Its id is
	// empty while the file is being read.
	files map[string]*ownItem
	// ignored has the paths that are not offered as long as the folder is
	// watched.
	ignored map[string]bool
	// replaced has the item of each changed file that left the list before the
	// new version was offered, by path.
	replaced map[string]*ownItem
	// unreadable has the paths whose files could not be read, which was
	// reported, until one can be read.
	unreadable map[string]bool
	// delays has the time before the last recheck of each file that was not read
	// since its last change, by path.
	delays map[string]time.Duration
}

// AddFolder offers the files of the folder at path and of its subfolders when
// they have settled, and follows the folder until Remove or Close, also without
// a link. It returns the AddedID of the events of all these files. Their names
// begin with the name of the folder. A file that changes is withdrawn and
// offered again as a new item, and one that is gone is withdrawn, unless its
// content was already sent. AddedProblem reports a folder that cannot be read or
// is already added, and each single file that cannot be offered. A file that
// cannot be read is offered when that changes.
func (e *Engine) AddFolder(path string) (addedID string) {
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	addedID = newID()
	e.do(func() { e.startFolder(addedID, path) })
	return addedID
}

func (e *Engine) startFolder(addedID, path string) {
	e.folders[addedID] = &ownFolder{
		addedID: addedID, files: map[string]*ownItem{}, ignored: map[string]bool{},
		replaced: map[string]*ownItem{}, unreadable: map[string]bool{},
		delays: map[string]time.Duration{},
	}
	e.settling[addedID] = true
	cfg := WatcherConfig{Path: path, onPanic: e.onPanic, Report: func(event WatchEvent) {
		e.do(func() { e.onWatch(addedID, event) })
	}}
	if e.watch != nil {
		e.watch(&cfg)
	}
	e.lookup <- func() {
		if e.ctx.Err() != nil {
			return
		}
		watcher, err := NewWatcher(cfg)
		if err == nil && watcher.single {
			watcher.Close()
			err = ErrRead
		}
		if !e.hand(func() { e.onFolderStarted(addedID, path, watcher, err) }) && err == nil {
			watcher.Close()
		}
	}
}

// onFolderStarted takes the watcher of an added folder, or the reason why there
// is none.
func (e *Engine) onFolderStarted(addedID, path string, watcher *Watcher, err error) {
	folder := e.folders[addedID]
	switch {
	case folder == nil && err == nil: // removed in the meantime
		e.launch(watcher.Close)
	case folder == nil:
	case err != nil:
		e.rejectFolder(folder, path, ReasonRead)
	case e.isWatched(watcher.root):
		e.launch(watcher.Close)
		e.rejectFolder(folder, path, ReasonDuplicate)
	default:
		folder.watcher = watcher
		for path, file := range e.stored {
			watcher.Written(path, file.Size, file.ModTime)
		}
		for _, event := range folder.early {
			e.onWatch(addedID, event)
		}
		folder.early = nil
	}
}

// isWatched reports whether the folder at root, a path without symbolic links,
// is already added.
func (e *Engine) isWatched(root string) bool {
	for _, folder := range e.folders {
		if folder.watcher != nil && folder.watcher.root == root {
			return true
		}
	}
	return false
}

// rejectFolder forgets an added folder that is not watched, and says why.
func (e *Engine) rejectFolder(folder *ownFolder, path, reason string) {
	e.closeFolder(folder)
	e.onEvent(AddedProblem{AddedID: folder.addedID, Path: path, Reason: reason})
	e.onSettled(folder.addedID)
}

// closeFolder forgets a folder and stops watching it. Its items stay.
func (e *Engine) closeFolder(folder *ownFolder) {
	delete(e.folders, folder.addedID)
	clear(folder.files) // so that those that are being read are dropped
	if folder.watcher != nil {
		e.launch(folder.watcher.Close) // it can wait for the disk
	}
}

// closeFolders is closeFolder for all of them.
func (e *Engine) closeFolders() {
	for _, folder := range e.folders {
		e.closeFolder(folder)
	}
}

func (e *Engine) onWatch(addedID string, event WatchEvent) {
	folder := e.folders[addedID]
	if folder == nil {
		return
	}
	if folder.watcher == nil {
		folder.early = append(folder.early, event) // it may be a duplicate
		return
	}
	switch event.Kind {
	case WatchSettled:
		e.readFile(folder, event)
	case WatchChanged:
		e.dropFile(folder, event.Path)
	case WatchRemoved:
		e.dropFile(folder, event.Path)
		delete(folder.replaced, event.Path)
		delete(folder.unreadable, event.Path)
	case WatchFailed:
		e.onEvent(AddedProblem{AddedID: addedID, Path: event.Path, Reason: ReasonWatch})
	case WatchReady:
		e.onSettled(addedID)
	}
}

// readFile makes the lookup worker read what the offer of a settled file needs.
func (e *Engine) readFile(folder *ownFolder, event WatchEvent) {
	if folder.ignored[event.Path] {
		return
	}
	if len(event.Name) > maxNameBytes {
		folder.ignored[event.Path] = true
		e.onEvent(AddedProblem{AddedID: folder.addedID, Path: event.Path, Reason: ReasonName})
		return
	}
	item := &ownItem{folder: folder, path: event.Path, stamp: fileStamp{event.Size, event.ModTime}}
	folder.files[item.path] = item
	received := make(chan struct{})
	if len(e.finishing) > 0 {
		// The file may be one that a final step has moved here. The loop knows
		// that at the latest when the receive worker is done with the step.
		e.receiver <- func() { close(received) }
	} else {
		close(received)
	}
	e.lookup <- func() {
		select {
		case <-received:
		case <-e.ctx.Done():
		}
		if e.ctx.Err() != nil {
			return
		}
		source, err := NewFileSource(event.Path, event.Name)
		if err == nil && !item.stamp.same(fileStamp{source.content.Size, source.modTime}) {
			err = ErrChanged
		}
		e.hand(func() { e.onFileRead(item, source, err) })
	}
}

func (e *Engine) onFileRead(item *ownItem, source *FileSource, err error) {
	folder := item.folder
	file, stored := e.stored[item.path]
	switch {
	case folder.files[item.path] != item: // changed, gone or removed in the meantime
	case stored && item.stamp.same(fileStamp{file.Size, file.ModTime}):
		// It settled before Written told the watcher that it was received.
		delete(folder.files, item.path)
	case err == nil:
		delete(folder.replaced, item.path)
		delete(folder.unreadable, item.path)
		delete(folder.delays, item.path)
		item.source, item.content = source, source.Content()
		e.addItem(folder.addedID, item)
	case errors.Is(err, ErrChanged):
		folder.settleAgain(item)
	default:
		if !folder.unreadable[item.path] {
			folder.unreadable[item.path] = true
			e.onEvent(AddedProblem{AddedID: folder.addedID, Path: item.path, Reason: ReasonRead})
		}
		folder.settleAgain(item)
	}
}

// dropFile withdraws a file that changed or is gone. An item whose content was
// sent completely stays, also when the link was lost before the ack, but its file
// cannot be sent again.
func (e *Engine) dropFile(folder *ownFolder, path string) {
	item := folder.files[path]
	delete(folder.files, path)
	delete(folder.delays, path)
	switch {
	case item == nil || item.id == "":
	case item.holder != "":
		item.stale = true
	default:
		e.removeOwn(item)
	}
}

// settleAgain forgets a file that could not be read or did not equal the last
// report of the watcher, which has to report it once more. The watcher may not
// see what changed, such as a file that was moved away and back. As long as it
// sees nothing and the file cannot be read, the reports come less and less often.
func (f *ownFolder) settleAgain(item *ownItem) {
	if f.files[item.path] == item {
		delete(f.files, item.path)
		delay := min(max(settleTime, 2*f.delays[item.path]), maxRecheckDelay)
		f.delays[item.path] = delay
		f.watcher.recheckAfter(item.path, item.stamp, delay)
	}
}

// ignore stops offering the file of an item that the user removed, unless the
// item is only an old version of it.
func (f *ownFolder) ignore(item *ownItem) {
	if item.stale {
		return
	}
	delete(f.files, item.path)
	delete(f.replaced, item.path)
	f.ignored[item.path] = true
}

// onSettled notes that offersEnd does not have to wait for an added path
// anymore. What was found there is offered already or is being read.
func (e *Engine) onSettled(addedID string) {
	delete(e.settling, addedID)
	if c := e.conn; c != nil && c.awaited[addedID] {
		delete(c.awaited, addedID)
		e.endFirstOffers(c)
	}
}

// onFileStored keeps a received file from being offered back by a folder that
// contains the download directory, now or when it is added later. It runs before
// the final step of the file counts as ended, which readFile waits for.
func (e *Engine) onFileStored(file StoredFile) {
	if file.Path == "" {
		return // no folder can contain it
	}
	e.stored[file.Path] = file
	for _, folder := range e.folders {
		if folder.watcher != nil {
			// A watcher ignores the paths outside its folder.
			folder.watcher.Written(file.Path, file.Size, file.ModTime)
		}
	}
}
