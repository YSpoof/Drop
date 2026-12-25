package window

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// standIns are programs that the test binary becomes when it is started under
// their name. Each one ends by itself after a minute at the latest.
var standIns = map[string]func(){
	"hang":     func() { startChild(); sleep() },
	"exit":     func() { os.Exit(3) },
	"exit0":    func() {},
	"old":      func() { serve("Chrome/110.0.5481.77", nil) },
	"foreign":  func() { serve("Unknown", nil) },
	"current":  func() { serve(usable, nil) },
	"stubborn": func() { startChild(); serve(usable, script{"Browser.close": ignore}) },
	// Its disk is slow: it answers the first try to set the cookie only together
	// with the second one.
	"slow": func() {
		var late int64
		serve(usable, script{"Network.setCookie": func(out *os.File, id int64) {
			if late == 0 {
				late = id
				return
			}
			reply(out, late, answers["Network.setCookie"])
			reply(out, id, answers["Network.setCookie"])
		}})
	},
	// The page of the first start crashes, and then the browser freezes.
	"freezes": func() {
		if startedBefore() {
			serve(usable, nil)
			return
		}
		serve(usable, script{"Page.navigate": func(out *os.File, id int64) {
			reply(out, id, "{}")
			crashPage(out)
			sleep()
		}})
	},
	// The same, but it only answers no more, and ends without an error when its
	// pipe ends.
	"dawdles": func() {
		if startedBefore() {
			serve(usable, nil)
			return
		}
		crashed := false
		serve(usable, script{
			"Page.navigate": func(out *os.File, id int64) {
				reply(out, id, "{}")
				crashPage(out)
				crashed = true
			},
			"Network.setCookie": func(out *os.File, id int64) {
				if !crashed {
					reply(out, id, answers["Network.setCookie"])
				}
			},
		})
	},
	// Its window is closed during the attach, and it ends.
	"closes": closes,
	// Its window is closed so soon after the attach that Drop has not handled the
	// answer yet, but it stays. The end before the answer makes that certain.
	"slips": func() {
		serve(usable, script{"Target.attachToTarget": func(out *os.File, id int64) {
			attached(out)
			detach(out)
			fmt.Fprintf(out, `{"id":%d,"result":{"sessionId":"S"}}`+"\x00", id)
		}})
	},
	// The first start crashes, and the window of the second one is closed during
	// the attach.
	"recloses": func() {
		if startedBefore() {
			closes()
			return
		}
		crashes()
	},
	// Its window is closed while the cookie is set, but it stays.
	"left": func() {
		serve(usable, script{"Network.setCookie": func(out *os.File, _ int64) { detach(out) }})
	},
	// Its window is closed, but it stays, as Edge can.
	"background": func() {
		startChild()
		serve(usable, script{"Browser.close": ignore, "Page.navigate": func(out *os.File, id int64) {
			reply(out, id, "{}")
			detach(out)
		}})
	},
	"leaves":  func() { serve(usable, script{"Page.navigate": func(*os.File, int64) { syscall.Exit(0) }}) },
	"crashes": crashes,
	// The first start crashes, and the second one ends at once.
	"breaks": func() {
		if startedBefore() {
			syscall.Exit(4)
		}
		serve(usable, script{"Page.navigate": func(*os.File, int64) { syscall.Exit(3) }})
	},
	// The first start crashes, and the second one never answers.
	"stalls": func() {
		if startedBefore() {
			sleep()
		}
		serve(usable, script{"Page.navigate": func(*os.File, int64) { syscall.Exit(3) }})
	},
	// The first start gives up its pipe and goes on.
	"mute": func() {
		if startedBefore() {
			serve(usable, nil)
			return
		}
		serve(usable, script{"Page.navigate": func(out *os.File, id int64) {
			reply(out, id, "{}")
			out.Close()
			sleep()
		}})
	},
	"app": app,

	"child":                   sleep,
	"chrome_crashpad_handler": sleep,
}

func crashes() {
	serve(usable, script{"Page.navigate": func(out *os.File, id int64) { reply(out, id, "{}"); syscall.Exit(3) }})
}

func closes() {
	serve(usable, script{"Target.attachToTarget": func(*os.File, int64) { syscall.Exit(0) }})
}

func TestMain(m *testing.M) {
	if standIn := standIns[filepath.Base(os.Args[0])]; standIn != nil {
		for _, arg := range os.Args[1:] {
			if profile, found := strings.CutPrefix(arg, profileArgument); found {
				_ = os.WriteFile(filepath.Join(profile, "pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
			}
		}
		standIn()
		syscall.Exit(0) // os.Exit would wait a second for the race detector
	}
	os.Exit(m.Run())
}

func sleep() { time.Sleep(time.Minute) }

// startChild starts a process in the group of the stand-in.
func startChild() {
	self, _ := os.Readlink("/proc/self/exe")
	cmd := exec.Command(self)
	cmd.Args[0] = "child"
	if err := cmd.Start(); err != nil {
		os.Exit(4)
	}
}

// startedBefore tells whether a stand-in was started with this profile before.
func startedBefore() bool {
	for _, arg := range os.Args[1:] {
		if profile, found := strings.CutPrefix(arg, profileArgument); found {
			return errors.Is(os.Mkdir(filepath.Join(profile, "started"), 0o700), os.ErrExist)
		}
	}
	return false
}

// usable is the version of a stand-in that is new enough.
const usable = "Chrome/119.0.6045.105"

// script says what a stand-in does for a command instead of its usual answer.
type script map[string]func(out *os.File, id int64)

func ignore(*os.File, int64) {}

// answers are the results of a browser that has one window.
var answers = map[string]string{
	"Target.getTargets":     `{"targetInfos":[{"targetId":"W","type":"page","url":"https://welcome/"},{"targetId":"T","type":"page","url":"data:text/html,Drop"}]}`,
	"Target.attachToTarget": `{"sessionId":"S"}`,
	"Network.setCookie":     `{"success":true}`,
}

// reply answers a command. Before the answer to an attach comes its event, as
// from a browser.
func reply(out *os.File, id int64, result string) {
	if result == answers["Target.attachToTarget"] {
		attached(out)
	}
	fmt.Fprintf(out, `{"id":%d,"result":%s}`+"\x00", id, cmp.Or(result, "{}"))
}

// attached reports the session of the window.
func attached(out *os.File) {
	fmt.Fprint(out, `{"method":"Target.attachedToTarget","params":{"sessionId":"S"}}`+"\x00")
}

// detach reports that the window is closed.
func detach(out *os.File) {
	fmt.Fprint(out, `{"method":"Target.detachedFromTarget","params":{"sessionId":"S","targetId":"T"}}`+"\x00")
}

// crashPage reports that the page crashed.
func crashPage(out *os.File) {
	fmt.Fprint(out, `{"method":"Target.targetCrashed","params":{"targetId":"T"}}`+"\x00")
}

// serve answers on descriptors 3 and 4 like a browser with this version, until
// it is closed.
func serve(product string, special script) {
	time.AfterFunc(time.Minute, func() { os.Exit(5) })
	in, out := bufio.NewReader(os.NewFile(3, "in")), os.NewFile(4, "out")
	for {
		frame, err := in.ReadBytes(0)
		if err != nil {
			return
		}
		var c received
		if json.Unmarshal(frame[:len(frame)-1], &c) != nil {
			os.Exit(6)
		}
		switch {
		case special[c.Method] != nil:
			special[c.Method](out, c.ID)
		case c.Method == "Browser.getVersion":
			reply(out, c.ID, fmt.Sprintf(`{"product":%q}`, product))
		case c.Method == "Browser.close":
			return
		default:
			reply(out, c.ID, answers[c.Method])
		}
	}
}

// app starts a browser as Drop does and writes its number. Its arguments are the
// data directory, the browser and further arguments for the browser.
func app() {
	options := Options{DataDir: os.Args[1], Args: os.Args[3:], Log: slog.New(slog.DiscardHandler)}
	r, err := start(context.Background(), Browser{Chrome, os.Args[2]}, options)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(r.process.pid)
	sleep()
}

// standIn returns the path of a stand-in.
func standIn(t *testing.T, name string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.Symlink(self, path); err != nil {
		t.Fatal(err)
	}
	return path
}

func testOptions(t *testing.T) Options {
	return Options{
		DataDir: filepath.Join(t.TempDir(), "Drop"),
		Log:     slog.New(slog.NewTextHandler(t.Output(), nil)),
		URL:     "http://127.0.0.1:1/",
		Cookie:  Cookie{Name: "drop", Value: secret},
	}
}

// startAlone starts a program as another run of Drop would have left it: in a
// group of its own, with nobody who ends it. The test ends it at the latest.
func startAlone(t *testing.T, path string, args ...string) (pid int) {
	t.Helper()
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid = cmd.Process.Pid
	reaped := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(reaped)
	}()
	t.Cleanup(func() {
		syscall.Kill(-pid, syscall.SIGKILL)
		receive(t, reaped)
	})
	procFile(t, pid, "cmdline")
	return pid
}

// procFile returns the parts of a file that the system has about a process. For a
// moment after the start of a program it is that of the test itself or empty, and
// after the end it is empty.
func procFile(t *testing.T, pid int, name string) []string {
	t.Helper()
	own, err := os.ReadFile("/proc/self/cmdline")
	if err != nil {
		t.Fatal(err)
	}
	var content []byte
	eventually(t, "the system has the "+name+" of the program", func() bool {
		line, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		content, _ = os.ReadFile(fmt.Sprintf("/proc/%d/%s", pid, name))
		return len(line) > 0 && len(content) > 0 && !bytes.Equal(line, own) || !groupRuns(pid)
	})
	return strings.Split(strings.TrimSuffix(string(content), "\x00"), "\x00")
}

// groupRuns tells whether a process of the group exists.
func groupRuns(pgid int) bool { return syscall.Kill(-pgid, 0) == nil }

// eventually waits for a condition, at most for patience.
func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	if !waitUntil(patience, done) {
		t.Fatalf("not within %v: %s", patience, what)
	}
}

// storedPid returns the number that a stand-in wrote into its profile.
func storedPid(t *testing.T, profile string) int {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(profile, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(content))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}
