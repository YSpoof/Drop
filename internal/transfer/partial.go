package transfer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"runtime"
	"time"

	"drop/internal/filelock"
)

const (
	// partialDir holds the unfinished files, inside the download directory.
	partialDir = ".drop-partial"
	// A partial file is a pair of files with one name and these extensions. A
	// metadata file is written under tempExt first.
	dataExt = ".data"
	metaExt = ".json"
	tempExt = ".tmp"

	// flushEvery is the most bytes that are written without being flushed.
	flushEvery = 64 << 20
	// partialLife is how long an unfinished file stays without being written.
	partialLife = 7 * 24 * time.Hour
	// placeholderDelay is the longest time between recording a final name and
	// creating it. It covers a slow flush of the record.
	placeholderDelay = 10 * time.Second
	// openTries bounds how often another process may take the data file away
	// while it is opened.
	openTries = 10
)

// ErrInUse reports that another program is receiving the same item into the
// same download directory.
var ErrInUse = errors.New("another Drop program is receiving this item")

// partialName matches the files that Drop creates in partialDir.
var partialName = regexp.MustCompile(`^([0-9a-f]{64}(?:-[0-9]+)?)\.(?:data|json|tmp)$`)

// metadata is the content of a metadata file.
type metadata struct {
	Content
	// Bytes is how many bytes of the data file were flushed. Only this count
	// is a resume point: after a power loss a file can have its full length
	// with blocks that were never written.
	Bytes int64 `json:"bytes"`
	// Final is the name that the final step is about to create.
	Final string `json:"final,omitzero"`
}

// partial is one unfinished file that this process receives. One goroutine at
// a time uses it.
type partial struct {
	root    *os.Root
	base    string // path of the pair without an extension
	content Content

	file    *os.File // locked; nil until the first write when nothing was held
	written int64
	durable int64  // the count in the metadata file
	final   string // the final name in the metadata file
	broken  bool   // a flush failed, so written bytes may be lost
}

// key returns the name of the partial file of c, without an extension.
func (c Content) key() string {
	// Strings, integers and this option leave nothing that could fail.
	data, _ := json.Marshal([]any{c.DeviceID, c.Name, c.Size, c.MTime, c.Head}, jsontext.AllowInvalidUTF8(true))
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// durableBytes returns how many bytes of c the pair at base holds durably, and
// whether it has a data file.
func durableBytes(root *os.Root, base string, c Content) (bytes int64, exists bool) {
	info, err := root.Lstat(base + dataExt)
	if err != nil {
		return 0, false
	}
	m, err := readMetadata(root, base)
	if err != nil || m.Content != c || m.Bytes < 0 || m.Bytes > min(c.Size, info.Size()) {
		return 0, true
	}
	return m.Bytes, true
}

// openPartial opens the pair at base at its durable count. When it holds no
// durable bytes, no file is open afterwards: the first write opens it, so that
// thousands of pulled items do not need thousands of open files.
func openPartial(root *os.Root, base string, c Content) (*partial, error) {
	p := &partial{root: root, base: base, content: c}
	file, err := openHeld(root, base)
	if errors.Is(err, fs.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	bytes, _ := durableBytes(root, base, c)
	if bytes == 0 {
		closeData(file)
		return p, nil
	}
	// The bytes after the durable count may never have reached the disk.
	if err := file.Truncate(bytes); err != nil {
		closeData(file)
		return nil, err
	}
	p.file, p.written, p.durable = file, bytes, bytes
	return p, nil
}

// start opens the data file for an item that holds nothing yet.
func (p *partial) start() error {
	if err := p.root.Mkdir(partialDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	file, err := openData(p.root, p.base, os.O_CREATE)
	if err != nil {
		return err
	}
	// Another process may have left a count since the pull. It must be gone
	// from the disk before the bytes it counts are.
	err = p.root.Remove(p.base + metaExt)
	if err == nil {
		syncDir(p.root, partialDir)
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err == nil {
		err = file.Truncate(0)
	}
	if err != nil {
		closeData(file)
		return err
	}
	p.file = file
	return nil
}

// write appends data and flushes when enough bytes came together.
func (p *partial) write(data []byte) error {
	if p.file == nil {
		if err := p.start(); err != nil {
			return err
		}
	}
	if _, err := p.file.WriteAt(data, p.written); err != nil {
		return err
	}
	p.written += int64(len(data))
	if p.written-p.durable >= flushEvery {
		return p.flush()
	}
	return nil
}

// flush makes the written bytes durable and records their count.
func (p *partial) flush() error {
	if err := p.sync(); err != nil {
		return err
	}
	return p.record("")
}

func (p *partial) sync() error {
	// A flush that follows a failed one can succeed although bytes were lost.
	if p.broken {
		return errors.New("an earlier flush failed")
	}
	if err := p.file.Sync(); err != nil {
		p.broken = true
		return err
	}
	return nil
}

// record stores the count of the written bytes, which must be flushed, and the
// final name that is about to be created, if any.
func (p *partial) record(final string) error {
	err := writeMetadata(p.root, p.base, metadata{Content: p.content, Bytes: p.written, Final: final})
	if err == nil {
		p.durable, p.final = p.written, final
	}
	return err
}

// suspend ends the use of an unfinished file. It keeps the durable bytes for a
// later pull.
func (p *partial) suspend() error {
	if p.file == nil {
		return nil
	}
	var err error
	if p.written > p.durable || p.final != "" {
		err = p.flush()
	}
	if p.durable == 0 {
		removePair(p.root, p.base)
	}
	closeData(p.file)
	p.file = nil
	return err
}

// discard deletes an unfinished file.
func (p *partial) discard() error {
	if p.file == nil {
		return discardHeld(p.root, p.base)
	}
	err := removePair(p.root, p.base)
	closeData(p.file)
	p.file = nil
	return err
}

// discardHeld deletes the pair at base, which this process does not use.
func discardHeld(root *os.Root, base string) error {
	file, err := openHeld(root, base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closeData(file)
	return removePair(root, base)
}

// openHeld opens and locks an existing data file and removes what a crash during the
// final step left behind.
func openHeld(root *os.Root, base string) (*os.File, error) {
	file, err := openData(root, base, 0)
	if err != nil {
		return nil, err
	}
	removePlaceholder(root, base)
	return file, nil
}

// openData opens and locks the data file at base. The extra flag is os.O_CREATE or 0.
func openData(root *os.Root, base string, flag int) (*os.File, error) {
	for range openTries {
		file, err := root.OpenFile(base+dataExt, os.O_RDWR|flag, 0o666)
		if err != nil {
			return nil, err
		}
		ok, err := claim(root, base, file)
		if ok {
			return file, nil
		}
		closeData(file)
		if err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%s%s keeps changing", base, dataExt)
}

// claim locks file and reports whether the path of the data file still leads to
// it. Another process may have finished or deleted the file between its opening
// here and the lock.
func claim(root *os.Root, base string, file *os.File) (bool, error) {
	if err := filelock.TryLock(file); err != nil {
		if errors.Is(err, filelock.ErrLocked) {
			return false, ErrInUse
		}
		return false, err
	}
	opened, err := file.Stat()
	if err != nil {
		return false, err
	}
	current, err := root.Lstat(base + dataExt)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !current.Mode().IsRegular() {
		return false, fmt.Errorf("%s%s is not a regular file", base, dataExt)
	}
	return os.SameFile(opened, current), nil
}

// closeData closes a data file and releases its lock.
func closeData(file *os.File) {
	filelock.Unlock(file)
	file.Close()
}

// removePair deletes the files at base. The count goes first, so that it never
// describes a data file that comes later.
func removePair(root *os.Root, base string) error {
	var errs []error
	for _, ext := range []string{metaExt, tempExt, dataExt} {
		if err := root.Remove(base + ext); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// removePlaceholder deletes the empty file that a crash left under the final
// name of the pair at base. The caller has checked that the data file exists:
// this means that it was not yet moved over the empty file.
//
// The metadata names the file only from shortly before it is created. So an
// empty file from the seconds after the record is the one that Drop created,
// and any other file is not.
func removePlaceholder(root *os.Root, base string) {
	m, err := readMetadata(root, base)
	if err != nil || m.Final == "" {
		return
	}
	record, err := root.Lstat(base + metaExt)
	if err != nil {
		return
	}
	info, err := root.Lstat(m.Final)
	if err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		return
	}
	if delay := info.ModTime().Sub(record.ModTime()); delay >= 0 && delay <= placeholderDelay {
		// When this fails, an empty file stays and the item gets another name.
		_ = root.Remove(m.Final)
	}
}

// removeExpired deletes the partial files that were not written for
// partialLife, and the placeholders of all others. It leaves alone what it
// cannot lock and names that Drop does not create.
func removeExpired(root *os.Root, now time.Time) {
	// Without the directory there is nothing to remove.
	entries, _ := fs.ReadDir(root.FS(), partialDir)
	pairs := map[string]bool{} // false when a part is not a regular file
	for _, entry := range entries {
		if match := partialName.FindStringSubmatch(entry.Name()); match != nil {
			regular, seen := pairs[match[1]]
			pairs[match[1]] = entry.Type().IsRegular() && (regular || !seen)
		}
	}
	for name, regular := range pairs {
		if regular {
			removeIfExpired(root, partialDir+"/"+name, now)
		}
	}
}

func removeIfExpired(root *os.Root, base string, now time.Time) {
	expired := now.Sub(lastWritten(root, base)) > partialLife
	if m, _ := readMetadata(root, base); !expired && m.Final == "" {
		return
	}
	file, err := openHeld(root, base)
	if errors.Is(err, fs.ErrNotExist) && expired {
		// Only the metadata is left. Its data file is the one to lock.
		file, err = openData(root, base, os.O_CREATE)
	}
	if err != nil {
		return
	}
	defer closeData(file)
	// Another process may have used the pair before it was locked here.
	if now.Sub(lastWritten(root, base)) > partialLife {
		// What cannot be removed is tried again at the next start.
		_ = removePair(root, base)
	}
}

// lastWritten returns the time of the metadata file. The data file counts only
// without one, because it gets the time of the offer before the final move.
func lastWritten(root *os.Root, base string) time.Time {
	for _, ext := range []string{metaExt, dataExt, tempExt} {
		if info, err := root.Lstat(base + ext); err == nil {
			return info.ModTime()
		}
	}
	return time.Time{}
}

func readMetadata(root *os.Root, base string) (metadata, error) {
	data, err := root.ReadFile(base + metaExt)
	if err != nil {
		return metadata{}, err
	}
	var m metadata
	if err := json.Unmarshal(data, &m); err != nil {
		return metadata{}, err
	}
	return m, nil
}

// writeMetadata replaces the metadata file at base in one step, so that a crash
// leaves the old or the new one.
func writeMetadata(root *os.Root, base string, m metadata) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	temp := base + tempExt
	if err := root.Remove(temp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = root.Rename(temp, base+metaExt)
	}
	if err != nil {
		_ = root.Remove(temp)
		return err
	}
	syncDir(root, partialDir)
	return nil
}

// syncDir makes the names in a directory durable. It is a best effort: some
// file systems refuse it, and Windows has no call for it. There NTFS keeps the
// order of the changes in its journal.
func syncDir(root *os.Root, dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	if d, err := root.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}
