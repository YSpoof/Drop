package desktop

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/transfer"
)

const (
	mib = 1 << 20
	// otherID and otherName are those of the other device, also after it was
	// started again.
	otherID   = "70707070707070707070707070707070"
	otherName = "Celular da Bia"
)

// otherDevice is the device on the other side of the app: a Go engine with its
// download folder, and one session.
type otherDevice struct {
	*testing.T
	url     string
	dir     string // its download folder
	engine  *transfer.Engine
	session *rtc.Session
	// leave ends the session and then the engine, once.
	leave func()

	mu      sync.Mutex
	events  []any
	changed chan struct{} // closed at the next event
}

// newOtherDevice starts the other device without a session. It uses the
// signaling server of the app.
func newOtherDevice(wa *wholeApp) *otherDevice {
	wa.Helper()
	d := &otherDevice{
		T: wa.T, url: wa.options.Getenv(serverVariable), dir: filepath.Join(shortDir(wa.T), "recebidos"),
		changed: make(chan struct{}),
	}
	if err := os.Mkdir(d.dir, 0o700); err != nil {
		d.Fatal(err)
	}
	sink, err := transfer.NewFileSink(d.dir, time.Now())
	if err != nil {
		d.Fatal(err)
	}
	d.engine = transfer.NewEngine(transfer.Config{DeviceID: otherID, Sink: sink, OnEvent: d.record})
	d.leave = sync.OnceFunc(func() {
		if d.session != nil {
			d.session.End()
			receive(d.T, "end of the session of the other device", d.session.Done())
		}
		d.engine.Close()
		if err := sink.Close(); err != nil {
			d.Error(err)
		}
	})
	d.Cleanup(func() {
		if d.Failed() {
			d.Logf("last events of the other device:\n%s", d.lastEvents(25))
		}
		d.leave()
	})
	return d
}

func (d *otherDevice) record(event transfer.Event) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, event)
	close(d.changed)
	d.changed = make(chan struct{})
}

func (d *otherDevice) config() rtc.Config {
	return rtc.Config{URL: d.url, Engine: d.engine, Hello: func(context.Context) signaling.Hello {
		return signaling.Hello{Kind: signaling.KindCLI, Version: "1", DeviceID: otherID, Name: otherName}
	}}
}

// host starts a session and returns its code.
func (d *otherDevice) host() string {
	d.Helper()
	d.session = rtc.StartHost(d.config())
	return untilEvent(d, 0, "a code", func(rtc.Code) bool { return true }).Code
}

func (d *otherDevice) join(code string) { d.session = rtc.StartGuest(d.config(), code) }

// mark returns a place behind all events so far, for untilEvent.
func (d *otherDevice) mark() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.events)
}

// untilEvent returns the first event from a place on for which isIt reports
// true. It can have come before.
func untilEvent[E any](d *otherDevice, from int, what string, isIt func(E) bool) E {
	d.Helper()
	limit := time.After(2 * feedLimit)
	for {
		d.mu.Lock()
		events, changed := d.events, d.changed
		d.mu.Unlock()
		for ; from < len(events); from++ {
			if e, ok := events[from].(E); ok && isIt(e) {
				return e
			}
		}
		select {
		case <-changed:
		case <-limit:
			d.Fatalf("the other device did not get %s", what)
		}
	}
}

func (d *otherDevice) untilLinked() rtc.LinkState {
	d.Helper()
	return untilEvent(d, 0, "a link", func(e rtc.LinkState) bool { return e.State == rtc.LinkConnected })
}

func (d *otherDevice) untilOwn(from int, id string, state transfer.State) {
	d.Helper()
	untilEvent(d, from, fmt.Sprintf("%s for its own item", state), func(e transfer.OwnState) bool {
		return e.ID == id && e.State == state
	})
}

// untilSent waits until the app has stored more than some bytes of an item.
func (d *otherDevice) untilSent(from int, id string, bytes int64) {
	d.Helper()
	untilEvent(d, from, fmt.Sprintf("a progress above %d bytes", bytes), func(e transfer.Progress) bool {
		return e.ID == id && e.Own && e.Bytes > bytes
	})
}

// sent returns how many bytes of an own item the app has stored, as far as the
// other device knows.
func (d *otherDevice) sent(id string) (bytes int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, event := range d.events {
		if e, ok := event.(transfer.Progress); ok && e.ID == id && e.Own {
			bytes = e.Bytes
		}
	}
	return bytes
}

// pull downloads what the app offers under a name and compares it with the file
// at path.
func (d *otherDevice) pull(name, path string) {
	d.Helper()
	offer := untilEvent(d, 0, "the offer of "+name, func(e transfer.OfferReceived) bool { return e.Name == name })
	d.engine.Pull(offer.ID)
	done := untilEvent(d, 0, "the file "+name, func(e transfer.ReceivedState) bool {
		if e.ID == offer.ID && e.State == transfer.StateFailed {
			d.Fatalf("%s failed: %s", name, e.Reason)
		}
		return e.ID == offer.ID && e.State == transfer.StateDone
	})
	if done.SavedAs != name {
		d.Errorf("%s is stored as %s", name, done.SavedAs)
	}
	wantSame(d.T, filepath.Join(d.dir, done.SavedAs), path)
}

func (d *otherDevice) addFile(path string) transfer.OwnItem {
	d.Helper()
	return d.added(d.engine.AddFile(path))
}

// addPaced offers a file that is sent as source says.
func (d *otherDevice) addPaced(source *pacedSource) transfer.OwnItem {
	d.Helper()
	return d.added(d.engine.AddSource(source))
}

func (d *otherDevice) added(id string) transfer.OwnItem {
	d.Helper()
	return untilEvent(d, 0, "its own item", func(e transfer.OwnItem) bool { return e.AddedID == id })
}

// lastEvents returns the last events, and of those of progress in a row only the
// last one.
func (d *otherDevice) lastEvents(count int) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var lines []string
	progressed := false
	for _, event := range d.events {
		_, isProgress := event.(transfer.Progress)
		if isProgress && progressed {
			lines = lines[:len(lines)-1]
		}
		progressed = isProgress
		lines = append(lines, fmt.Sprintf("  %T%+v", event, event))
	}
	return strings.Join(lines[max(0, len(lines)-count):], "\n")
}

// pacedSource is a file of the other device that is read slowly behind some
// bytes, so that a test has the time to act in the middle of its transfer. It
// notes what is read of it.
type pacedSource struct {
	*transfer.FileSource
	fast atomic.Int64 // how many of its first bytes are read at full speed
	read atomic.Int64

	mu      sync.Mutex
	offsets []int64 // where each transfer began
}

func newPacedSource(t *testing.T, path string, fast int64) *pacedSource {
	t.Helper()
	file, err := transfer.NewFileSource(path, filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	s := &pacedSource{FileSource: file}
	s.fast.Store(fast)
	return s
}

// hurry lets the rest be read at full speed.
func (s *pacedSource) hurry() { s.fast.Store(math.MaxInt64) }

func (s *pacedSource) begun() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.offsets)
}

func (s *pacedSource) Open(offset int64) (io.ReadCloser, error) {
	s.mu.Lock()
	s.offsets = append(s.offsets, offset)
	s.mu.Unlock()
	file, err := s.FileSource.Open(offset)
	if err != nil {
		return nil, err
	}
	return &pacedReader{file, s, offset}, nil
}

type pacedReader struct {
	io.ReadCloser
	source *pacedSource
	at     int64
}

// Read gives 16 KiB each 10 milliseconds in the slow part.
func (r *pacedReader) Read(p []byte) (int, error) {
	if r.at >= r.source.fast.Load() {
		time.Sleep(10 * time.Millisecond)
		p = p[:min(len(p), 16<<10)]
	}
	n, err := r.ReadCloser.Read(p)
	r.at += int64(n)
	r.source.read.Add(int64(n))
	return n, err
}

// zeros reads as zeros without an end.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// newFiles creates files below a new folder, each with content of its own, and
// returns the folder.
func newFiles(t *testing.T, sizes map[string]int64) (dir string) {
	t.Helper()
	dir = shortDir(t)
	for name, size := range sizes {
		addContent(t, filepath.Join(dir, name), size)
	}
	return dir
}

// addContent creates a file whose content depends on its name: a key stream.
func addContent(t *testing.T, path string, size int64) {
	t.Helper()
	key := sha256.Sum256(binary.BigEndian.AppendUint64([]byte(filepath.Base(path)), uint64(size)))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	stream := cipher.StreamReader{S: cipher.NewCTR(block, make([]byte, aes.BlockSize)), R: zeros{}}
	if _, err := io.CopyN(file, stream, size); err != nil {
		t.Fatal(err)
	}
}

func hashOf(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func wantSame(t *testing.T, got, want string) {
	t.Helper()
	if hashOf(t, got) != hashOf(t, want) {
		t.Errorf("%s has another content than %s", got, want)
	}
}

// filesIn returns the paths of all files below dir, in order.
func filesIn(t *testing.T, dir string) (names []string) {
	t.Helper()
	err := fs.WalkDir(os.DirFS(dir), ".", func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			names = append(names, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// wantFiles checks that dir holds exactly these files: none is there twice, and
// nothing unfinished is left.
func wantFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	slices.Sort(names)
	got := filesIn(t, dir)
	slices.Sort(got)
	if !slices.Equal(got, names) {
		t.Errorf("%s holds %q, want %q", dir, got, names)
	}
}
