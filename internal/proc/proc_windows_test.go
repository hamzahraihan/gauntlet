//go:build windows

package proc

import (
	"os/exec"
	"syscall"
)

// detachProcess puts cmd in its own process group. The regression test's holder
// exits only after the process that started it, so the tree kill cannot reach
// it by parent PID.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// detachWriter puts the writer in its own process group too: taskkill /T could
// not reach it once its parent exited, while the job object still does.
func detachWriter(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}
