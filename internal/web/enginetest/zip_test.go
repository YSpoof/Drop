package enginetest_test

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"testing"
	"time"

	"drop/internal/web/enginetest"
)

func TestZip(t *testing.T) {
	enginetest.Unit(t, "zip_test.js")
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

// The zips of the page, read by another implementation of the format.
func TestZipRead(t *testing.T) {
	server := enginetest.NewServer(t)
	b := enginetest.NewProfile(t).Start(t)
	for _, name := range []string{
		"plain", "extremeTimes", "sizeAtLimit", "positionAtLimit", "belowLimit",
		"size", "position", "sizeAndPosition", "count", "belowCount", "entries5000", "entries65535",
	} {
		t.Run(name, func(t *testing.T) {
			// A tab for each case: Chrome drops, without any sign, what a tab
			// downloads after its first 10 downloads within a second.
			p := b.Open(t, server.URL+blank)
			defer p.Close()
			p.Timeout = 3 * time.Minute
			want := enginetest.Eval[savedZip](t, p,
				fmt.Sprintf(`import("../test/zip_test.js").then((m) => m.save(%q))`, name))
			download := b.Download(t)
			if download.Name != name+".zip" {
				t.Fatalf("downloaded %q", download.Name)
			}
			checkZip(t, download.Path, want)
		})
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
