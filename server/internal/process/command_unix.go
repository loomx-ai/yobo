//go:build unix

package process

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

type Command struct{ *exec.Cmd }

func (cmd *Command) configure() {
	cmd.SysProcAttr.Setpgid = true
}

func (cmd *Command) signal(sig syscall.Signal) error {
	if cmd.Process == nil || cmd.Process.Pid <= 0 {
		return os.ErrProcessDone
	}
	err := syscall.Kill(-cmd.Process.Pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func (cmd *Command) Kill() error      { return cmd.signal(syscall.SIGKILL) }
func (cmd *Command) Terminate() error { return cmd.signal(syscall.SIGTERM) }
func (cmd *Command) Exited() bool {
	return cmd.ProcessState != nil && errors.Is(cmd.signal(0), os.ErrProcessDone)
}

func (cmd *Command) Run() error {
	defer cmd.Kill()
	return cmd.Cmd.Run()
}

func (cmd *Command) Output() ([]byte, error) {
	defer cmd.Kill()
	return cmd.Cmd.Output()
}
