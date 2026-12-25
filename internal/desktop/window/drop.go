package window

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"time"
)

const (
	// maxDropped is the largest batch of dropped objects that the page keeps.
	maxDropped = 500
	// dropLimit is the longest time for reading the paths of one batch.
	dropLimit = 20 * time.Second
)

var errNoBatch = errors.New("the page holds no such batch")

// drops counts the reads, so that each one has its own group of objects.
var drops atomic.Uint64

// DroppedPaths returns the paths on the disk of the objects that the loaded page
// keeps in dropBatches.get(batch). The browser tells them, never the page. The
// result has count entries, at least 0 and at most 500. An entry is empty when
// the object has no path, as a File made by a script, or could not be read, as
// after a reload or while the browser is started again. A path can lead to a
// file that is gone meanwhile.
//
// The error says why entries are empty that the browser was not asked about or
// refused to tell; the entries are valid also then. Each call to the browser
// ends after 10 seconds and the whole read after 20 seconds, or a few seconds
// later when the browser stops reading its pipe. It can be called from any
// goroutine, after Load.
func (w *Window) DroppedPaths(ctx context.Context, batch int64, count int) ([]string, error) {
	paths := make([]string, min(max(count, 0), maxDropped))
	ctx, cancel := context.WithTimeout(ctx, dropLimit)
	defer cancel()
	select {
	case r := <-w.current:
		return paths, r.readPaths(ctx, batch, paths)
	case <-w.done:
		return paths, errWindowGone
	case <-ctx.Done():
		return paths, context.Cause(ctx)
	}
}

// readPaths fills in the path of each object of a batch that has one.
func (r *running) readPaths(ctx context.Context, batch int64, paths []string) error {
	group := "drop" + strconv.FormatUint(drops.Add(1), 10)
	// Also after a call that got no answer in time: the browser handles the
	// commands of a page in order, so the release comes after whatever still
	// creates objects. It fails only at the end of the pipe.
	defer r.pipe.send(r.session, "Runtime.releaseObjectGroup", map[string]string{"objectGroup": group})

	var evaluated struct {
		Result struct {
			ObjectID string `json:"objectId"`
		} `json:"result"`
	}
	// The expression holds nothing from the page but a number.
	expression := "globalThis.dropBatches?.get(" + strconv.FormatInt(batch, 10) + ")"
	params := map[string]any{"expression": expression, "objectGroup": group}
	if err := r.pipe.call(ctx, r.session, "Runtime.evaluate", params, &evaluated); err != nil {
		return err
	}
	if evaluated.Result.ObjectID == "" {
		return errNoBatch
	}

	var batched struct {
		Properties []struct {
			Name  string `json:"name"`
			Value struct {
				ObjectID string `json:"objectId"`
			} `json:"value"`
		} `json:"result"`
	}
	params = map[string]any{"objectId": evaluated.Result.ObjectID, "ownProperties": true}
	if err := r.pipe.call(ctx, r.session, "Runtime.getProperties", params, &batched); err != nil {
		return err
	}

	var refused error
	for _, property := range batched.Properties {
		position, err := strconv.Atoi(property.Name)
		if err != nil || position < 0 || position >= len(paths) || property.Value.ObjectID == "" {
			continue
		}
		var file struct {
			Path string `json:"path"`
		}
		err = r.pipe.call(ctx, r.session, "DOM.getFileInfo", map[string]string{"objectId": property.Value.ObjectID}, &file)
		// A refusal is about this object. Without an answer, the rest has none.
		if _, ok := errors.AsType[*protocolError](err); ok {
			refused = cmp.Or(refused, err)
		} else if err != nil {
			return err
		}
		paths[position] = file.Path
	}
	return refused
}
