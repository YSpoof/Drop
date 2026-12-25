package downloads

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestBuildClientsScript builds the programs with the script and looks at them.
// It never runs one.
func TestBuildClientsScript(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not on the PATH")
	}
	const sha = "sha-of-the-script-test"
	dir := t.TempDir()
	script := exec.CommandContext(t.Context(), "sh", "../../scripts/build-clients.sh", dir)
	script.Env = append(os.Environ(), "BUILD_SHA="+sha)
	out, err := script.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("%v\n%s", err, exit.Stderr)
		}
		t.Fatal(err)
	}

	elf, pe := []byte("\x7fELF"), []byte("MZ")
	want := []string{LinuxCLI, WindowsCLI}
	magic := [][]byte{elf, pe}
	if _, err := os.Stat("../../cmd/desktop"); err == nil {
		want = append(want, LinuxApp, WindowsApp)
		magic = append(magic, elf, pe)
	}
	if got := strings.Fields(string(out)); !slices.Equal(got, want) {
		t.Errorf("output %q, want one line for each of %q", got, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(want) {
		t.Errorf("%d files, want %d", len(entries), len(want))
	}
	for i, name := range want {
		content, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Error(err)
			continue
		}
		if !bytes.HasPrefix(content, magic[i]) {
			t.Errorf("%s begins with %q, want %q", name, content[:min(len(content), 4)], magic[i])
		}
		if !bytes.Contains(content, []byte(sha)) {
			t.Errorf("%s does not hold the build identifier", name)
		}
	}
}
