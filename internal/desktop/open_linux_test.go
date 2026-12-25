package desktop

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/godbus/dbus/v5"
)

// openBusConfig is a session bus without service activation, so that the tests
// cannot start a file manager of this computer.
const openBusConfig = `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:dir=%s</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>`

// openBus runs a private dbus-daemon and returns a function that connects to
// it. It must be called before PATH is closed.
func openBus(t *testing.T) func() *dbus.Conn {
	t.Helper()
	binary, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon is not installed")
	}
	// A short directory: the address of a socket holds 107 bytes.
	dir, err := os.MkdirTemp("", "drop-bus-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	config := filepath.Join(dir, "bus.conf")
	if err := os.WriteFile(config, fmt.Appendf(nil, openBusConfig, dir), 0o600); err != nil {
		t.Fatal(err)
	}
	daemon := exec.Command(binary, "--config-file="+config, "--print-address", "--nofork")
	out, err := daemon.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = daemon.Process.Kill(); _ = daemon.Wait() })
	address, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("read the address of the bus: %v", err)
	}
	return func() *dbus.Conn {
		conn, err := dbus.Connect(strings.TrimSpace(address))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
}

// fakeFileManager records the items it is asked to show.
type fakeFileManager struct {
	fail  bool
	shown chan []string
}

// ShowItems is the method of org.freedesktop.FileManager1.
func (f fakeFileManager) ShowItems(uris []string, _ string) *dbus.Error {
	f.shown <- uris
	if f.fail {
		return dbus.NewError("org.freedesktop.DBus.Error.Failed", nil)
	}
	return nil
}

// startFileManager returns the connection of a client of f on a new bus.
func startFileManager(t *testing.T, f fakeFileManager) *dbus.Conn {
	t.Helper()
	connect := openBus(t)
	server := connect()
	if err := server.Export(f, fileManagerPath, fileManager); err != nil {
		t.Fatal(err)
	}
	if reply, err := server.RequestName(fileManager, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("name of the file manager: %v %v", reply, err)
	}
	return connect()
}

// fakeXDGOpen puts an xdg-open with the script body into a closed PATH. The
// returned function gives the arguments of its last run, or nil.
func fakeXDGOpen(t *testing.T, body string) func() []string {
	t.Helper()
	dir := t.TempDir()
	record := filepath.Join(dir, "arguments")
	script := "#!/bin/sh\nprintf '%s\\0' \"$@\" > '" + record + "'\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "xdg-open"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return func() []string {
		data, err := os.ReadFile(record)
		if err != nil {
			return nil
		}
		return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
	}
}

// downloadsWith returns a new download folder with the given files.
func downloadsWith(t *testing.T, files ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "downloads")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestShowInFolderWithFileManager(t *testing.T) {
	const name = "fotos/a+b %20 ç #?;&.jpg"
	downloads := downloadsWith(t, name)
	manager := fakeFileManager{shown: make(chan []string, 8)}
	bus := startFileManager(t, manager)
	xdg := fakeXDGOpen(t, "")
	o := opener{bus: bus, run: runOpener}

	for _, path := range []string{filepath.Join(downloads, name), filepath.Join(downloads, "fotos")} {
		if err := o.showInFolder(t.Context(), downloads, path); err != nil {
			t.Fatal(err)
		}
		uris := <-manager.shown
		if len(uris) != 1 || strings.ContainsAny(uris[0], " #?") {
			t.Fatalf("items %q", uris)
		}
		u, err := url.Parse(uris[0])
		if err != nil || u.Scheme != "file" || u.Path != path {
			t.Fatalf("item %q for %q", uris[0], path)
		}
	}
	if args := xdg(); args != nil {
		t.Fatalf("xdg-open ran too: %q", args)
	}
}

func TestShowInFolderWithoutFileManager(t *testing.T) {
	connect := openBus(t)
	buses := map[string]func(*testing.T) *dbus.Conn{
		"no bus":          func(*testing.T) *dbus.Conn { return nil },
		"no file manager": func(*testing.T) *dbus.Conn { return connect() },
		"file manager fails": func(t *testing.T) *dbus.Conn {
			return startFileManager(t, fakeFileManager{fail: true, shown: make(chan []string, 1)})
		},
	}
	for name, bus := range buses {
		t.Run(name, func(t *testing.T) {
			downloads := downloadsWith(t, "fotos/a.jpg")
			o := opener{bus: bus(t), run: runOpener}
			xdg := fakeXDGOpen(t, "")
			if err := o.showInFolder(t.Context(), downloads, filepath.Join(downloads, "fotos/a.jpg")); err != nil {
				t.Fatal(err)
			}
			// The folder, never the file.
			if args := xdg(); !slices.Equal(args, []string{filepath.Join(downloads, "fotos")}) {
				t.Fatalf("xdg-open %q", args)
			}
		})
	}
}

func TestShowInFolderRefuses(t *testing.T) {
	downloads := downloadsWith(t, "a.txt")
	outside := downloadsWith(t, "secret")
	sibling := downloads + "-other"
	if err := os.Mkdir(sibling, 0o700); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"file": filepath.Join(outside, "secret"),
		"dir":  outside,
		"up":   "..",
		"self": ".",
	} {
		if err := os.Symlink(target, filepath.Join(downloads, link)); err != nil {
			t.Fatal(err)
		}
	}
	manager := fakeFileManager{shown: make(chan []string, 8)}
	o := opener{bus: startFileManager(t, manager), run: runOpener}
	xdg := fakeXDGOpen(t, "")

	cases := map[string]struct {
		downloads, path string
		want            error
	}{
		"download folder":          {downloads, downloads, errOutsideDownloads},
		"its own name again":       {downloads, downloads + "/a.txt/..", errOutsideDownloads},
		"link to itself":           {downloads, filepath.Join(downloads, "self"), errOutsideDownloads},
		"outside":                  {downloads, filepath.Join(outside, "secret"), errOutsideDownloads},
		"parent":                   {downloads, filepath.Dir(downloads), errOutsideDownloads},
		"dot dot":                  {downloads, downloads + "/../" + filepath.Base(downloads) + "-other", errOutsideDownloads},
		"same beginning":           {downloads, sibling, errOutsideDownloads},
		"link to a file outside":   {downloads, filepath.Join(downloads, "file"), errOutsideDownloads},
		"through a link outside":   {downloads, filepath.Join(downloads, "dir/secret"), errOutsideDownloads},
		"link to the parent":       {downloads, filepath.Join(downloads, "up"), errOutsideDownloads},
		"relative path":            {downloads, "a.txt", errOutsideDownloads},
		"relative download folder": {".", filepath.Join(downloads, "a.txt"), errOutsideDownloads},
		"no download folder":       {"", filepath.Join(downloads, "a.txt"), errOutsideDownloads},
		"missing file":             {downloads, filepath.Join(downloads, "gone"), fs.ErrNotExist},
		"missing download folder":  {downloads + "-gone", filepath.Join(downloads, "a.txt"), fs.ErrNotExist},
	}
	for name, c := range cases {
		if err := o.showInFolder(t.Context(), c.downloads, c.path); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
	if args := xdg(); args != nil || len(manager.shown) != 0 {
		t.Fatalf("something was opened: %q, %d", args, len(manager.shown))
	}
}

// The download folder itself can be a link to another disk.
func TestShowInFolderThroughALinkedDownloadFolder(t *testing.T) {
	downloads := downloadsWith(t, "a.txt")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(downloads, link); err != nil {
		t.Fatal(err)
	}
	xdg := fakeXDGOpen(t, "")
	o := opener{run: runOpener}
	for _, path := range []string{link, downloads} {
		if err := o.showInFolder(t.Context(), link, path); !errors.Is(err, errOutsideDownloads) {
			t.Fatalf("%s: got %v", path, err)
		}
	}
	for _, path := range []string{filepath.Join(link, "a.txt"), filepath.Join(downloads, "a.txt")} {
		if err := o.showInFolder(t.Context(), link, path); err != nil {
			t.Fatal(err)
		}
		if args := xdg(); !slices.Equal(args, []string{filepath.Dir(path)}) {
			t.Fatalf("xdg-open %q", args)
		}
	}
}

func TestOpenDownloads(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new", "Meus downloads")
	xdg := fakeXDGOpen(t, "")
	o := opener{run: runOpener}
	if err := o.openDownloads(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("the folder was not created: %v", err)
	}
	if args := xdg(); !slices.Equal(args, []string{dir}) {
		t.Fatalf("xdg-open %q", args)
	}

	xdg = fakeXDGOpen(t, "")
	file := filepath.Join(dir, "program")
	if err := os.WriteFile(file, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, "relative", ""} {
		if err := o.openDownloads(t.Context(), path); err == nil {
			t.Fatalf("%q was accepted", path)
		}
	}
	if args := xdg(); args != nil {
		t.Fatalf("xdg-open %q", args)
	}
}

func TestOpenFailures(t *testing.T) {
	o := opener{run: runOpener}
	dir := t.TempDir()

	fakeXDGOpen(t, "exit 3")
	if _, exited := errors.AsType[*exec.ExitError](o.openDownloads(t.Context(), dir)); !exited {
		t.Fatal("the failure of xdg-open was not reported")
	}
	t.Setenv("PATH", "")
	if err := o.openDownloads(t.Context(), dir); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

// A program that stays is the one that shows the folder.
func TestOpenDoesNotEndTheProgram(t *testing.T) {
	const sleep = "/usr/bin/sleep"
	if _, err := os.Stat(sleep); err != nil {
		t.Skip(err)
	}
	record := filepath.Join(t.TempDir(), "pid")
	fakeXDGOpen(t, "echo $$ > '"+record+"'\nexec "+sleep+" 60")
	o := opener{run: runOpener}
	ctx, cancel := context.WithTimeout(t.Context(), 3*openerLimit)
	defer cancel()
	err := o.openDownloads(ctx, t.TempDir())

	data, readErr := os.ReadFile(record)
	if readErr != nil {
		t.Fatal(readErr)
	}
	pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	defer func() { _ = syscall.Kill(pid, syscall.SIGKILL) }()
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the program was ended: %v", err)
	}
}

func TestOpenLink(t *testing.T) {
	o := opener{run: runOpener}
	long := "https://example.com/" + strings.Repeat("a", maxLink-len("https://example.com/"))
	for _, link := range []string{
		"https://example.com/?a=1&b=2#c", "http://192.168.0.2:8080/x", "HTTPS://example.com",
		"mailto:ana@example.com", "mailto:ana%40casa@example.com", long,
	} {
		xdg := fakeXDGOpen(t, "")
		if err := o.openLink(t.Context(), link); err != nil {
			t.Errorf("%q: %v", link, err)
		}
		if args := xdg(); !slices.Equal(args, []string{link}) {
			t.Errorf("%q: xdg-open %q", link, args)
		}
	}
	xdg := fakeXDGOpen(t, "")
	for _, link := range []string{
		"", "example.com", "/usr/bin/xterm", "file:///usr/bin/xterm", "javascript:alert(1)",
		"data:text/html,x", "ftp://example.com", "https:", "https:/path", "-h",
		"mailto:", "mailto://ana@example.com", "mailto:a@example.com?attach=/home/ana/.ssh/id_ed25519",
		"mailto:a@example.com?", "mailto:a@example.com&attach=/etc/passwd", "mailto:a@example.com#x",
		"mailto:a@example.com --attach", "https://example.com/a b", "https://example.com/\n", long + "a",
	} {
		if err := o.openLink(t.Context(), link); !errors.Is(err, errLink) {
			t.Errorf("%q: got %v, want errLink", link, err)
		}
	}
	if args := xdg(); args != nil {
		t.Fatalf("xdg-open %q", args)
	}
}
