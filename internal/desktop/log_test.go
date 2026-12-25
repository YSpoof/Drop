package desktop

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const runtimeHasModes = runtime.GOOS != "windows"

func writeRecord(t *testing.T, w io.Writer, record string) {
	t.Helper()
	if _, err := io.WriteString(w, record); err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Errorf("%s = %q, %v, want %q", filepath.Base(path), got, err, want)
	}
}

func TestLogFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logName)
	if err := os.WriteFile(path, []byte("before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := newLogFile(dir)
	writeRecord(t, l, "held\n")
	wantFile(t, path, "before\n") // nothing is written before open
	if err := l.open(true); err != nil {
		t.Fatal(err)
	}
	writeRecord(t, l, "written\n")
	if err := l.open(true); err != nil { // moves nothing a second time
		t.Fatal(err)
	}
	if err := l.close(); err != nil {
		t.Fatal(err)
	}
	writeRecord(t, l, "dropped\n")
	wantFile(t, path, "held\nwritten\n")
	wantFile(t, path+oldLogSuffix, "before\n")
}

func TestLogFileClosedBeforeOpenIsAppended(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logName)
	for _, record := range []string{"one\n", "two\n"} {
		l := newLogFile(dir)
		writeRecord(t, l, record)
		if err := l.close(); err != nil {
			t.Fatal(err)
		}
	}
	wantFile(t, path, "one\ntwo\n")
}

func TestLogFileThatCannotBeOpened(t *testing.T) {
	l := newLogFile(filepath.Join(t.TempDir(), "missing"))
	writeRecord(t, l, "held\n")
	if err := l.open(true); err == nil {
		t.Error("open succeeded")
	}
	writeRecord(t, l, "dropped\n")
	if err := l.close(); err != nil {
		t.Error(err)
	}
}

func TestIsTerminal(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if isTerminal(file) || isTerminal(io.Discard) {
		t.Error("a file or a writer counts as a terminal")
	}
}
