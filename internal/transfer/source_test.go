package transfer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

const oldMTime = 1_560_000_000_123 // June 2019

// testBytes returns n bytes that differ from block to block.
func testBytes(n int) []byte {
	data := make([]byte, n)
	for i := range data {
		data[i] = byte(i ^ i>>8 ^ i>>16)
	}
	return data
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// writeSource writes a file with an old modification time, so that any later
// write changes it.
func writeSource(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.bin")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	setMTime(t, path)
	return path
}

func setMTime(t *testing.T, path string) {
	t.Helper()
	if err := os.Chtimes(path, time.Time{}, time.UnixMilli(oldMTime)); err != nil {
		t.Fatal(err)
	}
}

func newSource(t *testing.T, path string) *FileSource {
	t.Helper()
	s, err := NewFileSource(path, filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFileSourceContent(t *testing.T) {
	tests := []struct {
		name string
		size int
	}{
		{"scenario Empty file", 0},
		{"one byte", 1},
		{"under 64 KiB", headBytes - 1},
		{"64 KiB", headBytes},
		{"scenario Single file", 100_000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := testBytes(tt.size)
			s := newSource(t, writeSource(t, data))
			want := Content{
				Name:  "source.bin",
				Size:  int64(tt.size),
				MTime: oldMTime,
				Head:  hashOf(data[:min(tt.size, headBytes)]),
			}
			if got := s.Content(); got != want {
				t.Errorf("Content() = %+v, want %+v", got, want)
			}
			for _, offset := range []int{0, tt.size / 2, tt.size} {
				r, err := s.Open(int64(offset))
				if err != nil {
					t.Fatal(err)
				}
				got, err := io.ReadAll(r)
				if err != nil || !bytes.Equal(got, data[offset:]) {
					t.Errorf("read from %d = %d bytes, %v, want %d bytes", offset, len(got), err, tt.size-offset)
				}
				if err := r.Close(); err != nil {
					t.Error(err)
				}
			}
		})
	}
	empty := newSource(t, writeSource(t, nil)).Content().Head
	if empty != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Errorf("head of an empty file = %s", empty)
	}
}

func TestFileSourceOffsetOutside(t *testing.T) {
	s := newSource(t, writeSource(t, testBytes(10)))
	for _, offset := range []int64{-1, 11} {
		if _, err := s.Open(offset); !errors.Is(err, ErrRead) {
			t.Errorf("Open(%d) = %v, want ErrRead", offset, err)
		}
	}
}

func TestFileSourceNameNotUTF8(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux stores such names")
	}
	path := filepath.Join(t.TempDir(), "caf\xe9.txt")
	if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
		t.Skipf("the file system refuses the name: %v", err)
	}
	s := newSource(t, path)
	if got := s.Content().Name; got != "caf\uFFFD.txt" {
		t.Errorf("Name = %q", got)
	}
	r, err := s.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got, err := io.ReadAll(r); err != nil || string(got) != "abc" {
		t.Errorf("read %q, %v", got, err)
	}
}

func TestFileSourceNotAFile(t *testing.T) {
	if _, err := NewFileSource(t.TempDir(), "x"); !errors.Is(err, ErrRead) {
		t.Errorf("directory: %v, want ErrRead", err)
	}
	if _, err := NewFileSource(filepath.Join(t.TempDir(), "missing"), "x"); !errors.Is(err, ErrChanged) {
		t.Errorf("missing file: %v, want ErrChanged", err)
	}
}

func TestFileSourceUnreadable(t *testing.T) {
	path := writeSource(t, testBytes(10))
	s := newSource(t, path)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Open(path); err == nil {
		f.Close()
		t.Skip("permissions do not apply to this user")
	}
	if _, err := s.Open(0); !errors.Is(err, ErrRead) {
		t.Errorf("Open = %v, want ErrRead", err)
	}
}

// Requirement "File changed since its offer".
func TestFileSourceChanged(t *testing.T) {
	const size = 200_000
	appendByte := func(t *testing.T, path string) {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	changes := []struct {
		name   string
		change func(t *testing.T, path string)
	}{
		{"scenario File grows while it is sent", appendByte},
		{"grows and keeps its time", func(t *testing.T, path string) {
			appendByte(t, path)
			setMTime(t, path)
		}},
		{"shrinks", func(t *testing.T, path string) {
			if err := os.Truncate(path, size/2); err != nil {
				t.Fatal(err)
			}
			setMTime(t, path)
		}},
		{"scenario Same size, new content", func(t *testing.T, path string) {
			if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"replaced by a rename", func(t *testing.T, path string) {
			if err := os.WriteFile(path+".new", make([]byte, size), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path+".new", path); err != nil {
				t.Fatal(err)
			}
		}},
		{"removed", func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range changes {
		t.Run(c.name+"/before the first byte", func(t *testing.T) {
			path := writeSource(t, testBytes(size))
			s := newSource(t, path)
			c.change(t, path)
			if _, err := s.Open(0); !errors.Is(err, ErrChanged) {
				t.Errorf("Open = %v, want ErrChanged", err)
			}
		})
		// The last case changes the file when every byte is already read.
		for _, before := range []int64{1000, size} {
			t.Run(c.name+"/while it is read", func(t *testing.T) {
				path := writeSource(t, testBytes(size))
				r, err := newSource(t, path).Open(0)
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				if _, err := io.CopyN(io.Discard, r, before); err != nil {
					t.Fatal(err)
				}
				c.change(t, path)
				if n, err := io.Copy(io.Discard, r); !errors.Is(err, ErrChanged) || n > size-before {
					t.Errorf("read %d more bytes, %v, want ErrChanged", n, err)
				}
			})
		}
	}
}
