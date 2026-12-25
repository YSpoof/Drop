package enginetest_test

import (
	"archive/zip"
	"bytes"
	"encoding/json/v2"
	"hash/crc32"
	"io"
	"os"
	"regexp"
	"slices"
	"testing"
	"time"
	"unicode/utf16"

	"drop/internal/web/enginetest"
)

func TestSave(t *testing.T) {
	enginetest.Unit(t, "save_test.js")
}

// storedFile is a file that the page stores before it saves it, with its text
// or with size bytes that follow from its name.
type storedFile struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	MTime int64   `json:"mtime"`
	Size  int     `json:"size"`
	Text  *string `json:"text,omitempty"`
}

// bytes returns the content that fill of save_test.js writes.
func (f storedFile) bytes() []byte {
	if f.Text != nil {
		return []byte(*f.Text)
	}
	// JavaScript counts the length of the name in UTF-16 units.
	length := len(utf16.Encode([]rune(f.Name)))
	data := make([]byte, f.Size)
	for i := range data {
		data[i] = byte((i*31 + length) % 251)
	}
	return data
}

type saveResult struct {
	Saved   []string `json:"saved"`
	Name    string   `json:"name"`
	Gone    []string `json:"gone"`
	Refused bool     `json:"refused"`
}

const saveModule = `(await import("../test/save_test.js"))`

// saving is a page with stored files.
type saving struct {
	browser *enginetest.Browser
	page    *enginetest.Page
}

func newSaving(t *testing.T, files ...storedFile) saving {
	t.Helper()
	server := enginetest.NewServer(t)
	b := enginetest.NewProfile(t).Start(t)
	p := b.Open(t, server.URL+blank)
	list, err := json.Marshal(files)
	if err != nil {
		t.Fatal(err)
	}
	enginetest.Eval[any](t, p, `(async () => `+saveModule+`.fill(`+string(list)+`))()`)
	return saving{b, p}
}

// save saves the items and returns what save.js reports and the downloaded
// file, which must have the reported name.
func (s saving) save(t *testing.T, ids ...string) (saveResult, []byte) {
	t.Helper()
	list, err := json.Marshal(ids)
	if err != nil {
		t.Fatal(err)
	}
	result := enginetest.Eval[saveResult](t, s.page, `(async () => `+saveModule+`.saveStored(`+string(list)+`))()`)
	download := s.browser.Download(t)
	data, err := os.ReadFile(download.Path)
	if err != nil {
		t.Fatal(err)
	}
	if download.Name != result.Name {
		t.Errorf("downloaded as %q, reported %q", download.Name, result.Name)
	}
	return result, data
}

func TestSaveOneFile(t *testing.T) {
	file := storedFile{ID: "1", Name: "photos/2026/relatório: a?.jpg", Size: 3<<20 + 5}
	s := newSaving(t, file)

	result, data := s.save(t, "1")
	if want := "relatório_ a_.jpg"; result.Name != want {
		t.Errorf("name %q, want %q", result.Name, want)
	}
	if !bytes.Equal(data, file.bytes()) {
		t.Errorf("%d bytes differ from the %d stored", len(data), file.Size)
	}
	first := enginetest.Eval[[]int64](t, s.page, `(async () => `+saveModule+`.savedTimes(["1"]))()`)
	if first[0] == 0 {
		t.Error("the copy is not marked as saved")
	}

	// Saving again needs no peer.
	again, data := s.save(t, "1")
	if again.Name != result.Name || !bytes.Equal(data, file.bytes()) {
		t.Errorf("saved again as %q with %d bytes", again.Name, len(data))
	}
}

func TestSaveNoPeerContentOnTheSite(t *testing.T) {
	markup := `<!doctype html><script>opener = top.ran = "peer script"</script>`
	s := newSaving(t, storedFile{ID: "1", Name: "invoice.html", Text: &markup})
	const where = `location.href + " " + (window.ran ?? "") + " " + document.body.innerHTML`
	before := enginetest.Eval[string](t, s.page, where)
	// The type decides whether a browser shows what the URL holds.
	enginetest.Eval[any](t, s.page, `{
		const create = URL.createObjectURL;
		window.types = [];
		void (URL.createObjectURL = (blob) => (types.push(blob.type), create(blob)));
	}`)

	result, data := s.save(t, "1")
	if result.Name != "invoice.html" || string(data) != markup {
		t.Errorf("name %q, content %q", result.Name, data)
	}
	if types := enginetest.Eval[[]string](t, s.page, "types"); !slices.Equal(types, []string{"application/octet-stream"}) {
		t.Errorf("object URLs of the types %q", types)
	}
	if after := enginetest.Eval[string](t, s.page, where); after != before {
		t.Errorf("the page changed from %q to %q", before, after)
	}
}

func TestSaveZip(t *testing.T) {
	// The format keeps the local time in steps of 2 seconds.
	modified := time.Date(2019, 3, 14, 15, 9, 26, 0, time.Local)
	mtime := modified.UnixMilli()
	files := []storedFile{
		{ID: "1", Name: "photos/a.jpg", MTime: mtime, Size: 3<<20 + 1},
		{ID: "2", Name: "photos/trip/b.jpg", MTime: mtime, Size: 0},
		{ID: "3", Name: "photos/A.jpg", MTime: mtime, Size: 17},
		{ID: "4", Name: "ação.txt", MTime: mtime, Size: 70_000},
	}
	s := newSaving(t, files...)

	for _, c := range []struct {
		ids     []string
		name    string
		entries []string
	}{
		{[]string{"1", "2", "3"}, `^photos\.zip$`, []string{"photos/a.jpg", "photos/trip/b.jpg", "photos/A (1).jpg"}},
		{[]string{"4", "1"}, `^Drop-\d{4}-\d{2}-\d{2}-\d{4}\.zip$`, []string{"ação.txt", "photos/a.jpg"}},
	} {
		result, data := s.save(t, c.ids...)
		if !regexp.MustCompile(c.name).MatchString(result.Name) || !slices.Equal(result.Saved, c.ids) {
			t.Errorf("name %q, saved %q", result.Name, result.Saved)
		}
		archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if len(archive.File) != len(c.ids) {
			t.Fatalf("%d entries", len(archive.File))
		}
		for i, entry := range archive.File {
			want := files[slices.IndexFunc(files, func(f storedFile) bool { return f.ID == c.ids[i] })].bytes()
			if entry.Name != c.entries[i] || entry.NonUTF8 || entry.Method != zip.Store {
				t.Errorf("entry %d: name %q, method %d", i, entry.Name, entry.Method)
			}
			if entry.UncompressedSize64 != uint64(len(want)) || entry.CRC32 != crc32.ChecksumIEEE(want) {
				t.Errorf("%s: size %d, CRC-32 %08x", entry.Name, entry.UncompressedSize64, entry.CRC32)
			}
			if got := entry.Modified.Format(time.DateTime); got != modified.Format(time.DateTime) {
				t.Errorf("%s: time %s", entry.Name, got)
			}
			reader, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			content, err := io.ReadAll(reader)
			if err != nil || !bytes.Equal(content, want) {
				t.Errorf("%s: %d bytes differ, %v", entry.Name, len(content), err)
			}
		}
	}
}

func TestSaveCopyGone(t *testing.T) {
	kept := storedFile{ID: "2", Name: "b.txt", Size: 100}
	s := newSaving(t, storedFile{ID: "1", Name: "a.txt", Size: 100}, kept)
	enginetest.Eval[any](t, s.page, `(async () => `+saveModule+`.discard("1"))()`)

	result, data := s.save(t, "1", "2")
	if result.Name != "b.txt" || !slices.Equal(result.Gone, []string{"1"}) || !bytes.Equal(data, kept.bytes()) {
		t.Errorf("result %+v, %d bytes", result, len(data))
	}
}
