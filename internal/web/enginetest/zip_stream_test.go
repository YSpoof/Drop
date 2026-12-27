package enginetest_test

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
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

type savedZip struct {
	// End64 tells whether the zip needs the 64-bit end records.
	End64 bool        `json:"end64"`
	Files []savedFile `json:"files"`
}

type savedFile struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
	// Stamp is the time of the entry as the zip states it, in no zone.
	Stamp string `json:"stamp"`
	// Zip64 is the length of the 64-bit values in the central header.
	Zip64 int `json:"zip64"`
	// Deflated tells that the entry is deflate of stored blocks, not stored.
	Deflated bool `json:"deflated"`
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

func checkZip(t *testing.T, path string, want savedZip) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.File) != len(want.Files) {
		t.Fatalf("%d entries, want %d", len(r.File), len(want.Files))
	}
	if got := bytes.Contains(raw, []byte("PK\x06\x06")); got != want.End64 {
		t.Errorf("64-bit end records: %v, want %v", got, want.End64)
	}
	for i, f := range r.File {
		if err := checkEntry(raw, f, want.Files[i]); err != nil {
			t.Fatalf("entry %d %q: %v", i, f.Name, err)
		}
	}
}

func checkEntry(raw []byte, f *zip.File, want savedFile) error {
	if f.Name != want.Name || f.Flags&0x800 == 0 {
		return fmt.Errorf("name %q with flags %#x, want %q in UTF-8", f.Name, f.Flags, want.Name)
	}
	// Made on Unix, which is what makes unzip take the name as UTF-8, by the
	// version that reads it; and so with the mode of a regular file.
	if made := 3<<8 | f.ReaderVersion; f.CreatorVersion != made || f.Mode() != 0o600 {
		return fmt.Errorf("made by %#x with mode %v, want %#x with -rw-------", f.CreatorVersion, f.Mode(), made)
	}
	size := uint64(len(want.Data))
	method, packed := zip.Store, size
	if want.Deflated {
		method, packed = zip.Deflate, deflatedLength(size)
	}
	if f.Method != method {
		return fmt.Errorf("method %d, want %d", f.Method, method)
	}
	if f.UncompressedSize64 != size || f.CompressedSize64 != packed {
		return fmt.Errorf("sizes %d and %d, want %d and %d", f.UncompressedSize64, f.CompressedSize64, size, packed)
	}
	if sum := crc32.ChecksumIEEE(want.Data); f.CRC32 != sum {
		return fmt.Errorf("CRC-32 %08x, want %08x", f.CRC32, sum)
	}
	if stamp := f.Modified.UTC().Format(time.DateTime); stamp != want.Stamp {
		return fmt.Errorf("time %s, want %s", stamp, want.Stamp)
	}

	content, err := f.Open()
	if err != nil {
		return err
	}
	defer content.Close()
	data, err := io.ReadAll(content)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, want.Data) {
		return fmt.Errorf("content %q, want %q", data, want.Data)
	}

	// The extra field of the central header holds nothing but the 64-bit values.
	extra := 0
	if want.Zip64 > 0 {
		extra = 4 + want.Zip64
	}
	if len(f.Extra) != extra || extra > 0 && binary.LittleEndian.Uint16(f.Extra) != 1 {
		return fmt.Errorf("central extra %x, want %d bytes of 64-bit values", f.Extra, want.Zip64)
	}
	// The local header has both sizes there, when they are big.
	offset, err := f.DataOffset()
	if err != nil {
		return err
	}
	var local []byte
	if want.Zip64 >= 16 {
		local = binary.LittleEndian.AppendUint16(local, 1)
		local = binary.LittleEndian.AppendUint16(local, 16)
		local = binary.LittleEndian.AppendUint64(local, size)
		local = binary.LittleEndian.AppendUint64(local, packed)
	}
	if header := append([]byte(want.Name), local...); !bytes.HasSuffix(raw[:offset], header) {
		return fmt.Errorf("local header does not end with %x", header)
	}
	return nil
}
