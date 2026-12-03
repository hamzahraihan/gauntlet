//go:build windows

package proc

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// newShell builds cmd.exe with an explicit raw command line. Passing the
// command as an argv element would make os/exec escape its quotes the way C
// runtimes expect, which cmd.exe does not, so a template containing a quoted
// path such as "{{prompt_file}}" would fail to start.
func newShell(command string) *exec.Cmd {
	comspec := os.Getenv("ComSpec")
	if comspec == "" {
		comspec = "cmd.exe"
	}
	cmd := exec.Command(comspec, "/c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + comspec + `" /c ` + command}
	return cmd
}

func prepare(cmd *exec.Cmd) {}

// killTree kills the shell and everything it started. Killing only cmd.exe
// would leave a test binary or an agent's child process running with the
// trial's checkout still open.
func killTree(pid int) {
	killer := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	_ = killer.Run()
}
