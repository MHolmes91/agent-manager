//go:build windows

package prdiff

import (
	"os/exec"
	"strconv"
)

// detachTerminal has no session to leave on Windows, where git reads no
// controlling tty; it cancels git by killing it and every process under it,
// so an ssh git started is not left holding the connection.
func detachTerminal(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		return exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	}
}
