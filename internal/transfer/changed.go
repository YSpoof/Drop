package transfer

import (
	"errors"
	"time"
)

// replaceChanged withdraws an item whose file changed since its offer. The file
// is offered again as a new item when it has settled.
func (e *Engine) replaceChanged(item *ownItem) {
	e.removeOwn(item)
	switch {
	case item.folder != nil:
		item.folder.settleAgain(item)
	case item.path == "":
		e.onEvent(AddedProblem{AddedID: item.addedID, Path: item.content.Name, Reason: ReasonRead})
	default:
		e.adding[item.addedID], e.settling[item.addedID] = true, true
		e.changed[item.id] = item.addedID
		e.launch(func() {
			again, err := e.settledFile(item.addedID, item.path)
			e.do(func() {
				delete(e.changed, item.id)
				e.onAdded(item.addedID, item.path, again, err)
				e.onSettled(item.addedID)
			})
		})
	}
}

// settledFile returns a new item for the file at path when it has stopped
// changing. It fails when the file is gone, became a folder or cannot be read,
// and when the engine has ended.
func (e *Engine) settledFile(addedID, path string) (*ownItem, error) {
	for e.settle(addedID, path) {
		if item, err := newFileItem(path); !errors.Is(err, ErrChanged) {
			return item, err
		}
	}
	return nil, ErrRead
}

// settle waits until the file at path stays as it is, and reports whether it is
// still there and no folder. It tells the loop when the file keeps changing for
// longer than the settle time.
func (e *Engine) settle(addedID, path string) bool {
	events := make(chan WatchKind, 1)
	ended := false
	cfg := WatcherConfig{Path: path, onPanic: e.onPanic, Report: func(event WatchEvent) {
		switch event.Kind {
		case WatchSettled, WatchRemoved:
			// A folder in the place of the file can report more before it is closed.
			if !ended {
				ended = true
				events <- event.Kind
			}
		case WatchReady:
			if !ended {
				e.do(func() { e.onSettled(addedID) })
			}
		}
	}}
	watcher, err := NewWatcher(cfg)
	if err != nil {
		// A program can remove a file for a moment while it saves it.
		select {
		case <-time.After(settleTime):
		case <-e.ctx.Done():
			return false
		}
		if watcher, err = NewWatcher(cfg); err != nil {
			return false
		}
	}
	defer watcher.Close()
	if !watcher.single {
		return false
	}
	select {
	case kind := <-events:
		return kind == WatchSettled
	case <-e.ctx.Done():
		return false
	}
}
