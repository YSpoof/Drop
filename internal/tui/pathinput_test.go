package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// tree creates a temporary folder with these paths. A path that ends with a
// slash is a folder.
func tree(t *testing.T, paths ...string) (root string) {
	t.Helper()
	root = t.TempDir()
	for _, path := range paths {
		full := filepath.Join(root, path)
		var err error
		if strings.HasSuffix(path, "/") {
			err = os.MkdirAll(full, 0o700)
		} else {
			err = os.WriteFile(full, nil, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// field shows a path field as the screen, pastes typed into it and gives it to
// test. The harness then runs the commands that read the folders.
func field(t *testing.T, arrows bool, typed string, test func(h *harness, p *pathInput)) {
	t.Helper()
	drive(t, Start{}, nil, func(h *harness) {
		p := newPathInput("", arrows)
		h.do(func(a *app) tea.Cmd { return a.show(p) })
		h.send(tea.PasteMsg{Content: typed})
		test(h, p)
	})
}

// completes checks what Tab makes of typed.
func completes(t *testing.T, typed, want string) {
	t.Helper()
	field(t, true, typed, func(h *harness, p *pathInput) {
		h.press("tab")
		if got := p.value(); got != want {
			t.Errorf("Tab on %q = %q, want %q", typed, got, want)
		}
	})
}

func TestCompleteSingleMatch(t *testing.T) {
	root := tree(t, "Documentos/", "Downloads/", "nota.txt")
	completes(t, root+"/Doc", root+"/Documentos/")
	completes(t, root+"/no", root+"/nota.txt")
}

func TestCompleteTypedKeys(t *testing.T) {
	root := tree(t, "Documentos/a.txt/")
	field(t, true, root+"/", func(h *harness, p *pathInput) {
		h.press("D", "o", "tab", "a", "tab")
		if want := root + "/Documentos/a.txt/"; p.value() != want {
			t.Errorf("value = %q, want %q", p.value(), want)
		}
		// The cursor moves as in any text field.
		h.press("left", "backspace")
		if want := root + "/Documentos/a.tx/"; p.value() != want {
			t.Errorf("value = %q, want %q", p.value(), want)
		}
	})
}

func TestCompleteSeveralMatches(t *testing.T) {
	root := tree(t, "Documentos/", "Downloads/", "Fotos/")
	field(t, true, root+"/Do", func(h *harness, p *pathInput) {
		view := h.text()
		for _, want := range []string{"• Documentos/", "Downloads/"} {
			if !strings.Contains(view, want) {
				t.Errorf("view lacks %q:\n%s", want, view)
			}
		}
		if strings.Contains(view, "Fotos") {
			t.Errorf("view lists a folder that does not match:\n%s", view)
		}
		h.press("down")
		if view = h.text(); !strings.Contains(view, "• Downloads/") {
			t.Errorf("down did not choose the next match:\n%s", view)
		}
		h.press("tab")
		if want := root + "/Downloads/"; p.value() != want {
			t.Errorf("value = %q, want %q", p.value(), want)
		}
	})
	field(t, false, root+"/Do", func(h *harness, p *pathInput) {
		h.press("down", "tab")
		if want := root + "/Documentos/"; p.value() != want {
			t.Errorf("value = %q, want %q: the arrow keys are off", p.value(), want)
		}
	})
}

func TestCompleteListScrolls(t *testing.T) {
	root := tree(t, "a1", "a2", "a3", "a4", "a5", "a6", "a7")
	field(t, true, root+"/a", func(h *harness, p *pathInput) {
		if view := h.text(); !strings.Contains(view, "1–5 / 7") || strings.Contains(view, "a6\n") {
			t.Errorf("first matches:\n%s", view)
		}
		h.press("up")
		if view := h.text(); !strings.Contains(view, "• a7") || !strings.Contains(view, "3–7 / 7") {
			t.Errorf("last matches:\n%s", view)
		}
		for _, size := range [][2]int{{1, 1}, {30, 3}, {30, 10}, {80, 24}} {
			fits(t, p.view(size[0], size[1]), size[0], size[1])
		}
	})
}

func TestScrolledFieldHasNoGhostText(t *testing.T) {
	root := tree(t, "Documentos/")
	field(t, true, root+"/Doc", func(h *harness, p *pathInput) {
		row := ansi.Strip(p.view(20, 1))
		if !strings.HasSuffix(strings.TrimRight(row, " "), "/Doc") {
			t.Errorf("row = %q, want it to end with the typed path", row)
		}
		h.press("tab")
		if want := root + "/Documentos/"; p.value() != want {
			t.Errorf("value = %q, want %q", p.value(), want)
		}
	})
}

// fits checks that view stays within width columns and height rows.
func fits(t *testing.T, view string, width, height int) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if len(lines) > height {
		t.Errorf("view at %dx%d has %d rows:\n%s", width, height, len(lines), ansi.Strip(view))
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > width {
			t.Errorf("row at %dx%d is %d columns wide: %q", width, height, ansi.StringWidth(line), ansi.Strip(line))
		}
	}
}

func TestCompleteWrongCase(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("names ignore the case")
	}
	root := tree(t, "Documentos/")
	completes(t, root+"/doc", root+"/doc")
}

func TestCompleteMissingFolder(t *testing.T) {
	root := tree(t, "nota.txt")
	completes(t, root+"/nada/no", root+"/nada/no")
	completes(t, root+"/nota.txt/no", root+"/nota.txt/no")
}

func TestCompleteHiddenAndUnsafeNames(t *testing.T) {
	root := tree(t, ".config/", "bad\x1bname")
	field(t, true, root+"/", func(h *harness, p *pathInput) {
		h.press("tab")
		if p.value() != root+"/" {
			t.Errorf("value = %q, want no completion", p.value())
		}
		h.press(".", "tab")
		if want := root + "/.config/"; p.value() != want {
			t.Errorf("value = %q, want %q", p.value(), want)
		}
	})
}

func TestCompleteReadsAtMost1000Entries(t *testing.T) {
	root := t.TempDir()
	for i := range maxEntries + 500 {
		if err := os.WriteFile(filepath.Join(root, "f"+strconv.Itoa(i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries := readEntries(root + "/")
	if len(entries) != maxEntries || !slices.IsSorted(entries) {
		t.Errorf("%d entries, want %d in order", len(entries), maxEntries)
	}
}

// setHome makes a temporary folder with these paths the home folder.
func setHome(t *testing.T, paths ...string) string {
	t.Helper()
	home := tree(t, paths...)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestCompleteHome(t *testing.T) {
	home := setHome(t, "Documentos/")
	completes(t, "~", "~/")
	completes(t, "~/Doc", "~/Documentos/")
	for typed, want := range map[string]string{
		"~":            home,
		"~/Documentos": filepath.Join(home, "Documentos"),
	} {
		if path, folder, err := resolvePath(typed); err != nil || !folder || path != want {
			t.Errorf("resolvePath(%q) = %q, %v, %v, want the folder %q", typed, path, folder, err, want)
		}
	}
	if _, _, err := resolvePath("~Documentos"); err == nil {
		t.Error("~name was taken as the home folder")
	}
}

func TestQuotedPath(t *testing.T) {
	root := tree(t, "Meus arquivos/", "nota.txt")
	want := filepath.Join(root, "Meus arquivos")
	for _, quoted := range []string{"'" + want + "'", `"` + want + `" `, "'" + want + "' \n"} {
		field(t, true, quoted, func(_ *harness, p *pathInput) {
			if p.value() != want {
				t.Errorf("pasted %q = %q, want %q", quoted, p.value(), want)
			}
		})
		if path, folder, err := resolvePath(quoted); strings.TrimSpace(quoted) == quoted && (err != nil || !folder || path != want) {
			t.Errorf("resolvePath(%q) = %q, %v, %v", quoted, path, folder, err)
		}
	}
}

func TestResolvePath(t *testing.T) {
	root := tree(t, "nota.txt")
	t.Chdir(root)
	path, folder, err := resolvePath("nota.txt")
	if err != nil || folder || path != filepath.Join(root, "nota.txt") {
		t.Errorf("resolvePath of a relative file = %q, %v, %v", path, folder, err)
	}
	for _, typed := range []string{"", `""`, "nada"} {
		if _, _, err := resolvePath(typed); err == nil {
			t.Errorf("resolvePath(%q) did not fail", typed)
		}
	}
}
