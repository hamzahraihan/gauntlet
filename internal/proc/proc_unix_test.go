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

// detachWriter leaves the writer in the shell's process group on purpose: the
// Unix reap is a process-group kill, so the test proves it reaches a member
// after the group leader was reaped. A setsid descendant is documented as out
// of its reach.
func detachWriter(cmd *exec.Cmd) {}
