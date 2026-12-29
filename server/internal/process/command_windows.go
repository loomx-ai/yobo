package process

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type Command struct {
	*exec.Cmd
	mu     sync.Mutex
	job    windows.Handle
	exited bool
}

func (cmd *Command) configure() {
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW
}

func newJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func resumeMainThread(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(thread)
		previous, err := windows.ResumeThread(thread)
		if err != nil {
			return err
		}
		if previous != 1 {
			return fmt.Errorf("unexpected main thread suspend count %d", previous)
		}
		return nil
	}
	return err
}

func (cmd *Command) Start() error {
	cmd.mu.Lock()
	job, err := newJob()
	if err != nil {
		cmd.Err = fmt.Errorf("create process job: %w", err)
	}
	if err := cmd.Cmd.Start(); err != nil {
		if job != 0 {
			windows.CloseHandle(job)
		}
		cmd.mu.Unlock()
		return err
	}
	cmd.job = job
	var assignErr error
	err = cmd.Process.WithHandle(func(handle uintptr) {
		assignErr = windows.AssignProcessToJobObject(job, windows.Handle(handle))
	})
	if err == nil {
		err = assignErr
	}
	if err == nil {
		err = resumeMainThread(uint32(cmd.Process.Pid))
	}
	cmd.mu.Unlock()
	if err == nil {
		ready := make(chan error, 1)
		go cmd.watchExit(ready)
		err = <-ready
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("start process in job: %w", err)
	}
	return nil
}

func (cmd *Command) watchExit(ready chan<- error) {
	err := cmd.Process.WithHandle(func(handle uintptr) {
		ready <- nil
		if status, err := windows.WaitForSingleObject(windows.Handle(handle), windows.INFINITE); err == nil && status == windows.WAIT_OBJECT_0 {
			_ = cmd.Kill()
		}
	})
	if err != nil {
		ready <- err
	}
}

func (cmd *Command) Kill() error {
	cmd.mu.Lock()
	defer cmd.mu.Unlock()
	if cmd.job == 0 {
		return os.ErrProcessDone
	}
	return windows.TerminateJobObject(cmd.job, 1)
}

func (cmd *Command) Terminate() error { return cmd.Kill() }

func jobEmpty(job windows.Handle) bool {
	var accounting struct {
		TotalUserTime, TotalKernelTime, PeriodUserTime, PeriodKernelTime int64
		PageFaults, TotalProcesses, ActiveProcesses, TerminatedProcesses uint32
	}
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&accounting)), uint32(unsafe.Sizeof(accounting)), nil)
	return err == nil && accounting.ActiveProcesses == 0
}

func (cmd *Command) Wait() error {
	err := cmd.Cmd.Wait()
	cmd.mu.Lock()
	defer cmd.mu.Unlock()
	if cmd.job != 0 {
		_ = windows.TerminateJobObject(cmd.job, 1)
		deadline := time.Now().Add(1500 * time.Millisecond)
		for !jobEmpty(cmd.job) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		cmd.exited = cmd.ProcessState != nil && jobEmpty(cmd.job)
		windows.CloseHandle(cmd.job)
		cmd.job = 0
	}
	return err
}

func (cmd *Command) Exited() bool {
	cmd.mu.Lock()
	defer cmd.mu.Unlock()
	return cmd.exited
}

func (cmd *Command) Run() error {
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Wait()
}

func (cmd *Command) Output() ([]byte, error) {
	if cmd.Stdout != nil {
		return nil, errors.New("exec: Stdout already set")
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	return stdout.Bytes(), err
}
