package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"drop/internal/build"
)

// appVariable makes the test binary start itself as the app.
const appVariable = "DROP_TEST_RUN_APP"

func TestMain(m *testing.M) {
	if os.Getenv(appVariable) != "" {
		main()
	}
	os.Exit(m.Run())
}

func app(data string, args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), appVariable+"=1", "XDG_DATA_HOME="+data, "HOME="+data)
	return cmd
}

func TestVersionProcess(t *testing.T) {
	data := t.TempDir()
	out, err := app(data, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	if line := string(out); !strings.Contains(line, build.Version) || strings.Count(line, "\n") != 1 {
		t.Errorf("stdout = %q", line)
	}
	if entries, err := os.ReadDir(data); err != nil || len(entries) != 0 {
		t.Errorf("files written: %v, %v", entries, err)
	}
}
