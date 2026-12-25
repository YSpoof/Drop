package window

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// scriptedWindow is a window whose browser is the test. It serves one call of
// DroppedPaths.
func scriptedWindow(t *testing.T) (*Window, *peer) {
	t.Helper()
	p, browser := newTestPipe(t)
	w := &Window{current: make(chan *running, 1), done: make(chan struct{})}
	w.current <- &running{pipe: p, session: "S"}
	return w, browser
}

// scriptedPath is the path of the object at a position of a scripted batch.
func scriptedPath(position int) string { return "/dropped/" + strconv.Itoa(position) }

// serveBatch answers the commands of one read of a batch with this many objects
// until it releases them. The change function gets the usual answer and returns
// the one to send, or nothing for no answer. Commands without an answer get the
// usual one after the release, too late. The channel is closed at the end.
func serveBatch(t *testing.T, browser *peer, objects int, change func(method, usual string) string) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		var group string
		var late []string
		for {
			c, ok := browser.next()
			if !ok {
				t.Error("the objects were not released")
				return
			}
			var params struct {
				Group    string `json:"objectGroup"`
				ObjectID string `json:"objectId"`
			}
			if err := json.Unmarshal(c.Params, &params); err != nil || c.SessionID != "S" {
				t.Errorf("command %+v: %v", c, err)
			}
			var usual string
			switch c.Method {
			case "Runtime.evaluate":
				group = params.Group
				usual = `"result":{"result":{"type":"object","objectId":"batch"}}`
			case "Runtime.getProperties":
				var list strings.Builder
				for i := range objects {
					fmt.Fprintf(&list, `{"name":"%d","value":{"type":"object","objectId":"%d"}},`, i, i)
				}
				usual = `"result":{"result":[` + list.String() + `{"name":"length","value":{"type":"number"}}]}`
			case "DOM.getFileInfo":
				position, err := strconv.Atoi(params.ObjectID)
				if err != nil {
					t.Errorf("object %q", params.ObjectID)
				}
				usual = fmt.Sprintf(`"result":{"path":%q}`, scriptedPath(position))
			case "Runtime.releaseObjectGroup":
				if group == "" || params.Group != group {
					t.Errorf("released %q, want %q", params.Group, group)
				}
				for _, message := range late {
					browser.write("%s", message)
				}
				return
			default:
				t.Errorf("command %q", c.Method)
			}
			if answer := change(c.Method, usual); answer != "" {
				browser.write(`{"id":%d,%s}`, c.ID, answer)
			} else {
				late = append(late, fmt.Sprintf(`{"id":%d,%s}`, c.ID, usual))
			}
		}
	}()
	return done
}

func TestDroppedPathsAreAllEmptyWhenTheBrowserRefusesGetFileInfo(t *testing.T) {
	w, browser := scriptedWindow(t)
	asked := 0
	done := serveBatch(t, browser, 3, func(method, usual string) string {
		if method != "DOM.getFileInfo" {
			return usual
		}
		asked++
		return `"error":{"code":-32601,"message":"'DOM.getFileInfo' wasn't found"}`
	})
	paths, err := w.DroppedPaths(t.Context(), 1, 3)
	if !slices.Equal(paths, []string{"", "", ""}) {
		t.Errorf("paths %q", paths)
	}
	if refused, ok := errors.AsType[*protocolError](err); !ok || refused.Code != -32601 {
		t.Errorf("error %v", err)
	}
	receive(t, done)
	if asked != 3 {
		t.Errorf("asked about %d objects", asked)
	}
}

// TestDroppedPathsEndWhenTheBrowserStopsAnswering shows the limit of each call,
// that the paths read before it stay, and that the objects are released, also
// those of an answer that comes after that.
func TestDroppedPathsEndWhenTheBrowserStopsAnswering(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		silentAt string
		answers  int // calls of this method that are answered first
		want     []string
	}{
		{"Runtime.evaluate", 0, []string{"", "", ""}},
		{"Runtime.getProperties", 0, []string{"", "", ""}},
		{"DOM.getFileInfo", 1, []string{scriptedPath(0), "", ""}},
	} {
		t.Run(test.silentAt, func(t *testing.T) {
			t.Parallel()
			w, browser := scriptedWindow(t)
			calls := 0
			done := serveBatch(t, browser, 3, func(method, usual string) string {
				if method == test.silentAt {
					if calls++; calls > test.answers {
						return ""
					}
				}
				return usual
			})
			start := time.Now()
			paths, err := w.DroppedPaths(t.Context(), 1, 3)
			if took := time.Since(start); took < callLimit || took > callLimit+slack {
				t.Errorf("the call took %v, want %v", took, callLimit)
			}
			if !errors.Is(err, context.DeadlineExceeded) || !slices.Equal(paths, test.want) {
				t.Errorf("paths %q, error %v", paths, err)
			}
			receive(t, done)
		})
	}
}

// TestDroppedPathsEndAfterTheirLimitWithASlowBrowser shows that many answers,
// each one in time, cannot hold the caller.
func TestDroppedPathsEndAfterTheirLimitWithASlowBrowser(t *testing.T) {
	t.Parallel()
	w, browser := scriptedWindow(t)
	done := serveBatch(t, browser, 20, func(method, usual string) string {
		if method == "DOM.getFileInfo" {
			time.Sleep(3 * time.Second)
		}
		return usual
	})
	start := time.Now()
	paths, err := w.DroppedPaths(t.Context(), 1, 20)
	if took := time.Since(start); took < dropLimit || took > dropLimit+slack {
		t.Errorf("the read took %v, want %v", took, dropLimit)
	}
	if !errors.Is(err, context.DeadlineExceeded) || paths[0] != scriptedPath(0) || paths[19] != "" {
		t.Errorf("paths %q, error %v", paths, err)
	}
	receive(t, done)
}
