package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"drop/internal/build"
	"drop/internal/config"
	"drop/internal/text"
)

// terminal is a standard stream that the fake terminal check accepts.
type terminal struct{ bytes.Buffer }

// harness calls run with fakes for this computer and for both modes.
type harness struct {
	deps          deps
	env           map[string]string
	stdin         io.Reader
	stdout        *terminal
	stderr        bytes.Buffer
	pipedStdout   bool
	configDir     string
	home          string
	started       []launch
	startedModes  []string
	modeErr       error
	duringStarted func(launch)
}

func newHarness(t *testing.T) *harness {
	h := &harness{
		env:       map[string]string{},
		stdin:     &terminal{},
		stdout:    &terminal{},
		configDir: t.TempDir(),
		home:      t.TempDir(),
	}
	start := func(name string) mode {
		return func(_ context.Context, l launch) error {
			h.startedModes = append(h.startedModes, name)
			h.started = append(h.started, l)
			if h.duringStarted != nil {
				h.duringStarted(l)
			}
			return h.modeErr
		}
	}
	h.deps = deps{
		isTerminal: func(stream any) bool {
			_, ok := stream.(*terminal)
			return ok
		},
		stat: stat,
		config: config.Options{
			Dir:       h.configDir,
			Home:      h.home,
			Getenv:    func(name string) string { return h.env[name] },
			Hostname:  func() (string, error) { return "host", nil },
			AfterFunc: func(time.Duration, func()) {},
		},
		interactive: start("interactive"),
		quick:       start("quick"),
	}
	return h
}

func (h *harness) run(args ...string) int {
	var stdout io.Writer = h.stdout
	if h.pipedStdout {
		stdout = &h.stdout.Buffer
	}
	return run(context.Background(), args, h.stdin, stdout, &h.stderr, h.deps)
}

func (h *harness) check(t *testing.T, code, wantCode int, wantStdout, wantStderr string) {
	t.Helper()
	if code != wantCode {
		t.Errorf("exit code = %d, want %d", code, wantCode)
	}
	if got := h.stdout.String(); got != wantStdout {
		t.Errorf("stdout = %q, want %q", got, wantStdout)
	}
	if got := h.stderr.String(); got != wantStderr {
		t.Errorf("stderr = %q, want %q", got, wantStderr)
	}
}

// checkUntouched fails when the run wrote a configuration file or started a
// mode.
func (h *harness) checkUntouched(t *testing.T) {
	t.Helper()
	entries, err := os.ReadDir(h.configDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("configuration directory holds %v, want nothing", entries)
	}
	if len(h.startedModes) != 0 {
		t.Errorf("started %v, want no mode", h.startedModes)
	}
}

func erro(message string) string { return "erro: " + message + "\n" }

func TestRunHelpAndVersion(t *testing.T) {
	defer func(version string) { build.Version = version }(build.Version)
	build.Version = "3372a14"

	tests := []struct {
		name, flag, stdout string
	}{
		{"scenario Help", "--help", text.Usage + "\n"},
		{"scenario Version", "--version", "Drop 3372a14 (versão do cliente 1)\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			// Neither a terminal nor a valid server address is needed.
			h.stdin, h.pipedStdout = strings.NewReader(""), true
			h.env["DROP_WS_URL"] = "drop.example"
			h.check(t, h.run(tt.flag), 0, tt.stdout, "")
			h.checkUntouched(t)
		})
	}
}

func TestRunArgumentErrors(t *testing.T) {
	usage := text.Usage + "\n"
	tests := []struct {
		name   string
		args   []string
		stderr string
	}{
		{"scenario Single-dash flag", line("-host"), erro("argumento inválido: -host") + usage},
		{"repeated flag", line("--host --host"), erro("opção repetida: --host") + usage},
		{"missing value", line("--code"), erro("falta o valor de --code") + usage},
		{"host and code", line("--host --code 4821"), erro(text.ErrHostAndCode) + usage},
		{"scenario Quick mode without a role", line("--quick a.txt"), erro(text.ErrQuickNeedRole) + usage},
		{"invalid code", line("--code 12"), erro(text.ErrInvalidCode)},
		{"scenario Missing path", line("--quick --host ./missing.txt"), erro("o caminho não existe: ./missing.txt")},
		{"unsupported path", line("pipe"), erro("o caminho não é um arquivo nem uma pasta: pipe")},
		{"foreign text", []string{"-a\x1b[2J\u202eb"}, erro("argumento inválido: -a[2Jb") + usage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.check(t, h.run(tt.args...), 1, "", tt.stderr)
			h.checkUntouched(t)
		})
	}
}

func TestRunUnreadablePath(t *testing.T) {
	tests := []struct {
		name, detail string
		cause        error
	}{
		{"permission", "permissão negada", fs.ErrPermission},
		{"other cause", "input/output error", errors.New("input/output error")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.deps.stat = func(name string) (fs.FileInfo, error) {
				return nil, &fs.PathError{Op: "stat", Path: name, Err: tt.cause}
			}
			h.check(t, h.run("a.txt"), 1, "", erro("não foi possível acessar a.txt: "+tt.detail))
			h.checkUntouched(t)
		})
	}
}

func TestRunServerAddress(t *testing.T) {
	t.Run("scenario Variable set", func(t *testing.T) {
		h := newHarness(t)
		h.env["DROP_WS_URL"] = "ws://127.0.0.1:4321/ws"
		h.check(t, h.run(), 0, "", "")
		if got := h.started[0].server.URL; got != "ws://127.0.0.1:4321/ws" {
			t.Errorf("server = %q", got)
		}
	})
	t.Run("scenario Invalid address", func(t *testing.T) {
		h := newHarness(t)
		h.env["DROP_WS_URL"] = "drop.example"
		h.check(t, h.run(), 1, "",
			erro("endereço inválido em DROP_WS_URL: drop.example (use ws:// ou wss://)"))
		h.checkUntouched(t)
	})
}

func TestRunModeSelection(t *testing.T) {
	tests := []struct {
		name string
		args []string
		mode string
	}{
		{"menu", nil, "interactive"},
		{"scenario Host flag without quick", line("--host"), "interactive"},
		{"code and paths", line("--code 4821 a.txt photos"), "interactive"},
		{"paths only", line("a.txt b.txt"), "interactive"},
		{"quick host", line("--quick --host a.txt"), "quick"},
		{"quick guest", line("--quick --code 4821"), "quick"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.check(t, h.run(tt.args...), 0, "", "")
			if !slices.Equal(h.startedModes, []string{tt.mode}) {
				t.Fatalf("started %v, want %s", h.startedModes, tt.mode)
			}
			want, err := parseArgs(tt.args, stat)
			if err != nil {
				t.Fatal(err)
			}
			l := h.started[0]
			if l.options.host != want.host || l.options.code != want.code ||
				!slices.Equal(l.options.files, want.files) || !slices.Equal(l.options.folders, want.folders) {
				t.Errorf("options = %+v, want %+v", l.options, want)
			}
			if l.server.URL != config.DefaultServerURL {
				t.Errorf("server = %q", l.server.URL)
			}
			if l.store == nil || l.store.Config().DeviceID == "" {
				t.Error("no configuration")
			}
			if l.stdin != h.stdin || l.stdout != h.stdout || l.stderr != &h.stderr {
				t.Error("standard streams are not passed on")
			}
		})
	}
}

func TestRunWithoutTerminal(t *testing.T) {
	want := erro(text.ErrNotATerminal)
	if !strings.Contains(want, "--quick") {
		t.Fatalf("%q does not mention --quick", want)
	}
	tests := []struct {
		name  string
		setup func(*harness)
	}{
		{"scenario Output is a pipe", func(h *harness) { h.pipedStdout = true }},
		{"input is not a terminal", func(h *harness) { h.stdin = strings.NewReader("") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			tt.setup(h)
			h.check(t, h.run("--host"), 1, "", want)
			h.checkUntouched(t)

			h = newHarness(t)
			tt.setup(h)
			h.check(t, h.run("--quick", "--host"), 0, "", "")
			if !slices.Equal(h.startedModes, []string{"quick"}) {
				t.Errorf("started %v, want quick", h.startedModes)
			}
		})
	}
}

func TestRunModeError(t *testing.T) {
	for _, args := range [][]string{nil, line("--quick --host")} {
		h := newHarness(t)
		h.modeErr = errors.New(text.SessionEnded("noCode"))
		h.check(t, h.run(args...), 1, "", erro(text.SessionEnded("noCode")))
	}
}

func TestRunSavesTotals(t *testing.T) {
	h := newHarness(t)
	h.duringStarted = func(l launch) { l.store.AddUpload(5) }
	h.check(t, h.run("--quick", "--host"), 0, "", "")
	if got := config.Open(h.deps.config).Config().TransferStats.UploadBytes; got != 5 {
		t.Errorf("saved upload bytes = %d, want 5", got)
	}
}

func TestRunDownloadDir(t *testing.T) {
	t.Run("out of this run", func(t *testing.T) {
		h := newHarness(t)
		out := filepath.Join(t.TempDir(), "new")
		h.check(t, h.run("--quick", "--code", "4821", "--out", out), 0, "", "")
		if got := h.started[0].downloadDir; got != out {
			t.Errorf("download folder = %q, want %q", got, out)
		}
		if info, err := os.Stat(out); err != nil || !info.IsDir() {
			t.Errorf("download folder was not created: %v", err)
		}
		if got := h.started[0].store.Config().DownloadDir; got != "" {
			t.Errorf("saved download folder = %q, want none", got)
		}
	})
	t.Run("default", func(t *testing.T) {
		h := newHarness(t)
		h.env["XDG_DOWNLOAD_DIR"] = filepath.Join(h.home, "baixados")
		h.check(t, h.run("--quick", "--host"), 0, "", "")
		want, err := h.started[0].store.DownloadDir("")
		if err != nil {
			t.Fatal(err)
		}
		if got := h.started[0].downloadDir; got != want {
			t.Errorf("download folder = %q, want %q", got, want)
		}
	})
	t.Run("scenario Folder not writable", func(t *testing.T) {
		h := newHarness(t)
		// A folder below a file cannot be created, also by root.
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(file, "x")
		if code := h.run("--quick", "--host", "--out", out); code != 1 {
			t.Errorf("exit code = %d, want 1", code)
		}
		want := "erro: não foi possível usar a pasta de downloads " + out + ": "
		if got := h.stderr.String(); !strings.HasPrefix(got, want) {
			t.Errorf("stderr = %q, want the prefix %q", got, want)
		}
		if len(h.startedModes) != 0 {
			t.Errorf("started %v, want no mode", h.startedModes)
		}
	})
	t.Run("interactive mode resolves it per session", func(t *testing.T) {
		h := newHarness(t)
		out := filepath.Join(t.TempDir(), "new")
		h.check(t, h.run("--out", out), 0, "", "")
		l := h.started[0]
		if l.downloadDir != "" || l.options.out != out {
			t.Errorf("download folder = %q, out = %q", l.downloadDir, l.options.out)
		}
		if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("download folder exists before a session: %v", err)
		}
	})
}

func TestIsTerminal(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	for _, stream := range []any{&bytes.Buffer{}, null} {
		if isTerminal(stream) {
			t.Errorf("isTerminal(%T) = true", stream)
		}
	}
}
