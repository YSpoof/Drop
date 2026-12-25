package clipboard

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Bodies of fake tools, each of which records its arguments. PATH holds only the
// fakes, so they name other programs by their full path.
const (
	record = `echo "$@" >"$0.args"; `
	works  = record + `exec /bin/cat >"$0.stdin"`
	fails  = record + `exit 1`
	hangs  = record + `exec /bin/sleep 30`
)

// The arguments each tool must get.
const (
	wlCopyArgs = "--type text/plain"
	xclipArgs  = "-selection clipboard"
	xselArgs   = "--clipboard --input"
)

// fakeTools makes a PATH that holds exactly the given shell scripts and returns
// its directory.
func fakeTools(t *testing.T, scripts map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return dir
}

func shortLimit(t *testing.T) {
	old := limit
	limit = 500 * time.Millisecond
	t.Cleanup(func() { limit = old })
}

// wantArgs checks which tools ran and the arguments each of them got.
func wantArgs(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.args"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, file := range files {
		args, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		got[strings.TrimSuffix(filepath.Base(file), ".args")] = strings.TrimSuffix(string(args), "\n")
	}
	if !maps.Equal(got, want) {
		t.Errorf("tools and arguments = %q, want %q", got, want)
	}
}

// wantText checks that only the named tool received the text, unchanged.
func wantText(t *testing.T, dir, name, text string) {
	t.Helper()
	read, err := filepath.Glob(filepath.Join(dir, "*.stdin"))
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != 1 || filepath.Base(read[0]) != name+".stdin" {
		t.Fatalf("tools that received the text = %v, want only %s", read, name)
	}
	got, err := os.ReadFile(read[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != text {
		t.Errorf("text = %q, want %q", got, text)
	}
}

// The text is not ASCII to cover the scenario "Accented text" on Linux.
const text = "Olá, João 🎁\nsegunda linha"

func TestCopyUsesFirstToolThatWorks(t *testing.T) {
	tests := []struct {
		name  string
		tools map[string]string
		used  string
		ran   map[string]string
	}{
		{
			"first works",
			map[string]string{"wl-copy": works, "xclip": works, "xsel": works},
			"wl-copy",
			map[string]string{"wl-copy": wlCopyArgs},
		},
		{
			"first fails",
			map[string]string{"wl-copy": fails, "xclip": works, "xsel": works},
			"xclip",
			map[string]string{"wl-copy": wlCopyArgs, "xclip": xclipArgs},
		},
		{
			"first missing",
			map[string]string{"xclip": works},
			"xclip",
			map[string]string{"xclip": xclipArgs},
		},
		{
			"only the last works",
			map[string]string{"wl-copy": fails, "xclip": fails, "xsel": works},
			"xsel",
			map[string]string{"wl-copy": wlCopyArgs, "xclip": xclipArgs, "xsel": xselArgs},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := fakeTools(t, tt.tools)
			if err := Copy(t.Context(), text); err != nil {
				t.Fatal(err)
			}
			wantArgs(t, dir, tt.ran)
			wantText(t, dir, tt.used, text)
		})
	}
}

// Covers the scenario "No tool installed".
func TestCopyWithoutTools(t *testing.T) {
	fakeTools(t, nil)
	if err := Copy(t.Context(), text); !errors.Is(err, ErrNoTool) {
		t.Fatalf("Copy = %v, want ErrNoTool", err)
	}
}

func TestCopyReportsFailedTools(t *testing.T) {
	dir := fakeTools(t, map[string]string{"wl-copy": fails, "xsel": fails})
	err := Copy(t.Context(), text)
	if err == nil || errors.Is(err, ErrNoTool) {
		t.Fatalf("Copy = %v, want the failures of the tools", err)
	}
	for _, name := range []string{"wl-copy", "xsel"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not name %s", err, name)
		}
	}
	wantArgs(t, dir, map[string]string{"wl-copy": wlCopyArgs, "xsel": xselArgs})
}

func TestCopyAbandonsHangingTool(t *testing.T) {
	shortLimit(t)
	dir := fakeTools(t, map[string]string{"wl-copy": hangs, "xclip": works})
	start := time.Now()
	if err := Copy(t.Context(), text); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("Copy took %v", took)
	}
	wantArgs(t, dir, map[string]string{"wl-copy": wlCopyArgs, "xclip": xclipArgs})
	wantText(t, dir, "xclip", text)
}

func TestCopyHangingToolFails(t *testing.T) {
	shortLimit(t)
	dir := fakeTools(t, map[string]string{"wl-copy": hangs})
	if err := Copy(t.Context(), text); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Copy = %v, want context.DeadlineExceeded", err)
	}
	wantArgs(t, dir, map[string]string{"wl-copy": wlCopyArgs})
}

// A tool that owns the selection leaves a process behind, which must neither
// delay Copy nor be stopped by it.
func TestCopyLeavesToolRunning(t *testing.T) {
	dir := fakeTools(t, map[string]string{
		"wl-copy": record + `/bin/cat >"$0.stdin"; { /bin/sleep 1; : >"$0.alive"; } &`,
	})
	alive := filepath.Join(dir, "wl-copy.alive")
	if err := Copy(t.Context(), text); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(alive); err == nil {
		t.Fatal("Copy waited for the process the tool left behind")
	}
	wantArgs(t, dir, map[string]string{"wl-copy": wlCopyArgs})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(alive); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the process the tool left behind was stopped")
		}
	}
}

func TestCopyCanceled(t *testing.T) {
	dir := fakeTools(t, map[string]string{"wl-copy": works})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Copy(ctx, text); !errors.Is(err, context.Canceled) {
		t.Fatalf("Copy = %v, want context.Canceled", err)
	}
	wantArgs(t, dir, nil)
}
