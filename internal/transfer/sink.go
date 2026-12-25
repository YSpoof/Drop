package transfer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

var (
	// ErrWrite reports that a received item cannot be stored.
	ErrWrite = errors.New("cannot store the file")
	// ErrSpace reports that the disk or the quota is full.
	ErrSpace = errors.New("no space left to store the file")
	// ErrSize reports that an item got more or fewer bytes than its offer
	// states.
	ErrSize = errors.New("the item does not have the offered size")
)

// StoredFile is a finished file.
type StoredFile struct {
	// Name is the path inside the download directory, with "/" separators.
	Name string
	// Size and ModTime are those of the file when it was stored or found.
	Size    int64
	ModTime time.Time
	// Path is where Finish stored the file: absolute, and without symbolic links
	// on the way. It is empty when the file is not in the file system.
	Path string
}

// Sink stores received items. An item is used between Open and Finish, Suspend
// or Discard under the identifier of its offer. Different items may be used at
// the same time, one item only by one goroutine at a time. Errors wrap
// ErrWrite, ErrSpace, ErrSize or ErrInUse. After an error of Write or Finish
// the item is still open: the caller ends it with Discard for ErrSize and with
// Suspend for any other error.
type Sink interface {
	// Find returns the finished file that already holds the content, if there
	// is one.
	Find(c Content) (StoredFile, bool)

	// Held returns how many bytes of the content a later Open would find. It
	// is a hint for display: only Open returns the offset for a pull.
	Held(c Content) int64

	// Open begins to receive an item and returns the offset to pull it from.
	// When the offset is above 0, the bytes before it stay reserved for this
	// item until it ends. Open fails with ErrInUse when another program is
	// receiving the content.
	Open(id string, c Content) (offset int64, err error)

	// Write appends bytes to an open item. When they would exceed its size,
	// Write stores none of them and returns ErrSize. The first Write of an
	// item with offset 0 can fail with ErrInUse. Write makes the bytes durable
	// at regular distances.
	Write(id string, data []byte) error

	// Finish stores an open item that has all its bytes as a finished file. It
	// returns ErrSize when bytes are missing.
	Finish(id string) (StoredFile, error)

	// Suspend ends an open item without finishing it, and makes its bytes
	// durable for a later Open. It does nothing when the item is not open.
	Suspend(id string) error

	// Discard deletes what is held of an unfinished item, open or not. Bytes
	// that another program or another open item uses stay.
	Discard(id string, c Content) error
}

// FileSink is a Sink that stores files in a download directory. It never
// writes outside this directory and never replaces a file in it.
type FileSink struct {
	root *os.Root

	mu     sync.Mutex // guards the fields below
	open   map[string]*partial
	bases  map[string]bool // the pairs that the open items use
	stored map[Content]StoredFile
}

// NewFileSink returns a FileSink for an existing directory. It deletes the
// unfinished files there that were not written for 7 days before now.
func NewFileSink(dir string, now time.Time) (*FileSink, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, writeError(err)
	}
	removeExpired(root, now)
	return &FileSink{
		root:   root,
		open:   map[string]*partial{},
		bases:  map[string]bool{},
		stored: map[Content]StoredFile{},
	}, nil
}

// Close suspends the open items and closes the directory. No other method may
// run at the same time or later.
func (s *FileSink) Close() error {
	var errs []error
	for id := range s.open {
		errs = append(errs, s.Suspend(id))
	}
	return errors.Join(append(errs, s.root.Close())...)
}

// Find implements Sink. It looks for the names that storing the content would
// have to skip. A file that this FileSink stored itself is found by the size
// and time it got then, because a file system may store times less exactly.
func (s *FileSink) Find(c Content) (StoredFile, bool) {
	s.mu.Lock()
	known, ok := s.stored[c]
	s.mu.Unlock()
	if ok {
		info, err := s.root.Lstat(known.Name)
		if err == nil && info.Mode().IsRegular() && info.Size() == known.Size && info.ModTime().Equal(known.ModTime) {
			return known, true
		}
	}
	name, ok := CleanName(c.Name)
	if !ok {
		return StoredFile{}, false
	}
	var found fs.FileInfo
	name, err := FreeName(name, func(candidate string) (bool, error) {
		info, err := s.root.Lstat(candidate)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if s.matches(candidate, info, c) {
			found = info
			return false, nil
		}
		return true, nil
	})
	if err != nil || found == nil {
		return StoredFile{}, false
	}
	return StoredFile{Name: name, Size: found.Size(), ModTime: found.ModTime()}, true
}

// matches reports whether a file holds the content, as far as size, time and
// the first 64 KiB tell. It reads the file only when size and time are equal.
func (s *FileSink) matches(name string, info fs.FileInfo, c Content) bool {
	if !info.Mode().IsRegular() || info.Size() != c.Size || info.ModTime().UnixMilli() != c.MTime {
		return false
	}
	file, err := s.root.Open(name)
	if err != nil {
		return false
	}
	defer file.Close()
	head, err := headOf(file)
	return err == nil && head == c.Head
}

// Held implements Sink.
func (s *FileSink) Held(c Content) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, bytes := s.freeBase(c)
	return bytes
}

// freeBase returns the pair for the next item with this content, and its
// durable bytes. Items with the same content that are open at the same time
// use different pairs: the first one has the key as its name, the others get a
// number. A pair that holds bytes goes before one that holds none.
func (s *FileSink) freeBase(c Content) (base string, bytes int64) {
	first := partialDir + "/" + c.key()
	for n := 0; ; n++ {
		candidate := first
		if n > 0 {
			candidate += "-" + strconv.Itoa(n)
		}
		if s.bases[candidate] {
			continue
		}
		bytes, exists := durableBytes(s.root, candidate, c)
		if bytes > 0 {
			return candidate, bytes
		}
		if base == "" {
			base = candidate
		}
		if n > 0 && !exists {
			return base, 0
		}
	}
}

// Open implements Sink.
func (s *FileSink) Open(id string, c Content) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open[id] != nil {
		return 0, fmt.Errorf("%w: item %s is already open", ErrWrite, id)
	}
	if _, ok := CleanName(c.Name); !ok {
		return 0, fmt.Errorf("%w: rejected name %q", ErrWrite, c.Name)
	}
	base, _ := s.freeBase(c)
	p, err := openPartial(s.root, base, c)
	if err != nil {
		return 0, writeError(err)
	}
	s.open[id] = p
	s.bases[base] = true
	return p.written, nil
}

// Write implements Sink.
func (s *FileSink) Write(id string, data []byte) error {
	p, err := s.item(id)
	if err != nil {
		return err
	}
	if int64(len(data)) > p.content.Size-p.written {
		return ErrSize
	}
	if len(data) == 0 {
		return nil
	}
	return writeError(p.write(data))
}

// Finish implements Sink.
func (s *FileSink) Finish(id string) (StoredFile, error) {
	p, err := s.item(id)
	if err != nil {
		return StoredFile{}, err
	}
	if p.written != p.content.Size {
		return StoredFile{}, ErrSize
	}
	stored, err := p.finish()
	if err != nil {
		return StoredFile{}, writeError(err)
	}
	stored.Path = resolveParent(filepath.Join(s.root.Name(), filepath.FromSlash(stored.Name)))
	s.forget(id, p)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stored[p.content] = stored
	return stored, nil
}

// Suspend implements Sink.
func (s *FileSink) Suspend(id string) error {
	p, err := s.item(id)
	if err != nil {
		return nil
	}
	defer s.forget(id, p)
	return writeError(p.suspend())
}

// Discard implements Sink.
func (s *FileSink) Discard(id string, c Content) error {
	var err error
	if p, notOpen := s.item(id); notOpen == nil {
		defer s.forget(id, p)
		err = p.discard()
	} else {
		s.mu.Lock()
		defer s.mu.Unlock()
		base, _ := s.freeBase(c)
		err = discardHeld(s.root, base)
	}
	if errors.Is(err, ErrInUse) {
		return nil
	}
	return writeError(err)
}

func (s *FileSink) item(id string) (*partial, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.open[id]
	if p == nil {
		return nil, fmt.Errorf("%w: item %s is not open", ErrWrite, id)
	}
	return p, nil
}

func (s *FileSink) forget(id string, p *partial) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.open, id)
	delete(s.bases, p.base)
}

// finish moves a complete file to its final name and releases its lock. After
// an error the file is still open and unfinished.
//
// The steps and what a crash after each of them leaves:
//
//  1. prepare flushes the data and sets the modification time. A crash leaves
//     an unfinished file with its last recorded count.
//  2. reserve records the full count and the final name, then creates the
//     final name as an empty file. A crash leaves an unfinished file that
//     holds every byte, and maybe the empty file. The next opening of the
//     unfinished file, or the next start, removes the empty file.
//  3. move renames the data file over the empty file. A crash leaves the
//     finished file, which Find recognizes, and metadata without a data file,
//     which counts as nothing held.
//  4. cleanUp makes the new name durable and deletes the metadata.
//
// The lock ends last, so no other process sees a state in between.
func (p *partial) finish() (StoredFile, error) {
	if p.file == nil { // an empty item
		if err := p.start(); err != nil {
			return StoredFile{}, err
		}
	}
	info, err := p.prepare()
	if err != nil {
		return StoredFile{}, err
	}
	name, placeholder, err := p.reserve()
	if err != nil {
		return StoredFile{}, err
	}
	if err := p.move(name, placeholder); err != nil {
		return StoredFile{}, err
	}
	p.cleanUp(name)
	closeData(p.file)
	p.file = nil
	return StoredFile{Name: name, Size: info.Size(), ModTime: info.ModTime()}, nil
}

// prepare flushes the data file and gives it the time of the offer. The flush
// comes first: on Windows, closing a file with unflushed bytes sets its time.
func (p *partial) prepare() (fs.FileInfo, error) {
	if err := p.sync(); err != nil {
		return nil, err
	}
	// A file system may refuse the time. The file is complete without it.
	_ = p.root.Chtimes(p.base+dataExt, time.Time{}, time.UnixMilli(p.content.MTime))
	info, err := p.file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() != p.content.Size {
		return nil, fmt.Errorf("%s%s has %d bytes, want %d", p.base, dataExt, info.Size(), p.content.Size)
	}
	return info, nil
}

// reserve creates the first free final name as an empty file, so that no other
// file can take the name before the move.
func (p *partial) reserve() (name string, placeholder fs.FileInfo, err error) {
	name, ok := CleanName(p.content.Name)
	if !ok {
		return "", nil, fmt.Errorf("rejected name %q", p.content.Name)
	}
	if err := checkDirs(p.root, name); err != nil {
		return "", nil, err
	}
	if dir := path.Dir(name); dir != "." {
		if err := p.root.MkdirAll(dir, 0o777); err != nil {
			return "", nil, err
		}
	}
	name, err = FreeName(name, func(candidate string) (bool, error) {
		_, err := p.root.Lstat(candidate)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		if err := p.record(candidate); err != nil {
			return false, err
		}
		file, err := p.root.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
		if errors.Is(err, fs.ErrExist) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		defer file.Close()
		placeholder, err = file.Stat()
		return false, err
	})
	return name, placeholder, err
}

// checkDirs fails when an existing directory on the way to name is partialDir
// under another spelling: the short name that Windows gives it, or a symbolic
// link. No name itself can lead there, because CleanName removes leading dots.
func checkDirs(root *os.Root, name string) error {
	partials, err := root.Stat(partialDir)
	if err != nil {
		return err
	}
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		info, err := root.Stat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if os.SameFile(info, partials) {
			return fmt.Errorf("%s is the directory %s", dir, partialDir)
		}
	}
	return nil
}

// move renames the data file over the placeholder.
func (p *partial) move(name string, placeholder fs.FileInfo) error {
	// Another program may have put its own file there in the meantime.
	current, err := p.root.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(current, placeholder) || current.Size() != 0 {
		return fmt.Errorf("another program changed %s", name)
	}
	if err := p.root.Rename(p.base+dataExt, name); err != nil {
		_ = p.root.Remove(name) // still the placeholder
		return err
	}
	return nil
}

// cleanUp runs when the file has its final name, so nothing in it can make the
// item fail. Metadata that stays is deleted when it expires.
func (p *partial) cleanUp(name string) {
	syncDir(p.root, path.Dir(name))
	_ = p.root.Remove(p.base + metaExt)
}

// writeError wraps an error of the disk in the exported error that names its
// kind.
func writeError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrInUse):
		return ErrInUse
	case isNoSpace(err):
		return fmt.Errorf("%w: %w", ErrSpace, err)
	}
	return fmt.Errorf("%w: %w", ErrWrite, err)
}
