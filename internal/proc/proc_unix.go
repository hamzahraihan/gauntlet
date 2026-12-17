//go:build !windows

package proc

import (
	"context"
	"os/exec"
	"syscall"
)

func newShell(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "/bin/sh", "-c", command)
}

func prepare(cmd *exec.Cmd) {
	// A new process group lets the timeout kill the whole tree, not just the
	// shell that started it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killTree(pid int) {
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}
