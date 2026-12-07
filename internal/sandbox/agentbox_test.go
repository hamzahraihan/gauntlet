package sandbox

import (
	"strings"
	"testing"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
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
	want := []string{"agentbox-test", "run", "--project", "/tmp/x", "--json", "--net", "off", "--timeout", "5", "--", "/bin/sh", "-c", "true"}
	if strings.Join(argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q, want %q", argv, want)
	}
}

func TestAgentboxArgvPassesNetMode(t *testing.T) {
	for _, mode := range []model.SandboxNet{
		model.SandboxNetOff, model.SandboxNetOn, model.SandboxNetInstall, model.SandboxNetProxy,
	} {
		r := agentboxRunner{bin: "agentbox-test", net: mode}
		argv := r.argv(proc.Spec{Command: "true", Dir: "/tmp/x"})
		want := []string{"agentbox-test", "run", "--project", "/tmp/x", "--json", "--net", string(mode), "--", "/bin/sh", "-c", "true"}
		if strings.Join(argv, "\x00") != strings.Join(want, "\x00") {
			t.Errorf("mode %s: argv = %q, want %q", mode, argv, want)
		}
		if got := r.Network(); got != mode {
			t.Errorf("mode %s: Network() = %s", mode, got)
		}
	}
}

// An unrecognised mode must fail closed to off, never reach agentbox as-is.
func TestAgentboxArgvPassesMemoryBudget(t *testing.T) {
	r := AgentboxWithLimits(model.SandboxNetProxy, 48*(1<<30)).(agentboxRunner)
	argv := r.argv(proc.Spec{Command: "true", Dir: "/tmp/x", Timeout: 5 * time.Second})
	want := []string{"agentbox", "run", "--project", "/tmp/x", "--json", "--net", "proxy",
		"--memory-limit", "51539607552", "--timeout", "5", "--", "/bin/sh", "-c", "true"}
	if strings.Join(argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q, want %q", argv, want)
	}
	if got := r.MemoryBytes(); got != 48*(1<<30) {
		t.Errorf("MemoryBytes() = %d", got)
	}
}

// No budget means no flag at all: agentbox's own default must stay in force,
// and the argv shape for a default run must not change.
func TestAgentboxArgvOmitsMemoryBudgetByDefault(t *testing.T) {
	for _, r := range []Runner{
		Agentbox(),
		AgentboxWithNet(model.SandboxNetProxy),
		AgentboxWithLimits(model.SandboxNetOff, 0),
		AgentboxWithLimits(model.SandboxNetOff, -1),
	} {
		a := r.(agentboxRunner)
		argv := a.argv(proc.Spec{Command: "true", Dir: "/tmp/x"})
		if strings.Contains(strings.Join(argv, " "), "--memory-limit") {
			t.Errorf("%T argv carried a budget: %q", r, argv)
		}
		if got := a.MemoryBytes(); got != 0 {
			t.Errorf("MemoryBytes() = %d, want 0", got)
		}
	}
}

func TestAgentboxWithNetFailsClosed(t *testing.T) {
	for _, mode := range []model.SandboxNet{"", "unrestricted", "ON"} {
		r, ok := AgentboxWithNet(mode).(agentboxRunner)
		if !ok {
			t.Fatalf("AgentboxWithNet(%q) is %T, want agentboxRunner", mode, AgentboxWithNet(mode))
		}
		if got := r.Network(); got != model.SandboxNetOff {
			t.Errorf("AgentboxWithNet(%q).Network() = %s, want off", mode, got)
		}
		argv := r.argv(proc.Spec{Command: "true", Dir: "/tmp/x"})
		if !strings.Contains(strings.Join(argv, " "), "--net off") {
			t.Errorf("AgentboxWithNet(%q) argv = %q, want --net off", mode, argv)
		}
	}
	if got := Agentbox().Network(); got != model.SandboxNetOff {
		t.Errorf("Agentbox().Network() = %s, want off", got)
	}
	if got := None().Network(); got != "" {
		t.Errorf("None().Network() = %q, want empty", got)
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
