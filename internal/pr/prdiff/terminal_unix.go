//go:build !windows

package prdiff

import (
	"os/exec"
	"syscall"
)

// detachTerminal runs git in a session of its own, with no controlling
// terminal for an ssh prompt to reach, and cancels it by killing that whole
// group, so an ssh git started is not left reading the manager's keys.
func detachTerminal(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
