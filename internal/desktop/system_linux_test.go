package desktop

import (
	"bufio"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// silentBus is a socket that accepts connections and never answers, or only the
// authentication.
func silentBus(t *testing.T, authenticates bool) (address string) {
	t.Helper()
	path := filepath.Join(shortDir(t), "bus")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	serve := func(conn net.Conn) {
		defer conn.Close()
		for lines := bufio.NewScanner(conn); lines.Scan(); {
			if !authenticates {
				continue
			}
			answer := ""
			switch line := strings.TrimPrefix(lines.Text(), "\x00"); {
			case line == "AUTH":
				answer = "REJECTED EXTERNAL"
			case strings.HasPrefix(line, "AUTH EXTERNAL"):
				answer = "OK 0123456789abcdef0123456789abcdef"
			case line == "NEGOTIATE_UNIX_FD":
				answer = "AGREE_UNIX_FD"
			case line == "BEGIN":
				authenticates = false
				continue
			}
			if _, err := conn.Write([]byte(answer + "\r\n")); err != nil {
				return
			}
		}
	}
	go func() {
		if conn, err := listener.Accept(); err == nil {
			serve(conn)
		}
	}()
	return "unix:path=" + path
}

func TestSessionBusThatDoesNotAnswer(t *testing.T) {
	for name, authenticates := range map[string]bool{"at once": false, "after the authentication": true} {
		t.Run(name, func(t *testing.T) {
			checkGoroutines(t)
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", silentBus(t, authenticates))
			began := time.Now()
			bus, err := sessionBus(300 * time.Millisecond)
			if took := time.Since(began); bus != nil || err == nil || took < 300*time.Millisecond || took > 5*time.Second {
				t.Errorf("bus %v, error %v after %v", bus, err, took)
			}
		})
	}
}

// The app starts all the same.
func TestWholeAppWithASessionBusThatDoesNotAnswer(t *testing.T) {
	wa := newWholeApp(t, nil)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", silentBus(t, false))
	wa.start()
	wa.tab().send(quitCommand{})
	wa.ends(0, "")
	if log := wa.log(); !strings.Contains(log, "no session bus") {
		t.Errorf("log = %s", log)
	}
}

// Without a window of the app the page is in the default browser, whose windows
// the entry must not claim.
func TestMenuEntryWithoutWindow(t *testing.T) {
	data := t.TempDir()
	a := &app{dataDir: filepath.Join(data, "Drop"), log: slog.New(slog.DiscardHandler)}
	var cfg feedConfig
	a.connectMenu(&cfg)

	if err := cfg.setMenuEntry(t.Context(), true); err != nil {
		t.Fatal(err)
	}

	if got := read(t, filepath.Join(data, entryName)); strings.Contains(got, "StartupWMClass") {
		t.Errorf("entry =\n%s", got)
	}
}
