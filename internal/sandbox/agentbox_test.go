package sandbox

import (
	"strings"
	"testing"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/proc"
)

func TestParseAgentboxRebuildsOutputAndExit(t *testing.T) {
	raw := strings.Join([]string{
		`{"version":1,"type":"started","command":["sh","-c","echo hi"]}`,
		`{"version":1,"type":"stdout","text":"hello\n"}`,
		`{"version":1,"type":"stderr","text":"oops\n"}`,
		`{"version":1,"type":"exited","code":7,"timed_out":false}`,
	}, "\n")

	p, err := parseAgentbox(raw, 7, false)
	if err != nil {
		t.Fatalf("parseAgentbox: %v", err)
	}
	if p.Stdout != "hello\n" || p.Stderr != "oops\n" {
		t.Errorf("output = %q / %q", p.Stdout, p.Stderr)
	}
	if p.ExitCode != 7 || p.TimedOut {
		t.Errorf("exit = %d timedOut = %v", p.ExitCode, p.TimedOut)
	}
}

func TestParseAgentboxTimeoutHasNoExitCode(t *testing.T) {
	raw := `{"version":1,"type":"exited","code":null,"timed_out":true}`
	p, err := parseAgentbox(raw, 124, false)
	if err != nil {
		t.Fatalf("parseAgentbox: %v", err)
	}
	if !p.TimedOut || p.ExitCode != -1 {
		t.Errorf("ExitCode = %d, TimedOut = %v", p.ExitCode, p.TimedOut)
	}
}

func TestParseAgentboxRecordsDenialsAndLimits(t *testing.T) {
	raw := strings.Join([]string{
		`{"version":1,"type":"denied","path":".env","kind":"hidden .env* path","policy_change":"allow_dotenv"}`,
		`{"version":1,"type":"limit_hit","kind":"memory limit"}`,
		`{"version":1,"type":"exited","code":123,"timed_out":false}`,
	}, "\n")

	p, err := parseAgentbox(raw, 123, false)
	if err != nil {
		t.Fatalf("parseAgentbox: %v", err)
	}
	if len(p.Violations) != 2 {
		t.Fatalf("Violations = %+v", p.Violations)
	}
	if p.Violations[0].Path != ".env" || p.Violations[0].Operation != "denied" {
		t.Errorf("denied violation = %+v", p.Violations[0])
	}
	if len(p.Limits) != 1 || p.Limits[0] != "memory limit" {
		t.Errorf("Limits = %v", p.Limits)
	}
}

func TestParseAgentboxRejectsUnknownVersion(t *testing.T) {
	raw := `{"version":2,"type":"exited","code":0,"timed_out":false}`
	if _, err := parseAgentbox(raw, 0, false); err == nil {
		t.Fatal("parseAgentbox accepted version 2")
	}
}

func TestParseAgentboxSetupFailure(t *testing.T) {
	p, err := parseAgentbox("", 125, false)
	if err != nil {
		t.Fatalf("parseAgentbox: %v", err)
	}
	if !p.SetupFailed {
		t.Error("SetupFailed = false, want true for exit 125 with no exited event")
	}
}

func TestParseAgentboxKeepsUnparseableOutput(t *testing.T) {
	p, err := parseAgentbox("not jsonl", 9, false)
	if err != nil {
		t.Fatalf("parseAgentbox: %v", err)
	}
	if p.Stdout != "not jsonl" || p.ExitCode != 9 {
		t.Errorf("Stdout = %q, ExitCode = %d", p.Stdout, p.ExitCode)
	}
}
func TestAgentboxArgvStartsWithBinary(t *testing.T) {
	r := agentboxRunner{bin: "agentbox-test"}
	argv := r.argv(proc.Spec{Command: "true", Dir: "/tmp/x", Timeout: 5 * time.Second})
	want := []string{"agentbox-test", "run", "--project", "/tmp/x", "--json", "--timeout", "5", "--", "/bin/sh", "-c", "true"}
	if strings.Join(argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q, want %q", argv, want)
	}
}

func TestAgentboxArgvOmitsTimeoutWhenZero(t *testing.T) {
	r := agentboxRunner{bin: "agentbox-test"}
	argv := r.argv(proc.Spec{Command: "true", Dir: "/tmp/x"})
	for _, arg := range argv {
		if arg == "--timeout" {
			t.Fatalf("argv = %q, want no --timeout", argv)
		}
	}
}
