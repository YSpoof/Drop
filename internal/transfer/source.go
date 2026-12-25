package transfer

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"
)

// headBytes is the length of the start of a file that identifies its content.
const headBytes = 64 << 10

var (
	// ErrRead reports that a file to send cannot be read.
	ErrRead = errors.New("cannot read the file")
	// ErrChanged reports that a file to send no longer equals its offer, or is
	// gone.
	ErrChanged = errors.New("the file changed since its offer")
)

// Content is the identity of an offered file. Two offers with equal Content
// are the same content.
type Content struct {
	// DeviceID is the sender. A Source leaves it empty.
	DeviceID string `json:"deviceId"`
	// Name is the offered name, before CleanName.
	Name string `json:"name"`
	// Size is the length in bytes.
	Size int64 `json:"size"`
	// MTime is the modification time in milliseconds since 1970-01-01 UTC.
	MTime int64 `json:"mtime"`
	// Head is the hexadecimal SHA-256 of the first 64 KiB.
	Head string `json:"head"`
}

// Source is one file to send. It is safe for concurrent use.
type Source interface {
	// Content returns what the offer states.
	Content() Content

	// Open returns a reader for the bytes from offset to the end. Open checks
	// that the file still equals its offer, and the reader checks it again
	// after the last byte: it returns io.EOF only when every byte was read and
	// the file is unchanged. So the end-of-stream frame may be sent when a
	// Read that follows the sending of the last byte returns io.EOF. Errors
	// wrap ErrRead or ErrChanged.
	Open(offset int64) (io.ReadCloser, error)
}

// FileSource is a Source that reads a file from disk.
type FileSource struct {
	path    string
	modTime time.Time // with the full precision of the file system
	content Content
}

// NewFileSource reads what an offer states about the file at path. The name is
// a relative path with "/" separators. Bytes of it that are not UTF-8 become
// U+FFFD, because an offer cannot carry them. Errors wrap ErrRead or
// ErrChanged.
func NewFileSource(path, name string) (*FileSource, error) {
	// Stat comes first because opening a named pipe would block.
	info, err := os.Stat(path)
	if err != nil {
		return nil, readError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrRead, path)
	}
	s := &FileSource{path: path, modTime: info.ModTime(), content: Content{
		Name:  strings.ToValidUTF8(name, "\uFFFD"),
		Size:  info.Size(),
		MTime: info.ModTime().UnixMilli(),
	}}
	f, err := os.Open(path)
	if err != nil {
		return nil, readError(err)
	}
	defer f.Close()
	if s.content.Head, err = headOf(f); err != nil {
		return nil, readError(err)
	}
	if err := s.check(f); err != nil {
		return nil, err
	}
	return s, nil
}

// Content implements Source.
func (s *FileSource) Content() Content {
	return s.content
}

// Open implements Source.
func (s *FileSource) Open(offset int64) (io.ReadCloser, error) {
	if offset < 0 || offset > s.content.Size {
		return nil, fmt.Errorf("%w: offset %d of %d bytes", ErrRead, offset, s.content.Size)
	}
	f, err := os.Open(s.path)
	if err != nil {
		return nil, readError(err)
	}
	if err := s.check(f); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		f.Close()
		return nil, readError(err)
	}
	return &sourceReader{source: s, file: f, left: s.content.Size - offset}, nil
}

// check compares size and modification time with the offer, both of the open
// file and of the file that the path leads to now: a program that saves by
// renaming leaves the open file untouched.
func (s *FileSource) check(f *os.File) error {
	opened, err := f.Stat()
	if err != nil {
		return readError(err)
	}
	current, err := os.Stat(s.path)
	if err != nil {
		return readError(err)
	}
	for _, info := range []fs.FileInfo{opened, current} {
		if info.Size() != s.content.Size || !info.ModTime().Equal(s.modTime) {
			return fmt.Errorf("%w: %s", ErrChanged, s.path)
		}
	}
	return nil
}

type sourceReader struct {
	source *FileSource
	file   *os.File
	left   int64
}

func (r *sourceReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.left == 0 {
		if err := r.source.check(r.file); err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	n, err := r.file.Read(p[:min(int64(len(p)), r.left)])
	r.left -= int64(n)
	switch {
	case n > 0:
		// An error comes back on the next call.
		return n, nil
	case err == io.EOF:
		return 0, fmt.Errorf("%w: %s ends early", ErrChanged, r.source.path)
	default:
		return 0, readError(err)
	}
}

func (r *sourceReader) Close() error {
	return r.file.Close()
}

// readError wraps an error of a file to send. A file that is gone counts as
// changed.
func readError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", ErrChanged, err)
	}
	return fmt.Errorf("%w: %w", ErrRead, err)
}

// headOf returns the hexadecimal SHA-256 of the first 64 KiB of r.
func headOf(r io.Reader) (string, error) {
	hash := sha256.New()
	if _, err := io.Copy(hash, io.LimitReader(r, headBytes)); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
