package proc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	// holderMax bounds the detached pipe holder's life so a failing run still
	// ends; the test releases it as soon as Run returns.
	holderMax = 10 * time.Second
	// waitBound leaves room for the timeout plus the wait delay on a slow
	// machine while staying well under holderMax.
	waitBound = 6 * time.Second
	// writerMax bounds the descendant writer's life so a failing run still
	// ends instead of leaving a process behind forever.
	writerMax = 5 * time.Second
)

// The helper re-executes this test binary as a controllable child process, so
// the tests exercise real process behaviour without depending on platform
// utilities like timeout(1) or ping.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER") != "1" {
		return
	}
	if os.Getenv("HOLDER_HELPER") == "1" {
		// Hold the inherited stdout pipe open like a daemonized descendant,
		// until the test releases us or the safety deadline passes.
		release := os.Getenv("HOLDER_RELEASE_FILE")
		deadline := time.Now().Add(holderMax)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(release); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if done := os.Getenv("HOLDER_DONE_FILE"); done != "" {
			_ = os.WriteFile(done, nil, 0o600)
		}
		return
	}
	if os.Getenv("WRITER_HELPER") == "1" {
		// Keep appending one byte at a time so the parent can tell from the
		// file size whether this process is still alive.
		f, err := os.OpenFile(os.Getenv("WRITER_COUNTER"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			os.Exit(2)
		}
		defer f.Close()
		deadline := time.Now().Add(writerMax)
		for time.Now().Before(deadline) {
			if _, err := f.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		return
	}
	switch os.Getenv("HELPER_MODE") {
	case "sleep":
		time.Sleep(30 * time.Second)
	case "fail":
		fmt.Fprint(os.Stderr, "boom")
		os.Exit(3)
	case "detach":
		if err := startDetachedPipeHolder(); err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	case "spawn-writer":
		if err := startWriter(); err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	default:
		fmt.Fprint(os.Stdout, "hello from helper")
		os.Exit(0)
	}
}

// startDetachedPipeHolder re-executes this test binary as a descendant that
// inherits the helper's stdout and outlives it, the way a daemon escapes a
// process-tree kill.
func startDetachedPipeHolder() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	holder := exec.Command(exe, "-test.run=TestHelperProcess")
	holder.Env = append(os.Environ(), "HOLDER_HELPER=1")
	holder.Stdout = os.Stdout
	// Do not pin the caller's working directory: on Windows a live process's
	// cwd blocks its removal.
	holder.Dir = os.TempDir()
	detachProcess(holder)
	return holder.Start()
}

// startWriter re-executes this test binary as a descendant that keeps
// appending to a file after the helper exits. It waits until the writer is
// running, so Run can only return after the descendant already existed.
func startWriter() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	counter := os.Getenv("WRITER_COUNTER")
	writer := exec.Command(exe, "-test.run=TestHelperProcess")
	writer.Env = append(os.Environ(), "GO_WANT_HELPER=1", "WRITER_HELPER=1")
	writer.Dir = os.TempDir()
	detachWriter(writer)
	if err := writer.Start(); err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(counter); err == nil {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("writer did not start")
}

func helperCommand(t *testing.T, mode string) (string, []string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return `"` + exe + `" -test.run=TestHelperProcess`, []string{"GO_WANT_HELPER=1", "HELPER_MODE=" + mode}
}

func TestRunCapturesSuccess(t *testing.T) {
	command, env := helperCommand(t, "ok")
	res, err := Run(context.Background(), Spec{Command: command, Dir: t.TempDir(), Env: env, Timeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d", res.ExitCode)
	}
	if !strings.Contains(res.Stdout, "hello from helper") {
		t.Errorf("Stdout = %q", res.Stdout)
	}
	if res.TimedOut {
		t.Error("TimedOut = true")
	}
}

func TestNonzeroExitIsAResultNotAnError(t *testing.T) {
	command, env := helperCommand(t, "fail")
	res, err := Run(context.Background(), Spec{Command: command, Dir: t.TempDir(), Env: env, Timeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("Run returned an error for a nonzero exit: %v", err)
	}
	if res.ExitCode != 3 {
		t.Errorf("ExitCode = %d, want 3", res.ExitCode)
	}
	if !strings.Contains(res.Stderr, "boom") {
		t.Errorf("Stderr = %q", res.Stderr)
	}
}

func TestTimeoutKillsTheProcess(t *testing.T) {
	command, env := helperCommand(t, "sleep")
	start := time.Now()
	res, err := Run(context.Background(), Spec{Command: command, Dir: t.TempDir(), Env: env, Timeout: 500 * time.Millisecond})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.TimedOut {
		t.Fatal("TimedOut = false, want true")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("timeout took %s; the process tree was probably not killed", elapsed)
	}
	if res.ExitCode != -1 {
		t.Errorf("ExitCode = %d, want -1 for a killed process", res.ExitCode)
	}
}

// A detached descendant that inherited stdout must not keep Run past its
// timeout: once the shell is gone, the parent's output copies are closed when
// the wait delay expires instead of waiting for the descendant.
func TestTimeoutIsNotHeldByDetachedPipeHolder(t *testing.T) {
	dir := t.TempDir()
	release := filepath.Join(dir, "release")
	done := filepath.Join(dir, "done")
	t.Cleanup(func() {
		_ = os.WriteFile(release, nil, 0o600)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(done); err == nil {
				// The holder writes done just before exiting; give the process
				// a moment to actually terminate.
				time.Sleep(100 * time.Millisecond)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	command, env := helperCommand(t, "detach")
	env = append(env, "HOLDER_RELEASE_FILE="+release, "HOLDER_DONE_FILE="+done)

	start := time.Now()
	res, err := Run(context.Background(), Spec{Command: command, Dir: dir, Env: env, Timeout: time.Second})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.TimedOut {
		t.Fatal("TimedOut = false, want true")
	}
	if elapsed > waitBound {
		t.Fatalf("Run took %s; a detached pipe holder must not outlive the timeout by more than the wait delay", elapsed)
	}
}

// A command that exits normally must not leave descendants behind: Run
// terminates the process tree before returning, so nothing keeps writing to
// the caller's checkout after it. The finding's evidence was on Windows, where
// a grandchild whose parent exited escapes a taskkill tree; the job object
// still reaps it.
func TestRunReapsLeftoverDescendants(t *testing.T) {
	dir := t.TempDir()
	counter := filepath.Join(dir, "counter")
	command, env := helperCommand(t, "spawn-writer")
	env = append(env, "WRITER_COUNTER="+counter)

	res, err := Run(context.Background(), Spec{Command: command, Dir: dir, Env: env, Timeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 || res.TimedOut {
		t.Fatalf("Run = %+v, want a normal exit", res)
	}

	// The writer appends every 20ms. Let a write that was in flight when it
	// was killed land, then require the file to stay unchanged.
	time.Sleep(100 * time.Millisecond)
	before := fileSize(t, counter)
	if before == 0 {
		t.Fatal("descendant never wrote; the fixture did not start it")
	}
	time.Sleep(300 * time.Millisecond)
	if after := fileSize(t, counter); after != before {
		t.Fatalf("descendant still running after Run returned: %d -> %d bytes", before, after)
	}
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Size()
}

// A profile template typically starts with a quoted path and may quote
// arguments later. cmd.exe used to split `-test.run=x` when such a command was
// passed through /c without an extra wrapping quote.
func TestQuotedExecutableWithQuotedArgument(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(t.TempDir(), "prompt.txt")
	if err := os.WriteFile(prompt, []byte("fix it"), 0o600); err != nil {
		t.Fatal(err)
	}
	command := `"` + exe + `" -test.run=TestHelperProcess "` + prompt + `"`
	res, err := Run(context.Background(), Spec{
		Command: command,
		Dir:     t.TempDir(),
		Env:     []string{"GO_WANT_HELPER=1", "HELPER_MODE=ok"},
		Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "hello from helper") {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", res.ExitCode, res.Stdout, res.Stderr)
	}
}

func TestShellOperatorsInsideQuotedCommand(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cmd.exe quoting rule")
	}
	dir := t.TempDir()
	res, err := Run(context.Background(), Spec{Command: `echo hi > out.txt`, Dir: dir, Timeout: 30 * time.Second})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "out.txt"))
	if err != nil || !strings.Contains(string(body), "hi") {
		t.Fatalf("redirection did not run: %q, %v", body, err)
	}
}

func TestEmptyCommandIsAnError(t *testing.T) {
	if _, err := Run(context.Background(), Spec{Command: "   ", Dir: t.TempDir()}); err == nil {
		t.Fatal("Run accepted an empty command")
	}
}

func TestCappedBufferTruncates(t *testing.T) {
	b := &cappedBuffer{max: 10}
	n, err := b.Write([]byte("0123456789abc"))
	if err != nil || n != 13 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if got := b.String(); got != "0123456789" {
		t.Errorf("String = %q", got)
	}
	if !b.truncated {
		t.Error("truncated = false")
	}
}
