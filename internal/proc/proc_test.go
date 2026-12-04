package proc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The helper re-executes this test binary as a controllable child process, so
// the tests exercise real process behaviour without depending on platform
// utilities like timeout(1) or ping.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER") != "1" {
		return
	}
	switch os.Getenv("HELPER_MODE") {
	case "sleep":
		time.Sleep(30 * time.Second)
	case "fail":
		fmt.Fprint(os.Stderr, "boom")
		os.Exit(3)
	default:
		fmt.Fprint(os.Stdout, "hello from helper")
		os.Exit(0)
	}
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
