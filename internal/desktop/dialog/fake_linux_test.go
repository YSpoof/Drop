package dialog

// The fake portal and its private bus started from internal/portal of
// SoundSync, a project of the same owner, used here under the MIT license.

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// busDaemon is dbus-daemon, looked up before TestMain closes PATH.
var busDaemon string

// TestMain keeps every test away from the desktop of the user: no program in
// PATH, no session bus and no display.
func TestMain(m *testing.M) {
	busDaemon, _ = exec.LookPath("dbus-daemon")
	os.Setenv("PATH", "")
	os.Setenv("DBUS_SESSION_BUS_ADDRESS", "disabled:")
	os.Unsetenv("DISPLAY")
	os.Unsetenv("WAYLAND_DISPLAY")
	os.Exit(m.Run())
}

// busConfig is a session bus without service activation, so that the tests
// cannot start anything of this computer, the real portal above all.
const busConfig = `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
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

// startBus runs a private dbus-daemon and returns a function that connects to
// it.
func startBus(t *testing.T) func() *dbus.Conn {
	t.Helper()
	if busDaemon == "" {
		t.Skip("dbus-daemon is not installed")
	}
	// A short directory: the address of a socket holds 107 bytes.
	dir, err := os.MkdirTemp("", "drop-bus-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	config := filepath.Join(dir, "bus.conf")
	if err := os.WriteFile(config, fmt.Appendf(nil, busConfig, dir), 0o600); err != nil {
		t.Fatal(err)
	}
	daemon := exec.Command(busDaemon, "--config-file="+config, "--print-address", "--nofork")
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

// fakePortal is the file chooser of a portal and its request objects.
type fakePortal struct {
	// The answer to a request: its code and addresses.
	code uint32
	uris []string
	// hold never answers, early answers before OpenFile returns, ownPath
	// ignores the token and refuse fails the call.
	hold, early, ownPath, refuse bool
	// mute keeps the call without a reply until this channel is closed.
	mute chan struct{}

	conn   *dbus.Conn
	opened chan openCall
	closed chan dbus.ObjectPath
}

type openCall struct {
	parent, title string
	options       map[string]dbus.Variant
	request       dbus.ObjectPath
}

type fakeRequest struct {
	portal *fakePortal
	path   dbus.ObjectPath
}

// Close records that the dialog was closed.
func (r fakeRequest) Close() *dbus.Error {
	r.portal.closed <- r.path
	return nil
}

// OpenFile exports the request and answers it with the signal Response.
func (f *fakePortal) OpenFile(sender dbus.Sender, parent, title string, options map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	if f.refuse {
		return "", dbus.NewError("org.freedesktop.portal.Error.Failed", nil)
	}
	token, _ := options["handle_token"].Value().(string)
	name := strings.ReplaceAll(strings.TrimPrefix(string(sender), ":"), ".", "_")
	path := dbus.ObjectPath(portalPath + "/request/" + name + "/" + token)
	if f.ownPath {
		path = portalPath + "/request/own/path"
	}
	if err := f.conn.Export(fakeRequest{f, path}, path, requestIface); err != nil {
		return "", dbus.MakeFailedError(err)
	}
	f.opened <- openCall{parent, title, options, path}
	if f.mute != nil {
		<-f.mute
		return path, nil
	}
	switch {
	case f.hold:
	case f.early:
		f.answer(path)
	case f.ownPath:
		// The caller watches this path only after the reply.
		go func() {
			time.Sleep(200 * time.Millisecond)
			f.answer(path)
		}()
	default:
		go f.answer(path)
	}
	return path, nil
}

// answer sends the signal Response of a request.
func (f *fakePortal) answer(path dbus.ObjectPath) {
	results := map[string]dbus.Variant{}
	if f.uris != nil {
		results["uris"] = dbus.MakeVariant(f.uris)
	}
	_ = f.conn.Emit(path, requestIface+".Response", f.code, results)
}

// startPortal puts f on a new private bus and returns the system of a client.
func startPortal(t *testing.T, f *fakePortal) System {
	t.Helper()
	connect := startBus(t)
	f.conn = connect()
	f.opened = make(chan openCall, 4)
	f.closed = make(chan dbus.ObjectPath, 4)
	if err := f.conn.Export(f, portalPath, fileChooser); err != nil {
		t.Fatal(err)
	}
	reply, err := f.conn.RequestName(portalName, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("name of the portal: %v %v", reply, err)
	}
	return System{Bus: connect()}
}

// program is a zenity in a closed PATH.
type program struct{ record string }

// fakeProgram installs a zenity that records its arguments, then runs body.
func fakeProgram(t *testing.T, body string) program {
	t.Helper()
	dir := t.TempDir()
	p := program{record: filepath.Join(dir, "arguments")}
	script := "#!/bin/sh\nprintf '%s\\0' \"$@\" > '" + p.record + "'\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "zenity"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return p
}

// arguments returns those of the last run, or nil when there was none.
func (p program) arguments(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(p.record)
	if err != nil {
		if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}
