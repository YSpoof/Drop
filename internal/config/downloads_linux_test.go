package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// downloadStore returns a store with the given environment, and user-dirs.dirs
// in ~/.config when userDirs is not empty.
func downloadStore(t *testing.T, env map[string]string, userDirs string) (*Store, string) {
	t.Helper()
	o := testOptions(t)
	o.Getenv = func(name string) string { return env[name] }
	if userDirs != "" {
		writeFile(t, filepath.Join(o.Home, ".config", "user-dirs.dirs"), userDirs)
	}
	return Open(o), o.Home
}

func TestDefaultDownloadFolder(t *testing.T) {
	const portuguese = `XDG_DOWNLOAD_DIR="$HOME/Transferências"`
	for _, test := range []struct {
		name     string
		variable string
		userDirs string
		want     string // a leading ~ is the home folder
	}{
		{"Linux in Portuguese", "", "# comment\nXDG_DESKTOP_DIR=\"$HOME/Área\"\n" + portuguese + "\n", "~/Transferências"},
		{"without desktop folders", "", "", "~/Downloads"},
		{"environment first", "/data/in", portuguese, "/data/in"},
		{"absolute path", "", `XDG_DOWNLOAD_DIR="/mnt/disk/in"`, "/mnt/disk/in"},
		{"indented, with a space and escapes", "", "  XDG_DOWNLOAD_DIR=\"$HOME/My \\\"in\\\" \\$x\"\r\n", `~/My "in" $x`},
		{"last assignment wins", "", "XDG_DOWNLOAD_DIR=\"/a\"\nXDG_DOWNLOAD_DIR=\"/b\"\n", "/b"},
		{"commented out", "", `#XDG_DOWNLOAD_DIR="/a"`, "~/Downloads"},
		{"switched off", "", `XDG_DOWNLOAD_DIR="$HOME/"`, "~/Downloads"},
		{"switched off without slash", "", `XDG_DOWNLOAD_DIR="$HOME"`, "~/Downloads"},
		{"relative value", "", `XDG_DOWNLOAD_DIR="in"`, "~/Downloads"},
		{"other variable after HOME", "", `XDG_DOWNLOAD_DIR="$HOMEDIR/in"`, "~/Downloads"},
		{"not quoted", "", `XDG_DOWNLOAD_DIR=/a`, "~/Downloads"},
		{"quote not closed", "", `XDG_DOWNLOAD_DIR="/a`, "~/Downloads"},
		{"relative environment", "in", portuguese, "~/Transferências"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, home := downloadStore(t, map[string]string{downloadVariable: test.variable}, test.userDirs)
			want := test.want
			if rest, ok := strings.CutPrefix(want, "~"); ok {
				want = home + rest
			}

			if got, err := s.DownloadDir(""); got != want || err != nil {
				t.Fatalf("DownloadDir() = %q, %v, want %q", got, err, want)
			}
			if got := s.Config().DownloadDir; got != "" {
				t.Fatalf("downloadDir = %q", got)
			}
		})
	}
}

func TestDownloadVariableThatIsTheHomeFolderIsSkipped(t *testing.T) {
	env := map[string]string{}
	s, home := downloadStore(t, env, `XDG_DOWNLOAD_DIR="/a"`)
	env[downloadVariable] = home + "/"

	if got, err := s.DownloadDir(""); got != "/a" || err != nil {
		t.Fatalf("DownloadDir() = %q, %v", got, err)
	}
}

func TestUserDirsInXDGConfigHome(t *testing.T) {
	base := t.TempDir()
	writeFile(t, filepath.Join(base, "user-dirs.dirs"), `XDG_DOWNLOAD_DIR="/a"`)
	s, _ := downloadStore(t, map[string]string{"XDG_CONFIG_HOME": base}, `XDG_DOWNLOAD_DIR="/b"`)

	if got, err := s.DownloadDir(""); got != "/a" || err != nil {
		t.Fatalf("DownloadDir() = %q, %v", got, err)
	}
}

func TestMissingDownloadsFolderIsCreated(t *testing.T) {
	s, home := downloadStore(t, nil, "")
	dir, err := s.DownloadDir("")
	if err != nil {
		t.Fatal(err)
	}

	if err := PrepareDownloadDir(dir); err != nil {
		t.Fatal(err)
	}

	if info, err := os.Stat(filepath.Join(home, "Downloads")); err != nil || !info.IsDir() {
		t.Fatalf("stat = %v, %v", info, err)
	}
}

func TestNoHomeFolder(t *testing.T) {
	t.Setenv("HOME", "")
	o := testOptions(t)
	o.Home = ""

	if got, err := Open(o).DownloadDir(""); err == nil {
		t.Fatalf("DownloadDir() = %q", got)
	}
}

func TestDownloadFolderNotWritable(t *testing.T) {
	skipAsRoot(t)
	parent := t.TempDir()
	chmod(t, parent, 0o500)

	for _, dir := range []string{parent, filepath.Join(parent, "x")} {
		if err := PrepareDownloadDir(dir); err == nil || !strings.Contains(err.Error(), dir) {
			t.Errorf("PrepareDownloadDir(%q) = %v", dir, err)
		}
	}
}
