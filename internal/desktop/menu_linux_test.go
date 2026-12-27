package desktop

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testEntry returns the entry in a temporary home folder.
func testEntry(t *testing.T, executable string) MenuEntry {
	t.Helper()
	return MenuEntry{
		DataDir:    filepath.Join(t.TempDir(), ".local", "share"),
		Executable: executable,
		Icon:       []byte("\x89PNG icon"),
	}
}

func write(t *testing.T, m MenuEntry) {
	t.Helper()
	if err := m.Write(); err != nil {
		t.Fatal(err)
	}
}

func correct(t *testing.T, m MenuEntry) {
	t.Helper()
	if err := m.Correct(); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// files returns the regular files below the data directory of m.
func files(t *testing.T, m MenuEntry) []string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(m.DataDir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, strings.TrimPrefix(path, m.DataDir+"/"))
		}
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return names
}

// validate checks the entry with the tool of the desktop, where it is installed.
func validate(t *testing.T, m MenuEntry) {
	t.Helper()
	tool, err := exec.LookPath("desktop-file-validate")
	if err != nil {
		t.Log("desktop-file-validate is not installed")
		return
	}
	if out, err := exec.Command(tool, m.entryPath()).CombinedOutput(); err != nil || len(out) != 0 {
		t.Errorf("desktop-file-validate: %v\n%s", err, out)
	}
}

const (
	entryName = "applications/br.com.lzart.drop.desktop"
	iconName  = "icons/hicolor/512x512/apps/br.com.lzart.drop.png"
)

func TestMenuEntryIsNotWrittenByItself(t *testing.T) {
	m := testEntry(t, "/opt/Drop-linux_x64")
	m.WMClass = "chrome-_text_html,Drop-Default"

	correct(t, m)

	if m.Exists() || len(files(t, m)) != 0 {
		t.Fatalf("exists %t, files %v", m.Exists(), files(t, m))
	}
}

func TestMenuEntryAdded(t *testing.T) {
	m := testEntry(t, "/home/ana/Drop-linux_x64")
	m.WMClass = "chrome-_text_html,Drop-Default"

	write(t, m)

	want := `[Desktop Entry]
Type=Application
Name=Drop
Comment=Envie arquivos e textos entre dispositivos
Exec="/home/ana/Drop-linux_x64" %F
Icon=br.com.lzart.drop
Terminal=false
Categories=Network;FileTransfer;
MimeType=application/octet-stream;
X-Drop-Entry=true
StartupWMClass=chrome-_text_html,Drop-Default
`
	if got := read(t, filepath.Join(m.DataDir, entryName)); got != want {
		t.Errorf("entry =\n%s", got)
	}
	if got := read(t, filepath.Join(m.DataDir, iconName)); got != string(m.Icon) {
		t.Errorf("icon = %q", got)
	}
	if got := files(t, m); !slices.Equal(got, []string{entryName, iconName}) || !m.Exists() {
		t.Errorf("exists %t, files %v", m.Exists(), got)
	}
	validate(t, m)
}

func TestMenuEntryWithoutWindowClass(t *testing.T) {
	m := testEntry(t, "/opt/Drop-linux_x64")

	write(t, m)

	if got := read(t, m.entryPath()); strings.Contains(got, "StartupWMClass") {
		t.Fatalf("entry =\n%s", got)
	}
}

func TestMenuEntryQuotesThePath(t *testing.T) {
	for _, test := range []struct{ name, path, want string }{
		{"spaces", "/home/ana/Meus programas/Drop", `"/home/ana/Meus programas/Drop"`},
		{"accents", "/home/ana/Área de trabalho/Drop", `"/home/ana/Área de trabalho/Drop"`},
		{"double quote", `/opt/a "b"/Drop`, `"/opt/a \\"b\\"/Drop"`},
		{"single quote", "/opt/d'Ana/Drop", `"/opt/d'Ana/Drop"`},
		{"percent", "/opt/100%F %%/Drop", `env "/opt/100%%F %%%%/Drop"`},
		{"dollar", "/opt/$HOME/Drop", `"/opt/\\$HOME/Drop"`},
		{"backslash", `/opt/a\b\n/Drop`, `"/opt/a\\\\b\\\\n/Drop"`},
		{"backtick", "/opt/`x`/Drop", "\"/opt/\\\\`x\\\\`/Drop\""},
		{"other reserved characters", "/opt/(a) & b; #1 ~*?<>|/Drop", `"/opt/(a) & b; #1 ~*?<>|/Drop"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := testEntry(t, test.path)

			write(t, m)

			want := "Exec=" + test.want + " %F"
			if got := read(t, m.entryPath()); !slices.Contains(strings.Split(got, "\n"), want) {
				t.Errorf("no %s in\n%s", want, got)
			}
			validate(t, m)
		})
	}
}

func TestMenuEntryForAPathItCannotName(t *testing.T) {
	for _, path := range []string{"", "Drop", "/opt/a=b/Drop", "/opt/a\nExec=x/Drop", "/opt/a\tb/Drop", "/opt/\xff/Drop"} {
		m := testEntry(t, path)

		if err := m.Write(); err == nil {
			t.Errorf("%q: written", path)
		}
		if got := files(t, m); len(got) != 0 {
			t.Errorf("%q: files %v", path, got)
		}
	}
}

func TestMenuEntryNeedsAnAbsoluteDataDirectory(t *testing.T) {
	m := testEntry(t, "/opt/Drop")
	m.DataDir = ""

	if err := m.Write(); err == nil {
		t.Fatal("written")
	}
}

func TestMenuEntryRemoved(t *testing.T) {
	m := testEntry(t, "/opt/Drop")
	write(t, m)

	for range 2 {
		if err := m.Remove(); err != nil {
			t.Fatal(err)
		}
	}

	if got := files(t, m); len(got) != 0 || m.Exists() {
		t.Fatalf("exists %t, files %v", m.Exists(), got)
	}
}

func TestMenuEntryOfAMovedExecutable(t *testing.T) {
	m := testEntry(t, "/home/ana/Downloads/Drop")
	write(t, m)
	m.Executable = "/home/ana/Meus programas/Drop"

	correct(t, m)

	got := read(t, m.entryPath())
	if !strings.Contains(got, "\nExec=\"/home/ana/Meus programas/Drop\" %F\n") || strings.Contains(got, "Downloads") {
		t.Fatalf("entry =\n%s", got)
	}
}

// An earlier build wrote another StartupWMClass, or another browser showed the
// window then.
func TestMenuEntryForAnotherWindow(t *testing.T) {
	const chrome, edge = "chrome-_text_html,Drop-Default", "msedge-_text_html,Drop-Default"
	for _, test := range []struct{ name, before, now string }{
		{"of an earlier build", "br.com.lzart.drop", chrome},
		{"of another browser", chrome, edge},
		{"without a class", "", chrome},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := testEntry(t, "/opt/Drop")
			m.WMClass = test.before
			write(t, m)
			m.WMClass = test.now

			correct(t, m)

			var got []string
			for line := range strings.Lines(read(t, m.entryPath())) {
				if class, ok := strings.CutPrefix(line, "StartupWMClass="); ok {
					got = append(got, strings.TrimSuffix(class, "\n"))
				}
			}
			if want := strings.Fields(test.now); !slices.Equal(got, want) {
				t.Errorf("StartupWMClass = %q, want %q", got, want)
			}
		})
	}
}

func TestMenuEntryThatIsRightIsLeftAlone(t *testing.T) {
	m := testEntry(t, `/opt/a "b" 100%/Drop`)
	m.WMClass = "chrome-_text_html,Drop-Default"
	write(t, m)
	edited := read(t, m.entryPath()) + "NoDisplay=true\n"
	if err := os.WriteFile(m.entryPath(), []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}

	correct(t, m)

	if got := read(t, m.entryPath()); got != edited {
		t.Fatalf("entry =\n%s", got)
	}
}

// A run without a window has no class of its own and leaves that of the entry,
// and with it what the user changed. It keeps the class when it has to correct
// the program.
func TestMenuEntryInARunWithoutWindow(t *testing.T) {
	m := testEntry(t, "/opt/Drop")
	m.WMClass = "chrome-_text_html,Drop-Default"
	write(t, m)
	edited := read(t, m.entryPath()) + "NoDisplay=true\n"
	if err := os.WriteFile(m.entryPath(), []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	m.WMClass = ""

	correct(t, m)

	if got := read(t, m.entryPath()); got != edited {
		t.Fatalf("entry =\n%s", got)
	}

	m.Executable = "/opt/moved/Drop"
	correct(t, m)

	got := read(t, m.entryPath())
	if !strings.Contains(got, "\nExec=\"/opt/moved/Drop\" %F\n") || !strings.Contains(got, "\nStartupWMClass=chrome-_text_html,Drop-Default\n") {
		t.Errorf("entry of the moved program =\n%s", got)
	}
}

func TestMenuEntryDeletedByTheUserStaysAway(t *testing.T) {
	m := testEntry(t, "/opt/Drop")
	m.WMClass = "chrome-_text_html,Drop-Default"
	write(t, m)
	if err := os.Remove(m.entryPath()); err != nil {
		t.Fatal(err)
	}
	m.Executable = "/srv/Drop"

	correct(t, m)

	if m.Exists() {
		t.Fatal("written again")
	}
}

func TestMenuEntryOfSomebodyElse(t *testing.T) {
	m := testEntry(t, "/opt/Drop")
	m.WMClass = "chrome-_text_html,Drop-Default"
	const foreign = "[Desktop Entry]\nType=Application\nName=Drop\nExec=/usr/bin/other\n"
	for path, content := range map[string]string{m.entryPath(): foreign, m.iconPath(): "foreign icon"} {
		if err := writeMenuFile(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
	}

	if m.Exists() {
		t.Error("taken for Drop's")
	}
	if err := m.Write(); !errors.Is(err, errForeignEntry) {
		t.Errorf("Write() = %v", err)
	}
	if err := m.Remove(); !errors.Is(err, errForeignEntry) {
		t.Errorf("Remove() = %v", err)
	}
	correct(t, m)

	if got := read(t, m.entryPath()); got != foreign {
		t.Errorf("entry =\n%s", got)
	}
	if got := read(t, m.iconPath()); got != "foreign icon" {
		t.Errorf("icon = %q", got)
	}
	if got := files(t, m); !slices.Equal(got, []string{entryName, iconName}) {
		t.Errorf("files = %v", got)
	}
}

func TestMenuEntryBesideAForeignIcon(t *testing.T) {
	m := testEntry(t, "/opt/Drop")
	if err := writeMenuFile(m.iconPath(), []byte("foreign icon")); err != nil {
		t.Fatal(err)
	}

	if err := m.Write(); !errors.Is(err, errForeignEntry) {
		t.Errorf("Write() = %v", err)
	}
	if err := m.Remove(); err != nil {
		t.Errorf("Remove() = %v", err)
	}
	correct(t, m)

	if got := read(t, m.iconPath()); got != "foreign icon" {
		t.Errorf("icon = %q", got)
	}
	if got := files(t, m); !slices.Equal(got, []string{iconName}) || m.Exists() {
		t.Errorf("exists %t, files %v", m.Exists(), got)
	}
}

// An icon of Drop without its entry, as when the user deleted the entry, is no
// reason to refuse.
func TestMenuEntryAddedAgain(t *testing.T) {
	m := testEntry(t, "/opt/Drop")
	write(t, m)
	if err := os.Remove(m.entryPath()); err != nil {
		t.Fatal(err)
	}

	write(t, m)

	if !m.Exists() {
		t.Fatal("not written")
	}
}
