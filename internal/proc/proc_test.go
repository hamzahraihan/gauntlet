package proc

import (
	"context"
	"fmt"
	"os"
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
