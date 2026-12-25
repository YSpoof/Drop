package window

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// goneLimit is the longest wait for the killed processes of a job to disappear.
const goneLimit = time.Second

// process is a browser process in a job object, together with everything that it
// starts. The system ends the job when Drop dies, because Drop has its only
// handle. The goroutine in run waits for the end of the browser and ends what it
// left behind.
type process struct {
	pid int
	// exited is closed when the browser ended and what it left behind is
	// ended too.
	exited chan struct{}
	state  *os.ProcessState // how the browser ended, valid once exited is closed

	mu  sync.Mutex
	job windows.Handle // 0 once it is closed
}

// startProcess starts the browser. It returns the ends of the DevTools pipe that
// Drop reads from and writes to. An earlier run leaves nothing on the profile,
// because its job ended with it.
func startProcess(path, _ string, args []string) (p *process, from, to *os.File, err error) {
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

	p, err = startInJob(path, args, browserIn, browserOut, from, to)
	if err != nil {
		from.Close()
		to.Close()
		return nil, nil, nil, err
	}
	return p, from, to, nil
}

func startInJob(path string, args []string, browserIn, browserOut, from, to *os.File) (*process, error) {
	// The browser inherits its two ends and no others.
	in, out := browserIn.Fd(), browserOut.Fd()
	for handle, inherit := range map[uintptr]uint32{
		in: windows.HANDLE_FLAG_INHERIT, out: windows.HANDLE_FLAG_INHERIT, from.Fd(): 0, to.Fd(): 0,
	} {
		if err := windows.SetHandleInformation(windows.Handle(handle), windows.HANDLE_FLAG_INHERIT, inherit); err != nil {
			return nil, fmt.Errorf("handles of the pipe: %w", err)
		}
	}
	job, err := newJob()
	if err != nil {
		return nil, fmt.Errorf("job object: %w", err)
	}
	cmd := exec.Command(path, append([]string{fmt.Sprintf("--remote-debugging-io-pipes=%d,%d", in, out)}, args...)...)
	// The browser starts suspended, so that it is in the job before it can start
	// another process.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags:              windows.CREATE_SUSPENDED,
		AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(in), syscall.Handle(out)},
	}
	if err := cmd.Start(); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	if err := adopt(cmd.Process, job); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		windows.CloseHandle(job)
		return nil, err
	}
	p := &process{pid: cmd.Process.Pid, exited: make(chan struct{}), job: job}
	go p.run(cmd)
	return p, nil
}

// run stays until the browser and everything it left behind ended.
func (p *process) run(cmd *exec.Cmd) {
	_ = cmd.Wait() // the state has the exit code
	p.state = cmd.ProcessState
	p.kill()
	waitForJob(p.job)
	p.mu.Lock()
	windows.CloseHandle(p.job)
	p.job = 0
	p.mu.Unlock()
	close(p.exited)
}

// kill ends every process of the job. It does not wait.
func (p *process) kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.job != 0 {
		_ = windows.TerminateJobObject(p.job, 1)
	}
}

// newJob creates a job object that ends its processes when its last handle is
// closed.
func newJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

// adopt puts a suspended process in the job and lets it run.
func adopt(process *os.Process, job windows.Handle) error {
	var assigned error
	err := process.WithHandle(func(handle uintptr) {
		assigned = windows.AssignProcessToJobObject(job, windows.Handle(handle))
	})
	if err = errors.Join(err, assigned); err != nil {
		return fmt.Errorf("assign to the job object: %w", err)
	}
	if err := resume(uint32(process.Pid)); err != nil {
		return fmt.Errorf("resume the browser: %w", err)
	}
	return nil
}

// resume lets the only thread of a suspended process run. Go closes the handle
// of that thread, so it is looked up in the list of all threads.
func resume(pid uint32) error {
	threads, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(threads)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(threads, &entry); err == nil; err = windows.Thread32Next(threads, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(thread)
		_, err = windows.ResumeThread(thread)
		return err
	}
	return err
}

// jobAccounting is JOBOBJECT_BASIC_ACCOUNTING_INFORMATION.
type jobAccounting struct {
	TotalUserTime, TotalKernelTime, ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime int64
	TotalPageFaultCount, TotalProcesses, ActiveProcesses, TotalTerminatedProcesses     uint32
}

// waitForJob waits until no process of a killed job is left.
func waitForJob(job windows.Handle) {
	for end := time.Now().Add(goneLimit); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		var info jobAccounting
		err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
		if err != nil || info.ActiveProcesses == 0 {
			return
		}
	}
}
