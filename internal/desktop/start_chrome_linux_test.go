package desktop

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"drop/internal/desktop/window"
	"drop/internal/text"
)

// withWindow makes the app use the real browser, without a display. It also gets
// a port, over which windowPage acts as the user. It skips the test unless
// DROP_DESKTOP_TESTS=1 is set.
func (wa *wholeApp) withWindow() {
	wa.Helper()
	if os.Getenv("DROP_DESKTOP_TESTS") != "1" {
		wa.Skip("DROP_DESKTOP_TESTS=1 is not set")
	}
	installed := window.Find()
	if len(installed) == 0 {
		wa.Fatal("no Chrome, Chromium or Edge is installed")
	}
	home := shortDir(wa.T)
	for _, name := range []string{"HOME", "TMPDIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		wa.Setenv(name, home)
	}
	headless := filepath.Join(home, "browser")
	script := "#!/bin/sh\nexec '" + installed[0].Path + `' --headless --remote-debugging-port=0 "$@"` + "\n"
	if err := os.WriteFile(headless, []byte(script), 0o700); err != nil {
		wa.Fatal(err)
	}
	wa.options.browsers = func() []window.Browser { return []window.Browser{{Kind: installed[0].Kind, Path: headless}} }
}

// A page that the server refuses ends the app with a message, and the window is
// closed before that.
func TestPageThatDoesNotLoad(t *testing.T) {
	wa := newWholeApp(t, nil)
	wa.withWindow()
	steps := defaultSteps(wa.options.withDefaults())
	steps.listen = then(listen, func(_ context.Context, a *app) error {
		a.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "refused", http.StatusForbidden)
		})
		return nil
	})
	// Without a browser that starts, the app would wait for a tab on the test's
	// clock, which never moves.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	if code := run(ctx, wa.options.withDefaults(), steps); code != 1 {
		t.Errorf("code = %d", code)
	}
	if got := wa.stderr.String(); !strings.HasPrefix(got, text.ErrDesktopStart("")) || !strings.Contains(got, "403") {
		t.Errorf("stderr = %q", got)
	}
	if n := wa.stored().Desktop.VisitCount; n != 0 || len(wa.opened) != 0 {
		t.Errorf("%d starts counted, %d tabs opened", n, len(wa.opened))
	}
	wa.isFree()
}
