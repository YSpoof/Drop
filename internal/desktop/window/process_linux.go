package window

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// process is a browser process that leads a process group of its own. The
// goroutine in run waits for its end and ends what it left behind.
type process struct {
	pid int
	// exited is closed when the browser ended and what it left behind is
	// ended too.
	exited chan struct{}
	state  *os.ProcessState // how the browser ended, valid once exited is closed

	mu     sync.Mutex
	reaped bool // the numbers of process and group may belong to others
}

// startProcess ends what an earlier run left on the profile and starts the
// browser. It returns the ends of the DevTools pipe that Drop reads from and
// writes to. The system kills the browser when Drop dies.
func startProcess(path, profile string, args []string) (p *process, from, to *os.File, err error) {
	if err := errors.Join(endOrphan(profile), endCrashHandlers(profile)); err != nil {
		return nil, nil, nil, err
	}
	browserIn, to, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	defer browserIn.Close()
	from, browserOut, err := os.Pipe()
	if err != nil {
		to.Close()
		return nil, nil, nil, err
	}
	defer browserOut.Close()

	cmd := exec.Command(path, args...)
	// The crash reporter ignores --user-data-dir and would write into the
	// folder of the user's own browser.
	cmd.Env = append(os.Environ(),
		"CHROME_CONFIG_HOME="+profile,
		"BREAKPAD_DUMP_LOCATION="+filepath.Join(profile, "Crash Reports"))
	cmd.ExtraFiles = []*os.File{browserIn, browserOut} // descriptors 3 and 4
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	p = &process{exited: make(chan struct{})}
	started := make(chan error, 1)
	go p.run(cmd, profile, started)
	if err := <-started; err != nil {
		from.Close()
		to.Close()
		return nil, nil, nil, err
	}
	return p, from, to, nil
}

// run starts the browser and stays until it and everything it left behind
// ended. It keeps its thread for this time, because the system kills the
// browser when the thread that started it ends, not only when Drop does.
func (p *process) run(cmd *exec.Cmd, profile string, started chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := cmd.Start(); err != nil {
		started <- err
		return
	}
	p.pid = cmd.Process.Pid
	started <- nil

	// WNOWAIT keeps the number of the browser, and so that of its group, in use
	// until the rest of the group is killed.
	for unix.Waitid(unix.P_PID, p.pid, nil, unix.WEXITED|unix.WNOWAIT, nil) == unix.EINTR {
	}
	p.mu.Lock()
	syscall.Kill(-p.pid, syscall.SIGKILL)
	_ = cmd.Wait() // the state has the exit code
	p.state = cmd.ProcessState
	p.reaped = true
	p.mu.Unlock()
	waitForGroup(p.pid)
	_ = endCrashHandlers(profile) // the next start tries again and reports it
	close(p.exited)
}

// kill ends the browser with its whole process group. It does not wait.
func (p *process) kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.reaped {
		syscall.Kill(-p.pid, syscall.SIGKILL)
	}
}

// waitForGroup waits until no process of a killed group is left.
func waitForGroup(pgid int) bool {
	return waitUntil(goneLimit, func() bool { return syscall.Kill(-pgid, 0) != nil })
}

// endOrphan ends a browser of an earlier run that still holds the profile. A new
// browser would hand its window over to that one and exit. The caller holds the
// lock of the data directory, so no running Drop uses this browser.
func endOrphan(profile string) error {
	// The lock is a link to "<computer>-<process>".
	holder, err := os.Readlink(filepath.Join(profile, "SingletonLock"))
	if err != nil {
		return nil
	}
	pid, err := strconv.Atoi(holder[strings.LastIndexByte(holder, '-')+1:])
	if err != nil || pid <= 1 {
		return nil
	}
	pgid, _ := syscall.Getpgid(pid)
	// Chrome replaces its arguments by a single one with spaces.
	ended, err := endProcess(pid, func(args []string) bool {
		return strings.Contains(" "+strings.Join(args, " ")+" ", " "+profileArgument+profile+" ")
	})
	if err != nil {
		return err
	}
	if ended && pgid == pid {
		syscall.Kill(-pgid, syscall.SIGKILL)
		if !waitForGroup(pgid) {
			return fmt.Errorf("process group %d does not end", pgid)
		}
	}
	if !ended && syscall.Kill(pid, 0) != syscall.ESRCH {
		return nil // another program that got the number later
	}
	// A lock that names an earlier name of the computer would stop the browser
	// with a question.
	for _, name := range []string{"SingletonLock", "SingletonCookie", "SingletonSocket"} {
		if err := os.Remove(filepath.Join(profile, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
