//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
)

// detachProcess starts cmd in a new session so the process-group kill cannot
// reach it.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
