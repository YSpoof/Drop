package window

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func lockProfile(t *testing.T, profile, holder string) {
	t.Helper()
	for name, target := range map[string]string{"SingletonLock": holder, "SingletonCookie": "1", "SingletonSocket": "/nowhere"} {
		if err := os.Symlink(target, filepath.Join(profile, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func isLocked(profile string) bool {
	_, err := os.Lstat(filepath.Join(profile, "SingletonLock"))
	return err == nil
}

func TestOrphan(t *testing.T) {
	t.Run("of our profile is ended with its group", func(t *testing.T) {
		profile := t.TempDir()
		for _, args := range [][]string{
			{"--no-first-run", profileArgument + profile},
			{"--no-first-run " + profileArgument + profile + " --noerrdialogs"}, // as Chrome rewrites them
		} {
			pid := startAlone(t, standIn(t, "hang"), args...)
			lockProfile(t, profile, fmt.Sprintf("my-computer-%d", pid))
			if err := endOrphan(profile); err != nil {
				t.Fatal(err)
			}
			if groupRuns(pid) || isLocked(profile) {
				t.Errorf("%q: group runs: %v, profile locked: %v", args, groupRuns(pid), isLocked(profile))
			}
		}
	})
	t.Run("of another profile is left alone", func(t *testing.T) {
		profile := t.TempDir()
		pid := startAlone(t, standIn(t, "hang"), profileArgument+profile+"-other")
		lockProfile(t, profile, fmt.Sprintf("my-computer-%d", pid))
		if err := endOrphan(profile); err != nil {
			t.Fatal(err)
		}
		if !groupRuns(pid) || !isLocked(profile) {
			t.Errorf("group runs: %v, profile locked: %v", groupRuns(pid), isLocked(profile))
		}
	})
	t.Run("that is gone leaves no lock", func(t *testing.T) {
		profile := t.TempDir()
		pid := startAlone(t, standIn(t, "exit"))
		eventually(t, "the program ends", func() bool { return !groupRuns(pid) })
		lockProfile(t, profile, fmt.Sprintf("old-name-%d", pid))
		if err := endOrphan(profile); err != nil || isLocked(profile) {
			t.Errorf("locked: %v, error: %v", isLocked(profile), err)
		}
	})
	t.Run("lock without a number", func(t *testing.T) {
		for _, holder := range []string{"x", "computer-", "computer-0", "computer--5"} {
			profile := t.TempDir()
			lockProfile(t, profile, holder)
			if err := endOrphan(profile); err != nil {
				t.Errorf("%q: %v", holder, err)
			}
		}
	})
}

func TestCrashHandlersOfTheProfile(t *testing.T) {
	profile := t.TempDir()
	handler := standIn(t, "chrome_crashpad_handler")
	ours := startAlone(t, handler, "--monitor-self", "--database="+profile+"/Crash Reports")
	others := []int{
		startAlone(t, handler, "--database="+profile+"-other/Crash Reports"),
		startAlone(t, handler, "--database=/home/ana/.config/google-chrome/Crash Reports"),
		startAlone(t, standIn(t, "child"), "--database="+profile+"/Crash Reports"),
	}
	if err := endCrashHandlers(profile); err != nil {
		t.Fatal(err)
	}
	if groupRuns(ours) {
		t.Error("the crash handler of the profile still runs")
	}
	for i, pid := range others {
		if !groupRuns(pid) {
			t.Errorf("process %d of another program or profile was ended", i)
		}
	}
}

func TestProcess(t *testing.T) {
	startStandIn := func(t *testing.T, name, profile string) *process {
		t.Helper()
		p, from, to, err := startProcess(standIn(t, name), profile, []string{profileArgument + profile})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			p.kill()
			receive(t, p.exited)
			from.Close()
			to.Close()
		})
		return p
	}
	t.Run("kill ends the group and the crash handler", func(t *testing.T) {
		profile := t.TempDir()
		p := startStandIn(t, "stubborn", profile)
		handler := startAlone(t, standIn(t, "chrome_crashpad_handler"), "--database="+profile+"/Crash Reports")
		p.kill()
		receive(t, p.exited)
		if groupRuns(p.pid) || groupRuns(handler) {
			t.Errorf("group runs: %v, crash handler runs: %v", groupRuns(p.pid), groupRuns(handler))
		}
		if p.state.Success() || p.state.ExitCode() != -1 {
			t.Errorf("state after a kill: %v", p.state)
		}
		p.kill()
	})
	t.Run("exit code", func(t *testing.T) {
		p := startStandIn(t, "exit", t.TempDir())
		receive(t, p.exited)
		if p.state.ExitCode() != 3 {
			t.Errorf("exit code %d, want 3", p.state.ExitCode())
		}
	})
	t.Run("crash reporter stays in the profile", func(t *testing.T) {
		profile := t.TempDir()
		t.Setenv("CHROME_CONFIG_HOME", "/elsewhere")
		p := startStandIn(t, "hang", profile)
		environment := procFile(t, p.pid, "environ")
		for _, want := range []string{"CHROME_CONFIG_HOME=" + profile, "BREAKPAD_DUMP_LOCATION=" + profile + "/Crash Reports"} {
			if !slices.Contains(environment, want) {
				t.Errorf("the environment has no %s", want)
			}
		}
		if slices.Contains(environment, "CHROME_CONFIG_HOME=/elsewhere") {
			t.Error("the environment names another folder")
		}
	})
	t.Run("program that does not start", func(t *testing.T) {
		_, _, _, err := startProcess(filepath.Join(t.TempDir(), "missing"), t.TempDir(), nil)
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("error %v", err)
		}
	})
}

// killApp starts the stand-in for Drop with a browser, kills it and returns the
// process group of the browser.
func killApp(t *testing.T, dataDir, browser string, args ...string) (pgid int) {
	t.Helper()
	cmd := exec.Command(standIn(t, "app"), append([]string{dataDir, browser}, args...)...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	pgid, err = strconv.Atoi(strings.TrimSpace(line))
	if err == nil && !groupRuns(pgid) {
		err = errors.New("the browser does not run")
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if err != nil {
		t.Fatalf("the app wrote %q: %v", line, err)
	}
	return pgid
}

func TestKilledDropLeavesNoBrowser(t *testing.T) {
	pid := killApp(t, t.TempDir(), standIn(t, "current"))
	if !waitUntil(5*time.Second, func() bool { return syscall.Kill(pid, 0) != nil }) {
		syscall.Kill(-pid, syscall.SIGKILL)
		t.Error("the browser still runs 5 seconds later")
	}
}
