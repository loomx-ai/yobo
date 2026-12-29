package process

import (
	"os/exec"
	"syscall"
)

func Manage(cmd *exec.Cmd) *Command {
	managed := &Command{Cmd: cmd}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	managed.configure()
	if cmd.Cancel != nil {
		cmd.Cancel = managed.Kill
	}
	return managed
}
