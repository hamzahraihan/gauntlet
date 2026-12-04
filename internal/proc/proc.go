// Package proc runs one shell command with a hard timeout and capped output.
// Commands are strings on purpose: a task's success command and a profile's
// launch line are both authored by a human, and reimplementing shell parsing
// would be a worse contract than the platform shell itself.
package proc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// MaxOutputBytes caps each captured stream. Beyond it the log is truncated and
// flagged; a runaway agent cannot exhaust the run directory.
const MaxOutputBytes = 1 << 20

// Spec is one command to run.
type Spec struct {
	Command string
	Dir     string
	Timeout time.Duration
	Env     []string // appended to the inherited environment
}

// Result is what a command did. A nonzero exit is a result, not an error.
type Result struct {
	ExitCode  int
	TimedOut  bool
	Stdout    string
	Stderr    string
	Truncated bool
	Duration  time.Duration
}

// Run executes the command through the platform shell.
func Run(ctx context.Context, spec Spec) (Result, error) {
	if strings.TrimSpace(spec.Command) == "" {
		return Result{ExitCode: -1}, errors.New("empty command")
	}
	return runCmd(ctx, spec, newShell(spec.Command))
}

// RunArgv executes a program without a shell, with the same timeout, output
// cap and process-tree kill as Run. Wrappers such as agentbox need to pass a
// command as argv rather than as a shell string.
func RunArgv(ctx context.Context, spec Spec, argv []string) (Result, error) {
	if len(argv) == 0 {
		return Result{ExitCode: -1}, errors.New("empty argv")
	}
	return runCmd(ctx, spec, exec.Command(argv[0], argv[1:]...))
}

func runCmd(ctx context.Context, spec Spec, cmd *exec.Cmd) (Result, error) {
	res := Result{ExitCode: -1}
	cmd.Dir = spec.Dir
	if len(spec.Env) > 0 {
		cmd.Env = append(os.Environ(), spec.Env...)
	}

	stdout := &cappedBuffer{max: MaxOutputBytes}
	stderr := &cappedBuffer{max: MaxOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	prepare(cmd)

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return res, err
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var deadline <-chan time.Time
	if spec.Timeout > 0 {
		timer := time.NewTimer(spec.Timeout)
		defer timer.Stop()
		deadline = timer.C
	}

	var waitErr error
	select {
	case waitErr = <-done:
	case <-deadline:
		killTree(cmd.Process.Pid)
		waitErr = <-done
		res.TimedOut = true
	case <-ctx.Done():
		killTree(cmd.Process.Pid)
		<-done
		res.Duration = time.Since(start)
		return res, ctx.Err()
	}

	res.Duration = time.Since(start)
	res.Stdout = stdout.String()
	res.Stderr = stderr.String()
	res.Truncated = stdout.truncated || stderr.truncated
	if !res.TimedOut {
		res.ExitCode = exitCode(waitErr)
	}
	return res, nil
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

// cappedBuffer keeps at most max bytes and remembers that it dropped some.
type cappedBuffer struct {
	mu        sync.Mutex
	buf       []byte
	max       int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := b.max - len(b.buf)
	if room <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > room {
		b.buf = append(b.buf, p[:room]...)
		b.truncated = true
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
