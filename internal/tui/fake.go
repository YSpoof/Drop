package tui

import (
	"context"
	"strconv"
	"strings"
	"sync"
)

// FakeSession is the test double of Session. It replaces the network: it
// records what is asked of it, and the test emits the events. It is not in a
// test file because the tests of quick mode in cmd/drop use it too.
type FakeSession struct {
	// DownloadDir is the folder the session was created with.
	DownloadDir string
	// EndHangs makes End wait until its context has ended.
	EndHangs bool

	emit func(Event)

	mu    sync.Mutex
	added int
	calls []string
}

// Emit reports events as the engine does.
func (f *FakeSession) Emit(events ...Event) {
	for _, e := range events {
		f.emit(e)
	}
}

// Calls returns the calls so far, such as "host", "join 4821" and "pull 1 2":
// the name of the method and its arguments, separated by spaces.
func (f *FakeSession) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *FakeSession) record(name string, args ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, strings.Join(append([]string{name}, args...), " "))
}

func (f *FakeSession) add(name, path string) string {
	f.record(name, path)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added++
	return "added" + strconv.Itoa(f.added)
}

// Host records "host".
func (f *FakeSession) Host() { f.record("host") }

// Join records "join" with the code.
func (f *FakeSession) Join(code string) { f.record("join", code) }

// End records "end".
func (f *FakeSession) End(ctx context.Context) {
	f.record("end")
	if f.EndHangs {
		<-ctx.Done()
	}
}

// AddFile records "addFile" with the path and returns added1, added2 and so on.
func (f *FakeSession) AddFile(path string) string { return f.add("addFile", path) }

// AddFolder records "addFolder" with the path. It counts with AddFile.
func (f *FakeSession) AddFolder(path string) string { return f.add("addFolder", path) }

// Remove records "remove" with the identifiers.
func (f *FakeSession) Remove(ids ...string) { f.record("remove", ids...) }

// Pull records "pull" with the identifiers.
func (f *FakeSession) Pull(ids ...string) { f.record("pull", ids...) }

// Stop records "stop" with the identifiers.
func (f *FakeSession) Stop(ids ...string) { f.record("stop", ids...) }

// Dismiss records "dismiss" with the identifiers.
func (f *FakeSession) Dismiss(ids ...string) { f.record("dismiss", ids...) }

// SetAutoDownload records "autoDownload" with true or false.
func (f *FakeSession) SetAutoDownload(on bool) { f.record("autoDownload", strconv.FormatBool(on)) }

// FakeSessions creates fake sessions. Its New method is a NewSession.
type FakeSessions struct {
	// All holds the sessions in the order of their creation.
	All []*FakeSession
}

// New creates a session.
func (f *FakeSessions) New(downloadDir string, emit func(Event)) Session {
	s := &FakeSession{DownloadDir: downloadDir, emit: emit}
	f.All = append(f.All, s)
	return s
}

// Last returns the newest session, or nil.
func (f *FakeSessions) Last() *FakeSession {
	if len(f.All) == 0 {
		return nil
	}
	return f.All[len(f.All)-1]
}
