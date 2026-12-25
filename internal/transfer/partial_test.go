package transfer

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// openRoot opens a new download directory.
func openRoot(t *testing.T) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

// contentOf returns the identity of data offered under name.
func contentOf(name string, data []byte) Content {
	return Content{
		DeviceID: "device-1",
		Name:     name,
		Size:     int64(len(data)),
		MTime:    oldMTime,
		Head:     hashOf(data[:min(len(data), HeadSize)]),
	}
}

func baseOf(c Content) string {
	return partialDir + "/" + c.key()
}

func mustOpenPartial(t *testing.T, root *os.Root, c Content) *partial {
	t.Helper()
	p, err := openPartial(root, baseOf(c), c)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func mustWrite(t *testing.T, p *partial, data []byte) {
	t.Helper()
	if err := p.write(data); err != nil {
		t.Fatal(err)
	}
}

// crash ends the use of p as the end of the process would.
func crash(p *partial) {
	if p.file != nil {
		p.file.Close()
	}
}

// storePartial leaves an unfinished file with the first n bytes of data.
func storePartial(t *testing.T, root *os.Root, c Content, data []byte) {
	t.Helper()
	p := mustOpenPartial(t, root, c)
	mustWrite(t, p, data)
	if err := p.suspend(); err != nil {
		t.Fatal(err)
	}
}

func held(root *os.Root, c Content) int64 {
	n, _ := durableBytes(root, baseOf(c), c)
	return n
}

// files lists the regular files and links of the download directory.
func files(t *testing.T, root *os.Root) []string {
	t.Helper()
	var names []string
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, name)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func exists(root *os.Root, name string) bool {
	_, err := root.Lstat(name)
	return err == nil
}

// entries lists everything in the download directory, directories too.
func entries(t *testing.T, root *os.Root) []string {
	t.Helper()
	var names []string
	err := fs.WalkDir(root.FS(), ".", func(name string, _ fs.DirEntry, err error) error {
		names = append(names, name)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestPartialKey(t *testing.T) {
	c := Content{DeviceID: "d", Name: "a<é>.txt", Size: 3, MTime: 5, Head: "ab"}
	if got, want := c.key(), hashOf([]byte(`["d","a<é>.txt",3,5,"ab"]`)); got != want {
		t.Errorf("key = %s, want %s", got, want)
	}
	others := []Content{
		{DeviceID: "e", Name: c.Name, Size: 3, MTime: 5, Head: "ab"},
		{DeviceID: "d", Name: "b", Size: 3, MTime: 5, Head: "ab"},
		{DeviceID: "d", Name: c.Name, Size: 4, MTime: 5, Head: "ab"},
		{DeviceID: "d", Name: c.Name, Size: 3, MTime: 6, Head: "ab"},
		{DeviceID: "d", Name: c.Name, Size: 3, MTime: 5, Head: "ac"},
	}
	for _, other := range others {
		if other.key() == c.key() {
			t.Errorf("%+v has the key of %+v", other, c)
		}
	}
}

// Scenario "Client restarted": the stored bytes are the resume point.
func TestPartialResume(t *testing.T) {
	root := openRoot(t)
	data := testBytes(100_000)
	c := contentOf("photo.jpg", data)
	storePartial(t, root, c, data[:40_000])

	if got := held(root, c); got != 40_000 {
		t.Fatalf("held = %d, want 40000", got)
	}
	p := mustOpenPartial(t, root, c)
	defer crash(p)
	if p.written != 40_000 {
		t.Fatalf("written = %d, want 40000", p.written)
	}
	mustWrite(t, p, data[40_000:])
	if got, err := root.ReadFile(p.base + dataExt); err != nil || !bytes.Equal(got, data) {
		t.Errorf("data file differs from the source: %v", err)
	}
}

// Scenario "Power loss during a transfer": the data file is longer than the
// recorded count and its last blocks were never written.
func TestPartialDataLongerThanCount(t *testing.T) {
	root := openRoot(t)
	data := testBytes(100_000)
	c := contentOf("photo.jpg", data)
	p := mustOpenPartial(t, root, c)
	mustWrite(t, p, data[:30_000])
	if err := p.flush(); err != nil {
		t.Fatal(err)
	}
	if err := p.write(make([]byte, 50_000)); err != nil {
		t.Fatal(err)
	}
	crash(p)

	if got := held(root, c); got != 30_000 {
		t.Fatalf("held = %d, want 30000", got)
	}
	p = mustOpenPartial(t, root, c)
	defer crash(p)
	if info, err := p.file.Stat(); err != nil || info.Size() != 30_000 {
		t.Errorf("data file is %d bytes long, %v, want 30000", info.Size(), err)
	}
	mustWrite(t, p, data[30_000:])
	if got, _ := root.ReadFile(p.base + dataExt); !bytes.Equal(got, data) {
		t.Error("data file differs from the source")
	}
}

func TestPartialFlushesEvery64MiB(t *testing.T) {
	root := openRoot(t)
	block := testBytes(1 << 20)
	c := Content{DeviceID: "d", Name: "big", Size: 200 << 20}
	p := mustOpenPartial(t, root, c)
	defer crash(p)
	for i := range 130 {
		mustWrite(t, p, block)
		want := int64((i+1)/64) * flushEvery
		if got := held(root, c); got != want {
			t.Fatalf("after %d MiB held = %d, want %d", i+1, got, want)
		}
	}
}

func TestPartialNotUsable(t *testing.T) {
	data := testBytes(1000)
	c := contentOf("a.bin", data)
	meta := baseOf(c) + metaExt
	replace := func(old, new string) func(t *testing.T, root *os.Root) {
		return func(t *testing.T, root *os.Root) {
			text, err := root.ReadFile(meta)
			if err != nil || !strings.Contains(string(text), old) {
				t.Fatalf("metadata %s, %v, want %s in it", text, err, old)
			}
			if err := root.WriteFile(meta, []byte(strings.Replace(string(text), old, new, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	tests := []struct {
		name   string
		damage func(t *testing.T, root *os.Root)
	}{
		{"data file shorter than the count", func(t *testing.T, root *os.Root) {
			if err := os.Truncate(filepath.Join(root.Name(), baseOf(c)+dataExt), 599); err != nil {
				t.Fatal(err)
			}
		}},
		{"no data file", func(t *testing.T, root *os.Root) { root.Remove(baseOf(c) + dataExt) }},
		{"no metadata", func(t *testing.T, root *os.Root) { root.Remove(meta) }},
		{"metadata cut off", func(t *testing.T, root *os.Root) {
			if err := root.WriteFile(meta, []byte(`{"deviceId":"dev`), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"other content", replace(`"name":"a.bin"`, `"name":"b.bin"`)},
		{"negative count", replace(`"bytes":600`, `"bytes":-1`)},
		{"count above the size", replace(`"bytes":600`, `"bytes":1001`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := openRoot(t)
			storePartial(t, root, c, data[:600])
			tt.damage(t, root)
			if got := held(root, c); got != 0 {
				t.Errorf("held = %d, want 0", got)
			}
			p := mustOpenPartial(t, root, c)
			defer crash(p)
			mustWrite(t, p, data)
			if got, _ := root.ReadFile(p.base + dataExt); !bytes.Equal(got, data) {
				t.Error("data file differs from the source")
			}
			if exists(root, meta) {
				t.Error("the old count is still there")
			}
		})
	}
}

// A flush that failed once must not be trusted later.
func TestPartialAfterFailedFlush(t *testing.T) {
	root := openRoot(t)
	data := testBytes(1000)
	c := contentOf("a.bin", data)
	p := mustOpenPartial(t, root, c)
	mustWrite(t, p, data[:300])
	if err := p.flush(); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, p, data[300:600])
	p.broken = true
	if err := p.suspend(); err == nil {
		t.Error("suspend reports no error")
	}
	if got := held(root, c); got != 300 {
		t.Errorf("held = %d, want the count of the last good flush, 300", got)
	}
}

func TestPartialDiscard(t *testing.T) {
	root := openRoot(t)
	data := testBytes(1000)
	c := contentOf("a.bin", data)

	p := mustOpenPartial(t, root, c)
	mustWrite(t, p, data[:600])
	if err := p.discard(); err != nil {
		t.Fatal(err)
	}
	if got := files(t, root); len(got) != 0 {
		t.Errorf("after discarding an open file: %q", got)
	}

	storePartial(t, root, c, data[:600])
	if err := discardHeld(root, baseOf(c)); err != nil {
		t.Fatal(err)
	}
	if got := files(t, root); len(got) != 0 {
		t.Errorf("after discarding a held file: %q", got)
	}
	if err := discardHeld(root, baseOf(c)); err != nil {
		t.Errorf("discarding nothing: %v", err)
	}
}

func TestPartialSuspendWithoutBytes(t *testing.T) {
	root := openRoot(t)
	p := mustOpenPartial(t, root, contentOf("a.bin", nil))
	if err := p.start(); err != nil {
		t.Fatal(err)
	}
	if err := p.suspend(); err != nil {
		t.Fatal(err)
	}
	if got := files(t, root); len(got) != 0 {
		t.Errorf("files = %q, want none", got)
	}
}

// Scenarios "Old partial file" and "Foreign files".
func TestRemoveExpired(t *testing.T) {
	root := openRoot(t)
	now := time.Now()
	data := testBytes(1000)
	age := func(name string, days int) {
		t.Helper()
		if err := root.Chtimes(name, time.Time{}, now.Add(-time.Duration(days)*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	put := func(name string) {
		t.Helper()
		if err := root.WriteFile(name, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		age(name, 100)
	}

	old, fresh := contentOf("old", data), contentOf("fresh", data)
	storePartial(t, root, old, data[:600])
	age(baseOf(old)+metaExt, 8)
	// The data file can carry the time of the offer.
	storePartial(t, root, fresh, data[:600])
	age(baseOf(fresh)+metaExt, 6)
	age(baseOf(fresh)+dataExt, 1000)

	put(partialDir + "/" + contentOf("onlyData", data).key() + dataExt)
	put(partialDir + "/" + contentOf("onlyMeta", data).key() + metaExt)
	second := partialDir + "/" + contentOf("second", data).key() + "-1"
	put(second + dataExt)
	put(second + metaExt)
	put(second + tempExt)

	foreignDir := partialDir + "/" + contentOf("dir", data).key() + dataExt
	if err := root.Mkdir(foreignDir, 0o700); err != nil {
		t.Fatal(err)
	}
	age(foreignDir, 100)
	keep := []string{
		partialDir + "/notes.txt",
		partialDir + "/" + strings.ToUpper(old.key()) + "X" + dataExt,
		partialDir + "/" + old.key() + ".txt",
		partialDir + "/" + old.key(),
		"backup.drop",
		old.key() + dataExt,
	}
	for _, name := range keep {
		put(name)
	}
	keep = append(keep, foreignDir, baseOf(fresh)+dataExt, baseOf(fresh)+metaExt)

	removeExpired(root, now)

	for _, name := range keep {
		if !exists(root, name) {
			t.Errorf("%s was deleted", name)
		}
	}
	if got := files(t, root); len(got) != len(keep)-1 { // files leaves out foreignDir
		t.Errorf("files = %q, want only %q", got, keep)
	}
	if got := held(root, fresh); got != 600 {
		t.Errorf("held = %d, want 600", got)
	}
}

func TestRemoveExpiredWithoutDirectory(t *testing.T) {
	root := openRoot(t)
	removeExpired(root, time.Now())
	if exists(root, partialDir) {
		t.Error("the clean-up created the directory")
	}
}

// A link that stands in the place of a data file must not be written through.
func TestPartialDataFileIsALink(t *testing.T) {
	root := openRoot(t)
	data := testBytes(1000)
	c := contentOf("a.bin", data)
	if err := root.Mkdir(partialDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("precious", []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink("../precious", baseOf(c)+dataExt); err != nil {
		t.Skipf("no symbolic links: %v", err)
	}
	if _, err := openPartial(root, baseOf(c), c); err == nil {
		t.Error("the link was opened")
	}
	p := &partial{root: root, base: baseOf(c), content: c}
	if err := p.write(data); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("write = %v, want a refusal", err)
	}
	if got, _ := root.ReadFile("precious"); string(got) != "precious" {
		t.Errorf("the target of the link is now %q", got)
	}
}

// Scenario "Short name on Windows", with symbolic links in place of the short
// name, at the first and at a deeper directory of the path.
func TestSinkAliasOfThePartialDir(t *testing.T) {
	s := openSink(t, t.TempDir())
	if err := s.root.Mkdir("photos", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.root.Symlink(partialDir, "DROP-P~1"); err != nil {
		t.Skipf("no symbolic links: %v", err)
	}
	if err := s.root.Symlink("../"+partialDir, "photos/inner"); err != nil {
		t.Fatal(err)
	}
	data := testBytes(1000)
	for i, name := range []string{"DROP-P~1/x/a.json", "DROP-P~1/a.json", "photos/inner/x/a.json"} {
		id := strconv.Itoa(i)
		c := contentOf(name, data)
		mustOpen(t, s, id, c, 0)
		mustReceive(t, s, id, data)
		before := entries(t, s.root)
		if _, err := s.Finish(id); !errors.Is(err, ErrWrite) {
			t.Errorf("Finish(%s) = %v, want ErrWrite", name, err)
		}
		if got := entries(t, s.root); !slices.Equal(got, before) {
			t.Errorf("after %s: %q, want %q", name, got, before)
		}
		if err := s.Suspend(id); err != nil {
			t.Error(err)
		}
		if got := s.Held(c); got != 1000 {
			t.Errorf("Held(%s) = %d, want the whole partial file, 1000", name, got)
		}
	}
	// Other directories on the way stay usable.
	receive(t, s, "ok", contentOf("photos/2026/a.jpg", data), data, "photos/2026/a.jpg")
}
