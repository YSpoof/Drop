package dialog

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// awkward are names that a wrong decoding of an address changes.
var awkward = []string{
	"/home/ana/a+b %20 ç.txt",
	"/home/ana/n# 1?.jpg",
	"/home/ana/Área de trabalho/100%.pdf",
	"/home/ana/\xff latin1",
}

func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func deadline(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func wantPaths(t *testing.T, got []string, err error, want ...string) {
	t.Helper()
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func TestPortalFiles(t *testing.T) {
	uris := make([]string, len(awkward))
	for i, path := range awkward {
		uris[i] = fileURI(path)
	}
	// A portal may leave "+" and write the host.
	uris = append(uris, "file://localhost/tmp/a+b%20c.txt")
	f := &fakePortal{uris: uris}
	system := startPortal(t, f)

	paths, err := Files(deadline(t), system, "Escolher arquivos", "/home/ana")
	wantPaths(t, paths, err, append(slices.Clone(awkward), "/tmp/a+b c.txt")...)

	call := <-f.opened
	if call.parent != "" || call.title != "Escolher arquivos" {
		t.Fatalf("parent %q, title %q", call.parent, call.title)
	}
	if call.options["multiple"].Value() != true || call.options["modal"].Value() != true {
		t.Fatalf("options %v", call.options)
	}
	if _, set := call.options["directory"]; set {
		t.Fatalf("options %v", call.options)
	}
	if folder, _ := call.options["current_folder"].Value().([]byte); string(folder) != "/home/ana\x00" {
		t.Fatalf("current_folder %q", folder)
	}
}

func TestPortalOneFileAndAgain(t *testing.T) {
	f := &fakePortal{uris: []string{"file:///tmp/one.txt"}}
	system := startPortal(t, f)
	for range 3 {
		paths, err := Files(deadline(t), system, "t", "")
		wantPaths(t, paths, err, "/tmp/one.txt")
		if _, set := (<-f.opened).options["current_folder"]; set {
			t.Fatal("current_folder without a start folder")
		}
	}
}

func TestPortalFolder(t *testing.T) {
	for name, f := range map[string]*fakePortal{
		"answer after the reply":   {uris: []string{fileURI("/home/ana/fotos da praia/")}},
		"answer before the reply":  {uris: []string{fileURI("/home/ana/fotos da praia/")}, early: true},
		"portal with its own path": {uris: []string{fileURI("/home/ana/fotos da praia/")}, ownPath: true},
	} {
		t.Run(name, func(t *testing.T) {
			system := startPortal(t, f)
			path, err := Folder(deadline(t), system, "Escolher pasta", "")
			if err != nil || path != "/home/ana/fotos da praia" {
				t.Fatalf("got %q, %v", path, err)
			}
			options := (<-f.opened).options
			if options["directory"].Value() != true {
				t.Fatalf("options %v", options)
			}
			if _, set := options["multiple"]; set {
				t.Fatalf("options %v", options)
			}
		})
	}
}

func TestPortalCancelled(t *testing.T) {
	system := startPortal(t, &fakePortal{code: 1})
	zenity := fakeProgram(t, "printf /tmp/x")
	paths, err := Files(deadline(t), system, "t", "")
	wantPaths(t, paths, err)
	if path, err := Folder(deadline(t), system, "t", ""); path != "" || err != nil {
		t.Fatalf("got %q, %v", path, err)
	}
	if args := zenity.arguments(t); args != nil {
		t.Fatalf("a second dialog: %q", args)
	}
}

// A dialog that was open and failed is not opened a second time.
func TestPortalFails(t *testing.T) {
	cases := map[string]*fakePortal{
		"error code":          {code: 2},
		"nothing chosen":      {},
		"empty list":          {uris: []string{}},
		"other scheme":        {uris: []string{"http://localhost/tmp/secret"}},
		"other host":          {uris: []string{"file://example.com/tmp/secret"}},
		"relative":            {uris: []string{"file:tmp/secret"}},
		"raw number sign":     {uris: []string{"file:///tmp/secret#1"}},
		"raw question mark":   {uris: []string{"file:///tmp/secret?1"}},
		"number sign at end":  {uris: []string{"file:///tmp/secret#"}},
		"broken escape":       {uris: []string{"file:///tmp/secret%zz"}},
		"one bad of two":      {uris: []string{"file:///tmp/a", "file:secret"}},
		"no address at all":   {uris: []string{""}},
		"no scheme, absolute": {uris: []string{"/tmp/secret"}},
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			system := startPortal(t, f)
			zenity := fakeProgram(t, "printf /tmp/x")
			paths, err := Files(deadline(t), system, "t", "")
			if err == nil || paths != nil {
				t.Fatalf("got %q, %v; want an error", paths, err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("the error holds a path: %v", err)
			}
			if args := zenity.arguments(t); args != nil {
				t.Fatalf("a second dialog: %q", args)
			}
		})
	}
}

func TestClosedByContext(t *testing.T) {
	f := &fakePortal{hold: true}
	system := startPortal(t, f)
	ctx, cancel := context.WithCancel(deadline(t))
	done := make(chan error, 1)
	go func() {
		_, err := Files(ctx, system, "t", "")
		done <- err
	}()
	call := <-f.opened
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	select {
	case path := <-f.closed:
		if path != call.request {
			t.Fatalf("closed %q, want %q", path, call.request)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request was not closed")
	}
}

// shortCallLimit makes the portal have less time to accept a request.
func shortCallLimit(t *testing.T) {
	t.Helper()
	old := callLimit
	callLimit = 500 * time.Millisecond
	t.Cleanup(func() { callLimit = old })
}

func TestPortalNeverReplies(t *testing.T) {
	shortCallLimit(t)
	f := &fakePortal{mute: make(chan struct{})}
	system := startPortal(t, f)
	t.Cleanup(func() { close(f.mute) })
	fakeProgram(t, `printf '/tmp/second\n'`)

	paths, err := Files(deadline(t), system, "t", "")
	wantPaths(t, paths, err, "/tmp/second")
	call := <-f.opened
	select {
	case path := <-f.closed:
		if path != call.request {
			t.Fatalf("closed %q, want %q", path, call.request)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request was not closed")
	}

	// Without a program the error is not one of the context of the caller.
	t.Setenv("PATH", "")
	if _, err := Files(deadline(t), system, "t", ""); !errors.Is(err, errNoPortal) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
}

// The limit is for the reply to the call, not for the user.
func TestPortalUserTakesLong(t *testing.T) {
	shortCallLimit(t)
	f := &fakePortal{hold: true, uris: []string{"file:///tmp/late"}}
	system := startPortal(t, f)
	done := make(chan struct{})
	var paths []string
	var err error
	go func() {
		defer close(done)
		paths, err = Files(deadline(t), system, "t", "")
	}()
	call := <-f.opened
	time.Sleep(2 * callLimit)
	f.answer(call.request)
	<-done
	wantPaths(t, paths, err, "/tmp/late")
}

func TestPortalEndsWhileOpen(t *testing.T) {
	f := &fakePortal{hold: true}
	system := startPortal(t, f)
	done := make(chan error, 1)
	go func() {
		_, err := Files(deadline(t), system, "t", "")
		done <- err
	}()
	<-f.opened
	// The reply to the call comes before the name is gone on the bus.
	if _, err := f.conn.ReleaseName(portalName); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v, want the end of the portal", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting for the portal")
	}
}

func TestSecondChoice(t *testing.T) {
	systems := map[string]func(*testing.T) System{
		"no session bus": func(*testing.T) System { return System{} },
		"no portal":      func(t *testing.T) System { return System{Bus: startBus(t)()} },
		"portal refuses": func(t *testing.T) System { return startPortal(t, &fakePortal{refuse: true}) },
	}
	for name, system := range systems {
		t.Run(name, func(t *testing.T) {
			system := system(t)

			zenity := fakeProgram(t, `printf '/home/ana/a+b %%20 ç.txt\036/home/ana/n#\n'`)
			paths, err := Files(deadline(t), system, "Escolher arquivos", "/home/ana")
			wantPaths(t, paths, err, "/home/ana/a+b %20 ç.txt", "/home/ana/n#")
			want := []string{"--file-selection", "--multiple", "--separator", "\x1e",
				"--title", "Escolher arquivos", "--filename", "/home/ana/"}
			if args := zenity.arguments(t); !slices.Equal(args, want) {
				t.Fatalf("arguments %q", args)
			}

			zenity = fakeProgram(t, `printf '/home/ana/fotos\n'`)
			path, err := Folder(deadline(t), system, "Escolher pasta", "")
			if err != nil || path != "/home/ana/fotos" {
				t.Fatalf("got %q, %v", path, err)
			}
			want = []string{"--file-selection", "--title", "Escolher pasta", "--directory"}
			if args := zenity.arguments(t); !slices.Equal(args, want) {
				t.Fatalf("arguments %q", args)
			}

			fakeProgram(t, "exit 1")
			paths, err = Files(deadline(t), system, "t", "")
			wantPaths(t, paths, err)
			if path, err := Folder(deadline(t), system, "t", ""); path != "" || err != nil {
				t.Fatalf("got %q, %v", path, err)
			}

			fakeProgram(t, "printf 'relative\n'")
			if paths, err := Files(deadline(t), system, "t", ""); err == nil {
				t.Fatalf("got %q, want an error", paths)
			}
		})
	}
}

func TestNoDialogPossible(t *testing.T) {
	system := System{Bus: startBus(t)()}
	for _, system := range []System{system, {}} {
		if paths, err := Files(deadline(t), system, "t", ""); !errors.Is(err, exec.ErrNotFound) || !errors.Is(err, errNoPortal) {
			t.Fatalf("got %q, %v", paths, err)
		}
		if path, err := Folder(deadline(t), system, "t", ""); !errors.Is(err, exec.ErrNotFound) {
			t.Fatalf("got %q, %v", path, err)
		}
	}
	if err := Message(deadline(t), system, Error, "Drop", "text"); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestEndedBeforeTheDialog(t *testing.T) {
	system := startPortal(t, &fakePortal{hold: true})
	zenity := fakeProgram(t, "printf /tmp/x")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, system := range []System{system, {}} {
		if _, err := Files(ctx, system, "t", ""); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	}
	if args := zenity.arguments(t); args != nil {
		t.Fatalf("a dialog: %q", args)
	}
}

// open runs a dialog of a program that stays until it is killed, ends the
// context once the program runs, and returns the error.
func open(t *testing.T, dialog func(context.Context) error) error {
	t.Helper()
	sleep := "/usr/bin/sleep"
	if _, err := os.Stat(sleep); err != nil {
		t.Skip(err)
	}
	zenity := fakeProgram(t, "exec "+sleep+" 60")
	ctx, cancel := context.WithCancel(deadline(t))
	done := make(chan error, 1)
	go func() { done <- dialog(ctx) }()
	for zenity.arguments(t) == nil {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the dialog was not closed")
		return nil
	}
}

func TestProgramClosedByContext(t *testing.T) {
	err := open(t, func(ctx context.Context) error {
		_, err := Files(ctx, System{}, "t", "")
		return err
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("files: %v", err)
	}
	err = open(t, func(ctx context.Context) error {
		return Message(ctx, System{}, Error, "Drop", "text")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("message: %v", err)
	}
}

func TestMessage(t *testing.T) {
	const message = "Não foi possível iniciar o Drop.\n-- <b>\"x\"</b>"
	for kind, flag := range map[Kind]string{Information: "--info", Error: "--error"} {
		zenity := fakeProgram(t, "")
		if err := Message(deadline(t), System{}, kind, "Drop", message); err != nil {
			t.Fatal(err)
		}
		args := zenity.arguments(t)
		want := []string{"--text", message, "--no-markup", flag, "--title", "Drop"}
		if !slices.Equal(args, want) {
			t.Fatalf("arguments %q", args)
		}
	}
	// The user closes the window.
	fakeProgram(t, "exit 1")
	if err := Message(deadline(t), System{}, Error, "Drop", message); err != nil {
		t.Fatal(err)
	}
	fakeProgram(t, "exit 5")
	if err := Message(deadline(t), System{}, Error, "Drop", message); err == nil {
		t.Fatal("a failing program gave no error")
	}
}
