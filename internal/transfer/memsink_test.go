package transfer

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// memSink is a Sink in memory whose disk is slow, full or broken on demand.
type memSink struct {
	writes   gate // every Write passes here
	finishes gate // every Finish passes here

	mu        sync.Mutex // guards the fields below
	items     map[string]*memItem
	held      map[Content][]byte
	files     map[string][]byte
	stored    map[Content]StoredFile
	openErr   error
	finishErr error
	// A Write that would bring an item above failAt bytes returns writeErr.
	failAt   int64
	writeErr error
	delay    time.Duration // of every Write
	written  int           // the number of Writes
	// finished gets the content of each finished file, if it is set. The sink
	// then keeps only the names.
	finished func(Content, []byte)
	twice    []string // names of contents that were stored more than once
}

type memItem struct {
	content Content
	data    []byte
}

func newMemSink() *memSink {
	return &memSink{
		items:  map[string]*memItem{},
		held:   map[Content][]byte{},
		files:  map[string][]byte{},
		stored: map[Content]StoredFile{},
	}
}

func (s *memSink) Find(c Content) (StoredFile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, ok := s.stored[c]
	return file, ok
}

func (s *memSink) Held(c Content) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int64(len(s.held[c]))
}

func (s *memSink) Open(id string, c Content) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.openErr != nil {
		return 0, s.openErr
	}
	if s.items[id] != nil {
		return 0, fmt.Errorf("%w: %s is already open", ErrWrite, id)
	}
	item := &memItem{content: c, data: s.held[c]}
	if item.data == nil {
		item.data = make([]byte, 0, c.Size)
	}
	delete(s.held, c)
	s.items[id] = item
	return int64(len(item.data)), nil
}

func (s *memSink) Write(id string, data []byte) error {
	s.writes.wait()
	s.sleep()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.written++
	item := s.items[id]
	if item == nil {
		return fmt.Errorf("%w: %s is not open", ErrWrite, id)
	}
	after := int64(len(item.data) + len(data))
	if after > item.content.Size {
		return ErrSize
	}
	if s.writeErr != nil && after > s.failAt {
		return s.writeErr
	}
	item.data = append(item.data, data...)
	return nil
}

func (s *memSink) Finish(id string) (StoredFile, error) {
	s.finishes.wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.items[id]
	if item == nil {
		return StoredFile{}, fmt.Errorf("%w: %s is not open", ErrWrite, id)
	}
	if int64(len(item.data)) != item.content.Size {
		return StoredFile{}, ErrSize
	}
	if s.finishErr != nil {
		return StoredFile{}, s.finishErr
	}
	name, _ := CleanName(item.content.Name)
	name, _ = FreeName(name, func(name string) (bool, error) {
		_, taken := s.files[name]
		return taken, nil
	})
	file := StoredFile{Name: name, Size: item.content.Size, ModTime: time.UnixMilli(item.content.MTime)}
	if _, before := s.stored[item.content]; before {
		s.twice = append(s.twice, name)
	}
	if s.finished != nil {
		s.finished(item.content, item.data)
		item.data = nil
	}
	s.files[name] = item.data
	s.stored[item.content] = file
	delete(s.items, id)
	return file, nil
}

func (s *memSink) Suspend(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if item := s.items[id]; item != nil {
		if len(item.data) > 0 {
			s.held[item.content] = item.data
		}
		delete(s.items, id)
	}
	return nil
}

func (s *memSink) Discard(id string, c Content) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, id)
	delete(s.held, c)
	return nil
}

func (s *memSink) setDelay(delay time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delay = delay
}

func (s *memSink) sleep() {
	s.mu.Lock()
	delay := s.delay
	s.mu.Unlock()
	time.Sleep(delay)
}

// repair ends the failures of the disk.
func (s *memSink) repair() {
	s.failWrites(0, nil)
	s.failFinish(nil)
	s.failOpen(nil)
}

// suspendAll ends the use of the open items, as FileSink.Close does.
func (s *memSink) suspendAll() {
	s.mu.Lock()
	ids := slices.Collect(maps.Keys(s.items))
	s.mu.Unlock()
	for _, id := range ids {
		s.Suspend(id)
	}
}

// failWrites makes writes above at bytes of an item fail. A nil error repairs
// the disk.
func (s *memSink) failWrites(at int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failAt, s.writeErr = at, err
}

func (s *memSink) failFinish(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishErr = err
}

func (s *memSink) failOpen(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.openErr = err
}

// hold gives the sink the first bytes of an unfinished item.
func (s *memSink) hold(c Content, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held[c] = bytes.Clone(data)
}

// forget deletes a finished file, as its user can.
func (s *memSink) forget(c Content) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.files, s.stored[c].Name)
	delete(s.stored, c)
}

// openItems returns how many items are between Open and their end.
func (s *memSink) openItems() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.items)
}

// file returns the content of a finished file.
func (s *memSink) file(name string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.files[name]
	return data, ok
}

// fileCount returns the number of finished files.
func (s *memSink) fileCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.files)
}

// gate is a point that a test can close. It starts open.
type gate struct {
	mu     sync.Mutex
	closed chan struct{} // nil while open
}

func (g *gate) wait() {
	g.mu.Lock()
	closed := g.closed
	g.mu.Unlock()
	if closed != nil {
		<-closed
	}
}

func (g *gate) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed == nil {
		g.closed = make(chan struct{})
	}
}

func (g *gate) open() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed != nil {
		close(g.closed)
		g.closed = nil
	}
}

// closeFor closes the gate for a time.
func (g *gate) closeFor(limit time.Duration) {
	g.close()
	time.AfterFunc(limit, g.open)
}

// pass lets n callers through a closed gate and returns when they went.
func (g *gate) pass(n int) {
	g.mu.Lock()
	closed := g.closed
	g.mu.Unlock()
	for range n {
		closed <- struct{}{}
	}
}

func TestMemSink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, data := newMemSink(), testBytes(30)
		c := contentOf("a.bin", data)
		write := func(part []byte, want error) {
			t.Helper()
			if err := s.Write("id", part); !errors.Is(err, want) {
				t.Errorf("Write: %v, want %v", err, want)
			}
		}
		open := func(want int64) {
			t.Helper()
			if offset, err := s.Open("id", c); err != nil || offset != want {
				t.Fatalf("Open: %d, %v, want %d", offset, err, want)
			}
		}

		// Full at byte 20.
		s.failWrites(20, ErrSpace)
		open(0)
		write(data[:20], nil)
		write(data[20:], ErrSpace)
		s.Suspend("id")
		if got := s.Held(c); got != 20 {
			t.Fatalf("Held = %d, want 20", got)
		}

		// Slow.
		s.failWrites(0, nil)
		s.writes.close()
		open(20)
		written := make(chan struct{}, 2)
		go func() {
			for _, part := range [][]byte{data[20:25], data[25:]} {
				write(part, nil)
				written <- struct{}{}
			}
		}()
		synctest.Wait()
		if len(written) != 0 {
			t.Error("Write returned while the disk was held")
		}
		s.writes.pass(1)
		synctest.Wait()
		if len(written) != 1 {
			t.Error("Write did not return after its turn")
		}
		s.writes.open()
		synctest.Wait()

		file, err := s.Finish("id")
		if err != nil || file.Name != "a.bin" {
			t.Fatalf("Finish: %+v, %v", file, err)
		}
		if got, _ := s.file("a.bin"); !slices.Equal(got, data) {
			t.Error("the stored file differs")
		}
	})
}
