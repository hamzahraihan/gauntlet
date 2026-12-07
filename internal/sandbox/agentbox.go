package sandbox

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/proc"
)

// Agentbox confines the agent with bubblewrap and Landlock. It is Linux-only
// (WSL2 is the development target), so on any other platform Available is
// false and the caller records sandbox: none.
func Agentbox() Runner { return AgentboxWithNet(model.SandboxNetOff) }

// AgentboxWithNet is Agentbox with an explicit network mode (see ADR 0006).
// An empty or unrecognised mode fails closed to off: opening the network is
// never a fallback. Callers that take the mode from a user still validate it
// first so a typo is a clean error, not a silently offline agent.
func AgentboxWithNet(net model.SandboxNet) Runner {
	return AgentboxWithLimits(net, 0)
}

// AgentboxWithLimits is AgentboxWithNet plus a per-Run memory budget in bytes.
// Zero means no budget is passed and agentbox's own default applies, which is
// deliberately not the same statement as "unlimited".
//
// The budget has to be passed by Gauntlet rather than left to the host config
// because agentbox's default counts summed virtual size, not resident memory:
// bun, and so opencode, reserves ~18 GiB of address space for a trivial run and
// is killed as budget_exceeded under the 2 GiB default. See ADR 0008.
func AgentboxWithLimits(net model.SandboxNet, memoryBytes int64) Runner {
	if !net.Valid() || net == "" {
		net = model.SandboxNetOff
	}
	if memoryBytes < 0 {
		memoryBytes = 0
	}
	return agentboxRunner{bin: "agentbox", net: net, memoryBytes: memoryBytes}
}

type agentboxRunner struct {
	bin         string
	net         model.SandboxNet
	memoryBytes int64
}

func (agentboxRunner) Kind() model.SandboxKind { return model.SandboxAgentbox }

// MemoryBytes reports the budget argv will pass, 0 meaning "nothing passed".
func (r agentboxRunner) MemoryBytes() int64 {
	if r.memoryBytes < 0 {
		return 0
	}
	return r.memoryBytes
}

// Network reports the mode argv will pass. A runner built by hand in tests
// may leave net empty, which means off, agentbox's own default.
func (r agentboxRunner) Network() model.SandboxNet {
	if !r.net.Valid() || r.net == "" {
		return model.SandboxNetOff
	}
	return r.net
}

func (r agentboxRunner) Available(ctx context.Context) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	_, err := exec.LookPath(r.bin)
	return err == nil
}

func (r agentboxRunner) Run(ctx context.Context, spec proc.Spec) (Result, error) {
	if strings.TrimSpace(spec.Command) == "" {
		return Result{Result: proc.Result{ExitCode: -1}}, errors.New("empty command")
	}

	args := r.argv(spec)

	runSpec := spec
	if spec.Timeout > 0 {
		runSpec.Timeout += 10 * time.Second
	}
	res, err := proc.RunArgv(ctx, runSpec, args)
	if err != nil {
		return Result{Result: res}, err
	}

	parsed, err := parseAgentbox(res.Stdout, res.ExitCode, res.TimedOut)
	if err != nil {
		return Result{Result: res}, err
	}
	return Result{
		Result: proc.Result{
			ExitCode:  parsed.ExitCode,
			TimedOut:  parsed.TimedOut,
			Stdout:    parsed.Stdout,
			Stderr:    parsed.Stderr,
			Truncated: res.Truncated,
			Duration:  res.Duration,
		},
		Violations:  parsed.Violations,
		Limits:      parsed.Limits,
		SetupFailed: parsed.SetupFailed,
	}, nil
}

// argv is the full agentbox invocation. argv[0] is the binary itself, because
// RunArgv executes it directly rather than through a shell.
func (r agentboxRunner) argv(spec proc.Spec) []string {
	// --net is always explicit, off included, so the recorded mode is the
	// mode that ran even if agentbox's own default ever changes.
	args := []string{r.bin, "run", "--project", spec.Dir, "--json", "--net", string(r.Network())}
	if r.memoryBytes > 0 {
		// Always a CLI flag, never a host config edit: an override on the
		// command line applies whatever the machine's config says.
		args = append(args, "--memory-limit", strconv.FormatInt(r.memoryBytes, 10))
	}
	if spec.Timeout > 0 {
		// Let agentbox enforce the wall clock so it can report timed_out in its
		// own event stream; our kill is a backstop only.
		args = append(args, "--timeout", strconv.Itoa(int(math.Ceil(spec.Timeout.Seconds()))))
	}
	return append(args, "--", "/bin/sh", "-c", spec.Command)
}

type agentboxEvent struct {
	Version  int    `json:"version"`
	Type     string `json:"type"`
	Text     string `json:"text"`
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	Code     *int   `json:"code"`
	TimedOut bool   `json:"timed_out"`
}

type parsedAgentbox struct {
	Stdout, Stderr string
	ExitCode       int
	TimedOut       bool
	Limits         []string
	Violations     []model.Violation
	SetupFailed    bool
}

// parseAgentbox turns agentbox's JSONL event stream into the child's own output
// plus the facts Gauntlet records. Unknown versions are rejected: agentbox's
// v1 contract is additive-only, so a future version must be handled, not
// silently misread.
func parseAgentbox(raw string, fallbackExit int, fallbackTimedOut bool) (parsedAgentbox, error) {
	p := parsedAgentbox{ExitCode: fallbackExit, TimedOut: fallbackTimedOut}

	var stdout, stderr strings.Builder
	sawEvent := false
	sawExited := false

	scanner := bufio.NewScanner(strings.NewReader(raw))
	scanner.Buffer(make([]byte, 64*1024), 2*proc.MaxOutputBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev agentboxEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			// A truncated final line is expected when output was capped; attach
			// anything else to stderr so it is visible in the trial log.
			stderr.WriteString(line + "\n")
			continue
		}
		sawEvent = true
		if ev.Version != 1 {
			return p, fmt.Errorf("sandbox: unsupported agentbox event version %d", ev.Version)
		}
		switch ev.Type {
		case "stdout":
			stdout.WriteString(ev.Text)
		case "stderr":
			stderr.WriteString(ev.Text)
		case "denied":
			p.Violations = append(p.Violations, model.Violation{
				Kind:      ev.Kind,
				Path:      ev.Path,
				Operation: "denied",
				Raw:       line,
			})
		case "limit_hit":
			p.Limits = append(p.Limits, ev.Kind)
			p.Violations = append(p.Violations, model.Violation{
				Kind:      ev.Kind,
				Operation: "limit_hit",
				Raw:       line,
			})
		case "exited":
			sawExited = true
			p.TimedOut = ev.TimedOut
			if ev.Code != nil {
				p.ExitCode = *ev.Code
			} else {
				p.ExitCode = -1
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return p, fmt.Errorf("sandbox: read agentbox events: %w", err)
	}

	p.Stdout = stdout.String()
	p.Stderr = stderr.String()
	if !sawEvent {
		// Defensive: if the stream was not JSONL at all, keep the raw output so
		// a trial log is never empty for no reason.
		p.Stdout = raw
	}
	if !sawExited {
		// Exit 125 is agentbox's own setup/policy failure: the child never ran,
		// so this is provisioning, not the agent's fault.
		p.SetupFailed = fallbackExit == 125
	}
	return p, nil
}
