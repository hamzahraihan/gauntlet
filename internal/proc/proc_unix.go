//go:build !windows

package proc

import (
	"context"
	"os"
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

// reapGuard remembers the shell's process group. The group id is the shell's
// pid because prepare put it in a group of its own.
type reapGuard struct {
	pid int
}

func newReapGuard() *reapGuard { return &reapGuard{} }

func (g *reapGuard) attach(p *os.Process) {
	if p != nil {
		g.pid = p.Pid
	}
}

// reap kills what is left of the shell's process group. The group outlives its
// leader while any member does, so kill(-pid) still reaches remaining members
// after the shell was reaped. A descendant that called setsid left the group
// and is not reachable this way.
func (g *reapGuard) reap() {
	if g.pid > 0 {
		killTree(g.pid)
	}
}

func (g *reapGuard) close() {}
