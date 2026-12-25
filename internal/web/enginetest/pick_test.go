package enginetest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

func TestPick(t *testing.T) {
	enginetest.Unit(t, "pick_test.js")
}

type dropped struct {
	Files []struct {
		Name string  `json:"name"`
		Text *string `json:"text"`
	} `json:"files"`
	Problems []string `json:"problems"`
}

// drop drops the files and folders at paths onto a fresh page and returns what
// pick.js made of them.
func drop(t *testing.T, p *enginetest.Page, paths ...string) []dropped {
	t.Helper()
	enginetest.Eval[any](t, p, `import("../test/pick_test.js").then((m) => m.listen())`)
	data := &input.DragData{Items: []*input.DragDataItem{}, Files: paths, DragOperationsMask: 1}
	for _, kind := range []input.DispatchDragEventType{
		input.DispatchDragEventTypeDragEnter,
		input.DispatchDragEventTypeDragOver,
		input.DispatchDragEventTypeDrop,
	} {
		_, err := chromedp.Call(p.Context(), input.DispatchDragEvent,
			input.DispatchDragEventParams{Type: kind, X: 10, Y: 10, Data: data})
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	return enginetest.Eval[[]dropped](t, p, "dropped")
}

// contents returns "name=text" of all files, sorted, and "name=?" for a file
// whose content the browser cannot read.
func contents(d dropped) []string {
	var list []string
	for _, f := range d.Files {
		text := "?"
		if f.Text != nil {
			text = *f.Text
		}
		list = append(list, f.Name+"="+text)
	}
	slices.Sort(list)
	return list
}

// write makes the files below dir, each with its name as content.
func write(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPickDrop(t *testing.T) {
	server := enginetest.NewServer(t)
	p := enginetest.NewProfile(t).Start(t).Open(t, server.URL+blank)
	dir := t.TempDir()

	t.Run("two files", func(t *testing.T) {
		write(t, dir, "um arquivo.txt", ".env")
		got := drop(t, p, filepath.Join(dir, "um arquivo.txt"), filepath.Join(dir, ".env"))
		if len(got) != 2 {
			t.Fatalf("%d picked: %v", len(got), got)
		}
		for i, want := range []string{"um arquivo.txt", ".env"} {
			if c := contents(got[i]); !slices.Equal(c, []string{want + "=" + want}) || len(got[i].Problems) != 0 {
				t.Errorf("picked %d: %q, problems %q", i, c, got[i].Problems)
			}
		}
	})

	t.Run("folder of 250 files", func(t *testing.T) {
		var names, want []string
		for i := range 250 {
			// 130 in one folder, more than one call of readEntries returns.
			sub := ""
			switch {
			case i >= 200:
				sub = "a/b/"
			case i >= 130:
				sub = "a/"
			}
			names = append(names, fmt.Sprintf("pasta/%s%d.txt", sub, i))
		}
		for _, name := range names {
			want = append(want, name+"="+name)
		}
		slices.Sort(want)
		write(t, dir, names...)
		write(t, dir, "pasta/.hidden", "pasta/a/.git/config")
		got := drop(t, p, filepath.Join(dir, "pasta"))
		if len(got) != 1 || len(got[0].Problems) != 0 {
			t.Fatalf("picked %v", got)
		}
		if c := contents(got[0]); !slices.Equal(c, want) {
			t.Errorf("%d files: %q", len(c), c)
		}
	})

	t.Run("folder is read once", func(t *testing.T) {
		write(t, dir, "once/a")
		got := drop(t, p, filepath.Join(dir, "once"))
		write(t, dir, "once/b")
		if c := contents(got[0]); !slices.Equal(c, []string{"once/a=once/a"}) {
			t.Errorf("files %q", c)
		}
	})

	t.Run("empty folder", func(t *testing.T) {
		if err := os.Mkdir(filepath.Join(dir, "vazia"), 0o700); err != nil {
			t.Fatal(err)
		}
		if got := drop(t, p, filepath.Join(dir, "vazia")); len(got) != 0 {
			t.Errorf("picked %v", got)
		}
	})

	t.Run("unreadable file", func(t *testing.T) {
		var names []string
		for i := range 10 {
			names = append(names, fmt.Sprintf("ten/%d", i))
		}
		write(t, dir, names...)
		if err := os.Chmod(filepath.Join(dir, "ten/3"), 0); err != nil {
			t.Fatal(err)
		}
		got := drop(t, p, filepath.Join(dir, "ten"))
		if len(got) != 1 {
			t.Fatalf("picked %v", got)
		}
		// Whether the browser already refuses the entry or only the content is
		// its choice. In the second case the sender reports the problem when it
		// reads the head.
		var readable, refused []string
		for _, f := range got[0].Files {
			if f.Text != nil {
				readable = append(readable, f.Name)
			} else {
				refused = append(refused, f.Name)
			}
		}
		refused = append(refused, got[0].Problems...)
		t.Logf("refused as entry: %q", got[0].Problems)
		if len(readable) != 9 || !slices.Equal(refused, []string{"ten/3"}) {
			t.Errorf("readable %q, refused %q", readable, refused)
		}
	})

	t.Run("unreadable folder", func(t *testing.T) {
		write(t, dir, "outer/in", "outer/locked/x")
		locked := filepath.Join(dir, "outer/locked")
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(locked, 0o700); err != nil {
				t.Error(err)
			}
		})
		got := drop(t, p, filepath.Join(dir, "outer"))
		if len(got) != 1 {
			t.Fatalf("picked %v", got)
		}
		if !slices.Equal(got[0].Problems, []string{"outer/locked"}) {
			t.Errorf("problems %q", got[0].Problems)
		}
		if c := contents(got[0]); !slices.Equal(c, []string{"outer/in=outer/in"}) {
			t.Errorf("files %q", c)
		}
	})
}
