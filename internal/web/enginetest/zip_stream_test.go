package enginetest_test

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"drop/internal/web/enginetest"
)

func TestZipStream(t *testing.T) {
	enginetest.Unit(t, "zipStream_test.js")
}

type streamedZip struct {
	savedZip
	Zip []byte `json:"zip"`
}

// The zips of the writer, read by another implementation of the format.
func TestZipStreamRead(t *testing.T) {
	p := openZipStream(t)
	for _, name := range []string{
		"oneSmallFile", "emptyArchive", "fileOfSizeZero", "unusualNames", "blockLimits", "unevenChunks",
		"entries65536",
	} {
		t.Run(name, func(t *testing.T) {
			made := enginetest.Eval[streamedZip](t, p,
				fmt.Sprintf(`import("../test/zipStream_test.js").then((m) => m.build(%q))`, name))
			path := filepath.Join(t.TempDir(), name+".zip")
			if err := os.WriteFile(path, made.Zip, 0o600); err != nil {
				t.Fatal(err)
			}
			checkZip(t, path, made.savedZip)
			checkDescriptors(t, made)
		})
	}
}

// Info-ZIP's unzip picks the character set of a name by the system that made the
// entry, whatever the UTF-8 flag says, so its own listing is compared.
func TestZipStreamUnzipNames(t *testing.T) {
	made := enginetest.Eval[streamedZip](t, openZipStream(t),
		`import("../test/zipStream_test.js").then((m) => m.build("accentedNames"))`)
	path := filepath.Join(t.TempDir(), "accentedNames.zip")
	if err := os.WriteFile(path, made.Zip, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Run("unzip", func(t *testing.T) {
		unzip, err := exec.LookPath("unzip")
		if err != nil {
			t.Skip("unzip is not installed: its listing of the names is not checked")
		}
		var want strings.Builder
		for _, f := range made.Files {
			want.WriteString(f.Name + "\n")
		}
		list := func(locale string) string {
			cmd := exec.Command(unzip, "-Z1", path)
			cmd.Env = append(cmd.Environ(), "LC_ALL="+locale)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("LC_ALL=%s: %v: %s", locale, err, out)
			}
			t.Logf("LC_ALL=%s lists %q", locale, out)
			return string(out)
		}
		// The C locale passes the bytes of a name through: its listing is only logged.
		list("C")
		if got := list("C.UTF-8"); got != want.String() {
			t.Errorf("unzip lists %q, want %q", got, want.String())
		}
	})
	checkZip(t, path, made.savedZip)
}

func openZipStream(t *testing.T) *enginetest.Page {
	t.Helper()
	server := enginetest.NewServer(t)
	p := enginetest.NewProfile(t).Start(t).Open(t, server.URL+blank)
	p.Timeout = 3 * time.Minute
	return p
}

// The bytes of a file of size bytes as stored blocks of deflate: at most 65535
// bytes in each, behind 5 bytes of header, and one block for an empty file.
func deflatedLength(size uint64) uint64 {
	return size + 5*max(1, (size+0xfffe)/0xffff)
}

// Go's reader takes only the CRC-32 of a data descriptor, so the whole record
// behind each content is compared here.
func checkDescriptors(t *testing.T, made streamedZip) {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(made.Zip), int64(len(made.Zip)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range r.File {
		offset, err := f.DataOffset()
		if err != nil {
			t.Fatal(err)
		}
		var want []byte
		for _, field := range []uint64{0x08074b50, uint64(f.CRC32), f.CompressedSize64, f.UncompressedSize64} {
			want = binary.LittleEndian.AppendUint32(want, uint32(field))
		}
		if !bytes.HasPrefix(made.Zip[offset+int64(f.CompressedSize64):], want) {
			t.Fatalf("%q: no descriptor %x behind the content", f.Name, want)
		}
	}
}

// sparseZip is a zip of which only the records and the small contents are
// known, the rest is zeros.
type sparseZip struct {
	Length int64 `json:"length"`
	Pieces []struct {
		At    int64  `json:"at"`
		Bytes []byte `json:"bytes"`
	} `json:"pieces"`
}

func (s sparseZip) ReadAt(p []byte, off int64) (int, error) {
	n := int(min(int64(len(p)), max(s.Length-off, 0)))
	clear(p[:n])
	for _, piece := range s.Pieces {
		from := max(off, piece.At)
		if to := min(off+int64(n), piece.At+int64(len(piece.Bytes))); from < to {
			copy(p[from-off:], piece.Bytes[from-piece.At:to-piece.At])
		}
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// Entries of 4 GiB and more and behind 4 GiB, without their gigabytes.
func TestZipStreamReadZip64(t *testing.T) {
	const big = 5 << 30
	made := enginetest.Eval[sparseZip](t, openZipStream(t),
		fmt.Sprintf(`import("../test/zipStream_test.js").then((m) => m.sparse([%d, 3]))`, int64(big)))
	r, err := zip.NewReader(made, made.Length)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.File) != 2 {
		t.Fatalf("%d entries, want 2", len(r.File))
	}
	// A local header of 30 bytes, the name and 20 bytes of 64-bit sizes; behind
	// the content a descriptor of 24 bytes.
	const first = 30 + 1 + 20
	for i, want := range []struct {
		size   uint64
		offset int64
	}{{big, first}, {3, first + int64(deflatedLength(big)) + 24 + 30 + 1}} {
		f := r.File[i]
		offset, err := f.DataOffset()
		if err != nil {
			t.Fatal(err)
		}
		packed := deflatedLength(want.size)
		if f.UncompressedSize64 != want.size || f.CompressedSize64 != packed || offset != want.offset {
			t.Errorf("entry %d: %d and %d bytes at %d, want %d and %d at %d",
				i, f.UncompressedSize64, f.CompressedSize64, offset, want.size, packed, want.offset)
		}
	}
	// Reading the small one to its end compares its CRC-32.
	content, err := r.File[1].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer content.Close()
	if data, err := io.ReadAll(content); err != nil || !bytes.Equal(data, make([]byte, 3)) {
		t.Fatalf("content %x: %v", data, err)
	}
}
