package window

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// goneLimit is the longest wait for a killed process to disappear.
const goneLimit = time.Second

// endCrashHandlers ends the crash handlers whose database is inside profile. A
// crash handler leaves the process group and the session of its browser, so
// ending the group misses it.
func endCrashHandlers(profile string) error {
	processes, err := filepath.Glob("/proc/[0-9]*")
	if err != nil {
		return err
	}
	var failed []error
	for _, dir := range processes {
		pid, err := strconv.Atoi(filepath.Base(dir))
		if err != nil {
			continue
		}
		_, err = endProcess(pid, func(args []string) bool { return isCrashHandler(args, profile) })
		failed = append(failed, err)
	}
	return errors.Join(failed...)
}

func isCrashHandler(args []string, profile string) bool {
	return strings.Contains(filepath.Base(args[0]), "crashpad_handler") &&
		slices.ContainsFunc(args[1:], func(arg string) bool {
			return strings.HasPrefix(arg, "--database="+profile+"/")
		})
}

// endProcess kills a process whose arguments match, waits until it is gone, and
// tells whether they matched. FindProcess holds the process by a descriptor
// before the arguments are read, so a number that is used again is never hit.
func endProcess(pid int, match func(args []string) bool) (bool, error) {
	process, err := os.FindProcess(pid)
	if err != nil {
		return false, nil
	}
	defer process.Release()
	line, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || len(line) == 0 {
		return false, nil // it is gone, or a thread of the system
	}
	if !match(strings.Split(strings.TrimSuffix(string(line), "\x00"), "\x00")) {
		return false, nil
	}
	if err := process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return true, fmt.Errorf("end process %d: %w", pid, err)
	}
	if !waitUntil(goneLimit, func() bool { return process.Signal(syscall.Signal(0)) != nil }) {
		return true, fmt.Errorf("process %d does not end", pid)
	}
	return true, nil
}

// waitUntil waits until done reports true, at most for limit.
func waitUntil(limit time.Duration, done func() bool) bool {
	for end := time.Now().Add(limit); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			return false
		}
	}
	return true
}
