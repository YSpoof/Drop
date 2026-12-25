package transfer

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func openSink(t *testing.T, dir string) *FileSink {
	t.Helper()
	s, err := NewFileSink(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func mustOpen(t *testing.T, s *FileSink, id string, c Content, want int64) {
	t.Helper()
	if got, err := s.Open(id, c); err != nil || got != want {
		t.Fatalf("Open = %d, %v, want %d", got, err, want)
	}
}

func mustReceive(t *testing.T, s *FileSink, id string, data []byte) {
	t.Helper()
	if err := s.Write(id, data); err != nil {
		t.Fatal(err)
	}
}

func mustFinish(t *testing.T, s *FileSink, id, want string) StoredFile {
	t.Helper()
	stored, err := s.Finish(id)
	if err != nil || stored.Name != want {
		t.Fatalf("Finish = %+v, %v, want %s", stored, err, want)
	}
	return stored
}

// receive stores a whole item.
func receive(t *testing.T, s *FileSink, id string, c Content, data []byte, want string) StoredFile {
	t.Helper()
	mustOpen(t, s, id, c, 0)
	mustReceive(t, s, id, data)
	return mustFinish(t, s, id, want)
}

func expectFiles(t *testing.T, s *FileSink, want ...string) {
	t.Helper()
	if got := files(t, s.root); !slices.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
}

func expectContent(t *testing.T, s *FileSink, name string, want []byte) {
	t.Helper()
	if got, err := s.root.ReadFile(name); err != nil || !bytes.Equal(got, want) {
		t.Errorf("%s holds %d other bytes, %v", name, len(got), err)
	}
}

// putFile creates a file that Drop did not create.
func putFile(t *testing.T, s *FileSink, name, content string) {
	t.Helper()
	if err := s.root.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Scenarios "During a transfer", "Nested name" and "Old photo".
func TestSinkStoresAFile(t *testing.T) {
	dir := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	symlink(t, dir, alias)
	s := openSink(t, alias)
	data := testBytes(100_000)
	c := contentOf("photos/2026/a.jpg", data)
	mustOpen(t, s, "1", c, 0)
	expectFiles(t, s) // nothing before the first byte
	mustReceive(t, s, "1", data[:50_000])
	expectFiles(t, s, baseOf(c)+dataExt)
	mustReceive(t, s, "1", data[50_000:])
	stored := mustFinish(t, s, "1", "photos/2026/a.jpg")

	expectFiles(t, s, "photos/2026/a.jpg")
	expectContent(t, s, stored.Name, data)
	info, err := s.root.Stat(stored.Name)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().UnixMilli() != oldMTime {
		t.Errorf("modification time = %v", info.ModTime())
	}
	if stored.Size != info.Size() || !stored.ModTime.Equal(info.ModTime()) {
		t.Errorf("reported %+v, the file has %d bytes and %v", stored, info.Size(), info.ModTime())
	}
	if want, err := filepath.EvalSymlinks(filepath.Join(dir, stored.Name)); err != nil || stored.Path != want {
		t.Errorf("stored at %q, want %q (%v)", stored.Path, want, err)
	}
}

func TestSinkEmptyFile(t *testing.T) {
	s := openSink(t, t.TempDir())
	mustOpen(t, s, "1", contentOf("empty", nil), 0)
	mustFinish(t, s, "1", "empty")
	expectFiles(t, s, "empty")
}

// Scenario "Client restarted" of "Partial files of native clients".
func TestSinkRestarted(t *testing.T) {
	dir := t.TempDir()
	data := testBytes(100_000)
	c := contentOf("photo.jpg", data)
	s := openSink(t, dir)
	mustOpen(t, s, "1", c, 0)
	mustReceive(t, s, "1", data[:60_000])
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = openSink(t, dir)
	if got := s.Held(c); got != 60_000 {
		t.Errorf("Held = %d, want 60000", got)
	}
	mustOpen(t, s, "2", c, 60_000)
	mustReceive(t, s, "2", data[60_000:])
	mustFinish(t, s, "2", "photo.jpg")
	expectFiles(t, s, "photo.jpg")
	expectContent(t, s, "photo.jpg", data)
}

// Scenario "Same file from another device" of "Content identity".
func TestSinkOtherDevice(t *testing.T) {
	s := openSink(t, t.TempDir())
	data := testBytes(1000)
	c := contentOf("a.bin", data)
	mustOpen(t, s, "1", c, 0)
	mustReceive(t, s, "1", data[:600])
	if err := s.Suspend("1"); err != nil {
		t.Fatal(err)
	}
	other := c
	other.DeviceID = "device-2"
	changed := c
	changed.Head = hashOf([]byte("changed")) // scenario "Changed first bytes"
	mustOpen(t, s, "2", other, 0)
	mustOpen(t, s, "3", changed, 0)
	mustOpen(t, s, "4", c, 600)
}

// Requirement "Size limit of a received item" and scenario "Missing bytes".
func TestSinkSize(t *testing.T) {
	s := openSink(t, t.TempDir())
	data := testBytes(1000)
	c := contentOf("a.bin", data)
	mustOpen(t, s, "1", c, 0)
	mustReceive(t, s, "1", data[:900])
	if _, err := s.Finish("1"); !errors.Is(err, ErrSize) {
		t.Errorf("Finish = %v, want ErrSize", err)
	}
	if err := s.Write("1", data[:101]); !errors.Is(err, ErrSize) {
		t.Errorf("Write = %v, want ErrSize", err)
	}
	expectContent(t, s, baseOf(c)+dataExt, data[:900])
	if err := s.Discard("1", c); err != nil {
		t.Error(err)
	}
	expectFiles(t, s)
}

// Requirement "Removal of partial files": withdrawn or dismissed while the
// item is not open.
func TestSinkDiscardNotOpen(t *testing.T) {
	s := openSink(t, t.TempDir())
	data := testBytes(1000)
	c := contentOf("a.bin", data)
	mustOpen(t, s, "1", c, 0)
	mustReceive(t, s, "1", data[:600])
	if err := s.Suspend("1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Discard("1", c); err != nil {
		t.Error(err)
	}
	expectFiles(t, s)
}

func TestSinkItemNotOpen(t *testing.T) {
	s := openSink(t, t.TempDir())
	if err := s.Write("1", []byte("x")); !errors.Is(err, ErrWrite) {
		t.Errorf("Write = %v, want ErrWrite", err)
	}
	if _, err := s.Finish("1"); !errors.Is(err, ErrWrite) {
		t.Errorf("Finish = %v, want ErrWrite", err)
	}
	if err := s.Suspend("1"); err != nil {
		t.Errorf("Suspend = %v", err)
	}
	c := contentOf("a", []byte("x"))
	mustOpen(t, s, "1", c, 0)
	if _, err := s.Open("1", c); !errors.Is(err, ErrWrite) {
		t.Errorf("second Open = %v, want ErrWrite", err)
	}
}

// Two items with the same content use a data file each, also when both are
// interrupted and continue.
func TestSinkSameContentTwice(t *testing.T) {
	s := openSink(t, t.TempDir())
	data := testBytes(1000)
	c := contentOf("a.bin", data)
	mustOpen(t, s, "1", c, 0)
	mustOpen(t, s, "2", c, 0)
	mustReceive(t, s, "1", data[:600])
	if got := s.Held(c); got != 0 {
		t.Errorf("Held = %d, want 0", got)
	}
	mustReceive(t, s, "2", data[:300])
	if err := errors.Join(s.Suspend("1"), s.Suspend("2")); err != nil {
		t.Fatal(err)
	}
	mustOpen(t, s, "3", c, 600)
	mustOpen(t, s, "4", c, 300)
	mustReceive(t, s, "4", data[300:])
	mustReceive(t, s, "3", data[600:])
	mustFinish(t, s, "3", "a.bin")
	// The pair that is left is found although the first name is free.
	if err := s.Suspend("4"); err != nil {
		t.Fatal(err)
	}
	mustOpen(t, s, "5", c, 1000)
	mustFinish(t, s, "5", "a (1).bin")
	expectFiles(t, s, "a (1).bin", "a.bin")
	expectContent(t, s, "a.bin", data)
	expectContent(t, s, "a (1).bin", data)
}

// Scenario "Name taken" of "No overwriting".
func TestSinkNameTaken(t *testing.T) {
	s := openSink(t, t.TempDir())
	putFile(t, s, "photo.jpg", "mine")
	putFile(t, s, "photo (1).jpg", "")
	data := testBytes(1000)
	receive(t, s, "1", contentOf("photo.jpg", data), data, "photo (2).jpg")
	expectContent(t, s, "photo.jpg", []byte("mine"))
	expectContent(t, s, "photo (1).jpg", nil)
	expectContent(t, s, "photo (2).jpg", data)
}

func TestSinkSameNameAtTheSameTime(t *testing.T) {
	s := openSink(t, t.TempDir())
	const items = 8
	var wg sync.WaitGroup
	names := make([]string, items)
	start := make(chan struct{})
	for i := range items {
		data := fmt.Appendf(nil, "content %d", i)
		id := fmt.Sprint(i)
		mustOpen(t, s, id, contentOf("same.txt", data), 0)
		mustReceive(t, s, id, data)
		wg.Go(func() {
			<-start
			stored, err := s.Finish(id)
			if err != nil {
				t.Error(err)
			}
			names[i] = stored.Name
		})
	}
	close(start)
	wg.Wait()
	for i, name := range names {
		expectContent(t, s, name, fmt.Appendf(nil, "content %d", i))
	}
	if got := files(t, s.root); len(got) != items {
		t.Errorf("files = %q, want %d", got, items)
	}
}

// Scenario "Symbolic link to another place".
func TestSinkLinkOutside(t *testing.T) {
	s := openSink(t, t.TempDir())
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(s.root.Name(), "photos")); err != nil {
		t.Skipf("no symbolic links: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "new"), filepath.Join(s.root.Name(), "b.jpg")); err != nil {
		t.Fatal(err)
	}
	data := testBytes(1000)
	c := contentOf("photos/a.jpg", data)
	mustOpen(t, s, "1", c, 0)
	mustReceive(t, s, "1", data)
	if _, err := s.Finish("1"); !errors.Is(err, ErrWrite) {
		t.Errorf("Finish = %v, want ErrWrite", err)
	}
	if err := s.Suspend("1"); err != nil {
		t.Error(err)
	}
	if got := s.Held(c); got != 1000 {
		t.Errorf("Held = %d, want the whole partial file, 1000", got)
	}
	// A link in the place of the file is a taken name.
	receive(t, s, "2", contentOf("b.jpg", data), data, "b (1).jpg")
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("files outside the download directory: %v, %v", entries, err)
	}

	// A file outside does not count as stored either.
	path := filepath.Join(outside, "a.jpg")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	setMTime(t, path)
	if stored, ok := s.Find(c); ok {
		t.Errorf("Find = %+v, want nothing", stored)
	}
}

func TestSinkNameThatEscapes(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "downloads")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := openSink(t, dir)
	data := []byte("x")
	for _, name := range []string{"../evil", "a/../../evil", "/evil", filepath.ToSlash(parent) + "/evil"} {
		c := contentOf(name, data)
		if _, err := s.Open("1", c); !errors.Is(err, ErrWrite) {
			t.Errorf("Open(%q) = %v, want ErrWrite", name, err)
		}
		if _, ok := s.Find(c); ok {
			t.Errorf("Find(%q) found a file", name)
		}
		// Even without the check of the name, the root refuses it.
		p := mustOpenPartial(t, s.root, c)
		mustWrite(t, p, data)
		info, err := p.prepare()
		if err != nil {
			t.Fatal(err)
		}
		if err := p.move(name, info); err == nil {
			t.Errorf("move to %q succeeded", name)
		}
		if err := s.root.Rename(p.base+dataExt, name); err == nil {
			t.Errorf("rename to %q succeeded", name)
		}
		if err := p.discard(); err != nil {
			t.Error(err)
		}
	}
	receive(t, s, "2", contentOf(".zshenv", data), data, "_zshenv")
	receive(t, s, "3", contentOf(partialDir+"/x", data), data, "_drop-partial/x")
	if entries, _ := os.ReadDir(parent); len(entries) != 1 {
		t.Errorf("entries beside the download directory: %v", entries)
	}
}

// A directory that the user chose is used as it is.
func TestSinkChosenDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".profile"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openSink(t, dir)
	data := testBytes(10)
	receive(t, s, "1", contentOf("photo.jpg", data), data, "photo.jpg")
	if got, err := os.ReadFile(filepath.Join(dir, "photo.jpg")); err != nil || !bytes.Equal(got, data) {
		t.Errorf("photo.jpg in the chosen directory: %v", err)
	}
	expectContent(t, s, ".profile", []byte("mine"))
	if _, err := NewFileSink(filepath.Join(dir, "missing"), time.Now()); !errors.Is(err, ErrWrite) {
		t.Errorf("missing directory: %v, want ErrWrite", err)
	}
}

// The move fails, the partial file stays, and a later pull completes it.
func TestSinkMoveFails(t *testing.T) {
	s := openSink(t, t.TempDir())
	putFile(t, s, "photos", "a file where a directory must be")
	data := testBytes(1000)
	c := contentOf("photos/a.jpg", data)
	mustOpen(t, s, "1", c, 0)
	mustReceive(t, s, "1", data)
	if _, err := s.Finish("1"); !errors.Is(err, ErrWrite) {
		t.Fatalf("Finish = %v, want ErrWrite", err)
	}
	if err := s.Suspend("1"); err != nil {
		t.Fatal(err)
	}
	expectContent(t, s, "photos", []byte("a file where a directory must be"))
	if err := s.root.Remove("photos"); err != nil {
		t.Fatal(err)
	}
	mustOpen(t, s, "2", c, 1000)
	mustFinish(t, s, "2", "photos/a.jpg")
	expectContent(t, s, "photos/a.jpg", data)
}

// A write that fails keeps the bytes from before it.
func TestSinkWriteFails(t *testing.T) {
	s := openSink(t, t.TempDir())
	data := testBytes(1000)
	c := contentOf("a.bin", data)
	mustOpen(t, s, "1", c, 0)
	mustReceive(t, s, "1", data[:600])
	p := s.open["1"]
	writable := p.file
	var err error
	if p.file, err = s.root.Open(p.base + dataExt); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("1", data[600:]); !errors.Is(err, ErrWrite) {
		t.Errorf("Write = %v, want ErrWrite", err)
	}
	p.file.Close()
	p.file = writable
	if err := s.Suspend("1"); err != nil {
		t.Fatal(err)
	}
	mustOpen(t, s, "2", c, 600)
}

// The largest time that an offer can state does not fit in a file time.
func TestSinkUnusableTime(t *testing.T) {
	s := openSink(t, t.TempDir())
	data := testBytes(10)
	c := contentOf("a.bin", data)
	c.MTime = 1<<53 - 1
	stored := receive(t, s, "1", c, data, "a.bin")
	// This sink still knows the file by the time that it did get.
	if got, ok := s.Find(c); !ok || got != stored {
		t.Errorf("Find = %+v, %v, want %+v", got, ok, stored)
	}
}

// Requirement "Files already in the download directory".
func TestSinkFind(t *testing.T) {
	data := testBytes(100_000)
	c := contentOf("photo.jpg", data)

	t.Run("scenario Receiver restarted", func(t *testing.T) {
		dir := t.TempDir()
		stored := receive(t, openSink(t, dir), "1", c, data, "photo.jpg")
		got, ok := openSink(t, dir).Find(c)
		if !ok || got.Name != stored.Name || got.Size != stored.Size || !got.ModTime.Equal(stored.ModTime) {
			t.Errorf("Find = %+v, %v, want %+v", got, ok, stored)
		}
	})
	t.Run("scenario Received file deleted", func(t *testing.T) {
		s := openSink(t, t.TempDir())
		receive(t, s, "1", c, data, "photo.jpg")
		if err := s.root.Remove("photo.jpg"); err != nil {
			t.Fatal(err)
		}
		if got, ok := s.Find(c); ok {
			t.Errorf("Find = %+v, want nothing", got)
		}
	})
	t.Run("edited after it was stored", func(t *testing.T) {
		s := openSink(t, t.TempDir())
		receive(t, s, "1", c, data, "photo.jpg")
		putFile(t, s, "photo.jpg", string(make([]byte, len(data))))
		if got, ok := s.Find(c); ok {
			t.Errorf("Find = %+v, want nothing", got)
		}
	})
	t.Run("scenario Same size and time, other content", func(t *testing.T) {
		s := openSink(t, t.TempDir())
		putFile(t, s, "photo.jpg", string(make([]byte, len(data))))
		setMTime(t, filepath.Join(s.root.Name(), "photo.jpg"))
		if got, ok := s.Find(c); ok {
			t.Errorf("Find = %+v, want nothing", got)
		}
	})
	t.Run("numbered name", func(t *testing.T) {
		dir := t.TempDir()
		s := openSink(t, dir)
		putFile(t, s, "photo.jpg", "mine")
		putFile(t, s, "photo (1).jpg", "mine")
		receive(t, s, "1", c, data, "photo (2).jpg")
		if got, ok := openSink(t, dir).Find(c); !ok || got.Name != "photo (2).jpg" {
			t.Errorf("Find = %+v, %v, want photo (2).jpg", got, ok)
		}
		// Storing the item now would take the free name before it.
		if err := s.root.Remove("photo (1).jpg"); err != nil {
			t.Fatal(err)
		}
		if got, ok := openSink(t, dir).Find(c); ok {
			t.Errorf("Find = %+v, want nothing", got)
		}
	})
	t.Run("a directory has the name", func(t *testing.T) {
		s := openSink(t, t.TempDir())
		if err := s.root.Mkdir("photo.jpg", 0o700); err != nil {
			t.Fatal(err)
		}
		if got, ok := s.Find(c); ok {
			t.Errorf("Find = %+v, want nothing", got)
		}
		receive(t, s, "1", c, data, "photo (1).jpg")
	})
}

// Scenario "Two programs with one download directory".
func TestSinkSecondProgram(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s := openSink(t, dir)
	mustOpen(t, s, "early", lockedContent, 0)
	h := startLockHelper(t, root)
	if err := s.Write("early", lockedData[:1]); !errors.Is(err, ErrInUse) {
		t.Errorf("first Write = %v, want ErrInUse", err)
	}
	if err := s.Suspend("early"); err != nil {
		t.Error(err)
	}
	if _, err := s.Open("1", lockedContent); !errors.Is(err, ErrInUse) {
		t.Errorf("Open = %v, want ErrInUse", err)
	}
	if err := s.Discard("1", lockedContent); err != nil {
		t.Errorf("Discard = %v", err)
	}
	if got := s.Held(lockedContent); got != lockedBytes {
		t.Errorf("Held = %d, want %d", got, lockedBytes)
	}
	h.kill()
	mustOpen(t, s, "1", lockedContent, lockedBytes)
	mustReceive(t, s, "1", lockedData[lockedBytes:])
	mustFinish(t, s, "1", "shared.bin")
	expectContent(t, s, "shared.bin", lockedData)
}

// finalSteps are the steps of finish and how much is held after a crash that
// follows them. The data was never flushed before.
var finalSteps = []struct {
	name string
	run  func(t *testing.T, p *partial)
	all  bool // every byte is held
	done bool // the file has its final name
}{
	{"nothing", func(t *testing.T, p *partial) {}, false, false},
	{"prepare", func(t *testing.T, p *partial) {
		if _, err := p.prepare(); err != nil {
			t.Fatal(err)
		}
	}, false, false},
	{"record", func(t *testing.T, p *partial) {
		if _, err := p.prepare(); err != nil {
			t.Fatal(err)
		}
		if err := p.record("dir/photo.jpg"); err != nil {
			t.Fatal(err)
		}
	}, true, false},
	{"reserve", func(t *testing.T, p *partial) {
		if _, err := p.prepare(); err != nil {
			t.Fatal(err)
		}
		if _, _, err := p.reserve(); err != nil {
			t.Fatal(err)
		}
	}, true, false},
	{"move", func(t *testing.T, p *partial) { moveSteps(t, p) }, false, true},
	{"cleanUp", func(t *testing.T, p *partial) { p.cleanUp(moveSteps(t, p)) }, false, true},
}

func moveSteps(t *testing.T, p *partial) string {
	if _, err := p.prepare(); err != nil {
		t.Fatal(err)
	}
	name, placeholder, err := p.reserve()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.move(name, placeholder); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestSinkCrashInTheFinalStep(t *testing.T) {
	for _, size := range []int{0, 100_000} {
		data := testBytes(size)
		c := contentOf("dir/photo.jpg", data)
		for _, step := range finalSteps {
			t.Run(fmt.Sprintf("%d bytes/after %s", size, step.name), func(t *testing.T) {
				root := openRoot(t)
				p := mustOpenPartial(t, root, c)
				if err := p.start(); err != nil {
					t.Fatal(err)
				}
				mustWrite(t, p, data)
				step.run(t, p)
				crash(p)

				s := openSink(t, root.Name())
				if stored, ok := s.Find(c); ok != step.done {
					t.Fatalf("Find = %+v, %v, want %v", stored, ok, step.done)
				}
				if !step.done {
					if exists(root, "dir/photo.jpg") {
						t.Error("the empty file is still there after the start")
					}
					var offset int64
					if step.all {
						offset = int64(size)
					}
					mustOpen(t, s, "1", c, offset)
					mustReceive(t, s, "1", data[offset:])
					mustFinish(t, s, "1", "dir/photo.jpg")
				}
				expectContent(t, s, "dir/photo.jpg", data)

				// What is left disappears when it expires.
				removeExpired(root, time.Now().Add(partialLife+time.Hour))
				expectFiles(t, s, "dir/photo.jpg")
			})
		}
	}
}

// The client keeps running while another one crashes in the final step, so the
// opening has to remove the empty file.
func TestSinkOpenRemovesThePlaceholder(t *testing.T) {
	data := testBytes(1000)
	c := contentOf("photo.jpg", data)
	s := openSink(t, t.TempDir())
	p := mustOpenPartial(t, s.root, c)
	mustWrite(t, p, data)
	if _, _, err := p.reserve(); err != nil {
		t.Fatal(err)
	}
	crash(p)
	mustOpen(t, s, "1", c, 1000)
	mustFinish(t, s, "1", "photo.jpg")
	expectFiles(t, s, "photo.jpg")
}

// After a crash between the record and the creation of the final name, the user
// puts a file of their own there. It must survive.
func TestSinkCrashThenForeignFile(t *testing.T) {
	data := testBytes(1000)
	c := contentOf("photo.jpg", data)
	tests := []struct {
		name    string
		content string
		age     time.Duration // of the file, after the record
	}{
		{"with content", "mine", time.Second},
		{"empty and later", "", time.Minute},
		{"empty and earlier", "", -time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := openRoot(t)
			p := mustOpenPartial(t, root, c)
			mustWrite(t, p, data)
			if err := p.record("photo.jpg"); err != nil {
				t.Fatal(err)
			}
			crash(p)
			if err := root.WriteFile("photo.jpg", []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := root.Chtimes("photo.jpg", time.Time{}, time.Now().Add(tt.age)); err != nil {
				t.Fatal(err)
			}
			s := openSink(t, root.Name())
			mustOpen(t, s, "1", c, 1000)
			mustFinish(t, s, "1", "photo (1).jpg")
			expectContent(t, s, "photo.jpg", []byte(tt.content))
			expectFiles(t, s, "photo (1).jpg", "photo.jpg")
		})
	}
}

// Another program replaces the empty file before the move.
func TestSinkPlaceholderReplaced(t *testing.T) {
	data := testBytes(1000)
	c := contentOf("photo.jpg", data)
	s := openSink(t, t.TempDir())
	p := mustOpenPartial(t, s.root, c)
	mustWrite(t, p, data)
	name, placeholder, err := p.reserve()
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, s, "other", "mine")
	if err := s.root.Rename("other", name); err != nil {
		t.Fatal(err)
	}
	if err := p.move(name, placeholder); err == nil {
		t.Error("move replaced a file of another program")
	}
	if err := p.suspend(); err != nil {
		t.Fatal(err)
	}
	// A name left in the metadata could later cost a file of the user.
	if m, err := readMetadata(s.root, p.base); err != nil || m.Final != "" || m.Bytes != 1000 {
		t.Errorf("metadata = %+v, %v, want 1000 bytes and no final name", m, err)
	}
	expectContent(t, s, "photo.jpg", []byte("mine"))
	mustOpen(t, s, "1", c, 1000)
	mustFinish(t, s, "1", "photo (1).jpg")
}

func TestWriteError(t *testing.T) {
	if err := writeError(nil); err != nil {
		t.Errorf("writeError(nil) = %v", err)
	}
	other := errors.New("other")
	if err := writeError(other); !errors.Is(err, ErrWrite) || !errors.Is(err, other) {
		t.Errorf("writeError(other) = %v", err)
	}
	if err := writeError(fmt.Errorf("x: %w", ErrInUse)); !errors.Is(err, ErrInUse) || errors.Is(err, ErrWrite) {
		t.Errorf("writeError(ErrInUse) = %v", err)
	}
	full := &os.PathError{Op: "write", Path: "x", Err: diskFull}
	if err := writeError(full); !errors.Is(err, ErrSpace) || !strings.Contains(err.Error(), "x") {
		t.Errorf("writeError(disk full) = %v, want ErrSpace", err)
	}
}

var _ Sink = (*FileSink)(nil)
var _ Source = (*FileSource)(nil)

// diskFull is ENOSPC, or ERROR_DISK_FULL on Windows.
var diskFull = func() error {
	if os.PathSeparator == '\\' {
		return syscall.Errno(112)
	}
	return syscall.ENOSPC
}()
