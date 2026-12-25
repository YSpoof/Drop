package window

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHangingBrowserIsReplaced(t *testing.T) {
	t.Parallel()
	options := testOptions(t)
	begin := time.Now()
	r, err := startFirst(t.Context(), []Browser{{Chrome, standIn(t, "hang")}, {Edge, standIn(t, "current")}}, options)
	if err != nil {
		t.Fatal(err)
	}
	defer r.kill()
	if took := time.Since(begin); took < 10*time.Second || took > 10*time.Second+killLimit+slack {
		t.Errorf("the next browser was there after %v, want 10 seconds", took)
	}
	if r.browser.Kind != Edge {
		t.Errorf("started %v", r.browser)
	}
	if groupRuns(storedPid(t, filepath.Join(options.DataDir, "browser", "chrome"))) {
		t.Error("the browser that hangs still runs")
	}
}

func TestUnusableBrowsersAreSkippedAtOnce(t *testing.T) {
	options := testOptions(t)
	browsers := []Browser{
		{Chrome, filepath.Join(t.TempDir(), "missing")},
		{Chrome, standIn(t, "exit")},
		{Chromium, standIn(t, "old")},
		{Edge, standIn(t, "current")},
	}
	begin := time.Now()
	r, err := startFirst(t.Context(), browsers, options)
	if err != nil {
		t.Fatal(err)
	}
	defer r.kill()
	if took := time.Since(begin); took > 8*time.Second {
		t.Errorf("the start took %v", took)
	}
	if r.browser != browsers[3] {
		t.Errorf("started %v", r.browser)
	}
	if groupRuns(storedPid(t, filepath.Join(options.DataDir, "browser", "chromium"))) {
		t.Error("the old browser still runs")
	}
	// Each kind has a profile of its own.
	for _, kind := range []string{"chrome", "chromium", "edge"} {
		info, err := os.Stat(filepath.Join(options.DataDir, "browser", kind))
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("profile of %s: %v, %v", kind, info, err)
		}
	}
}

func TestNoUsableBrowser(t *testing.T) {
	options := testOptions(t)
	if _, err := startFirst(t.Context(), nil, options); !errors.Is(err, ErrNoBrowser) {
		t.Errorf("without a browser: %v", err)
	}
	browsers := []Browser{{Chrome, standIn(t, "exit")}, {Chromium, standIn(t, "old")}, {Edge, standIn(t, "foreign")}}
	_, err := startFirst(t.Context(), browsers, options)
	if !errors.Is(err, ErrNoBrowser) {
		t.Fatalf("error %v", err)
	}
	for _, reason := range []string{"version 110 is older than 119", `unknown version "Unknown"`, browsers[0].Path} {
		if !strings.Contains(err.Error(), reason) {
			t.Errorf("the error does not say %q: %v", reason, err)
		}
	}
}

func TestCancelledStart(t *testing.T) {
	options := testOptions(t)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	_, err := startFirst(ctx, []Browser{{Chrome, standIn(t, "hang")}, {Edge, standIn(t, "current")}}, options)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrNoBrowser) {
		t.Errorf("error %v", err)
	}
	if _, err := os.Stat(filepath.Join(options.DataDir, "browser", "edge")); err == nil {
		t.Error("the next browser was tried")
	}
}

func TestLooseProfileIsClosedToOthers(t *testing.T) {
	data := t.TempDir()
	if err := os.MkdirAll(filepath.Join(data, "browser", "chrome"), 0o755); err != nil {
		t.Fatal(err)
	}
	profile, err := makeProfile(data, Chrome)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(profile); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("profile: %v, %v", info, err)
	}
}

func TestArguments(t *testing.T) {
	options := testOptions(t)
	r, err := start(t.Context(), Browser{Chrome, standIn(t, "current")}, options)
	if err != nil {
		t.Fatal(err)
	}
	defer r.kill()
	profile := filepath.Join(options.DataDir, "browser", "chrome")
	want := []string{
		"--app=data:text/html,Drop",
		"--user-data-dir=" + profile,
		"--remote-debugging-pipe",
		"--no-first-run",
		"--no-default-browser-check",
		"--hide-crash-restore-bubble",
		"--class=br.com.lzart.drop",
		"--window-size=1024,768",
	}
	// Every user of the computer sees these. The list is complete, so it holds
	// neither an address nor a secret.
	if got := procFile(t, r.process.pid, "cmdline")[1:]; !slices.Equal(got, want) {
		t.Errorf("arguments\n%q, want\n%q", got, want)
	}

	// A profile with settings keeps its own window size.
	if err := os.MkdirAll(filepath.Join(profile, "Default"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(profile, "Default", "Preferences"))
	if got := arguments(profile); !slices.Equal(got, want[:len(want)-1]) {
		t.Errorf("arguments of a used profile\n%q", got)
	}
}

func TestClosingInOrder(t *testing.T) {
	t.Run("browser that ends by itself", func(t *testing.T) {
		r, err := start(t.Context(), Browser{Chrome, standIn(t, "current")}, testOptions(t))
		if err != nil {
			t.Fatal(err)
		}
		r.close(t.Context())
		receive(t, r.process.exited)
		if !r.process.state.Success() {
			t.Errorf("the browser was not left to end by itself: %v", r.process.state)
		}
		r.close(t.Context())
	})
	t.Run("browser that does not end", func(t *testing.T) {
		r, err := start(t.Context(), Browser{Chrome, standIn(t, "stubborn")}, testOptions(t))
		if err != nil {
			t.Fatal(err)
		}
		begin := time.Now()
		r.close(t.Context())
		if took := time.Since(begin); took < closeLimit || took > closeLimit+killLimit+slack {
			t.Errorf("the end took %v", took)
		}
		if groupRuns(r.process.pid) {
			t.Error("the browser still runs")
		}
	})
}
