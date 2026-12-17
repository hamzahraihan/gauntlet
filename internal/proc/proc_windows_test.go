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
