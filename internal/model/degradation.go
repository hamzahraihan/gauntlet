package model

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Degradation is recorded as two independent facts, never collapsed into one
// flag. A real worktree with no confinement and a bare checkout with no
// confinement are different risks.

type WorkspaceKind string

const (
	WorkspaceAntakarsa   WorkspaceKind = "antakarsa"
	WorkspaceGitWorktree WorkspaceKind = "git-worktree"
)

type SandboxKind string

const (
	SandboxAgentbox SandboxKind = "agentbox"
	SandboxNone     SandboxKind = "none"
)

// TraceExportKind is the recorded outcome of exporting one run's spans over
// OTLP/HTTP. It is a run-level fact only: export runs through one
// process-wide batcher flushed once per run, so there is no per-trial
// attempt to record. The empty value means the manifest predates the field.
// No failure detail is recorded alongside it: exporter errors can embed the
// endpoint (and any userinfo in it), so only the outcome is persisted and
// the raw error stays on stderr.
type TraceExportKind string

const (
	TraceExportOK       TraceExportKind = "ok"
	TraceExportFailed   TraceExportKind = "failed"
	TraceExportDisabled TraceExportKind = "disabled"
)

// SandboxNet is the network mode passed to agentbox as --net. It is a
// separate fact from SandboxKind: agentbox with no network and agentbox with
// unrestricted network are confined very differently. The empty value means
// "not applicable" (no sandbox, or a manifest written before this field
// existed); agentbox itself defaults to off.
type SandboxNet string

const (
	SandboxNetOff     SandboxNet = "off"
	SandboxNetOn      SandboxNet = "on"
	SandboxNetInstall SandboxNet = "install"
	SandboxNetProxy   SandboxNet = "proxy"
)

// Valid reports whether n is a mode agentbox accepts, or empty (unset).
func (n SandboxNet) Valid() bool {
	switch n {
	case "", SandboxNetOff, SandboxNetOn, SandboxNetInstall, SandboxNetProxy:
		return true
	}
	return false
}

// FormatBytes renders a byte count the way a run option was written, so a
// manifest, a report header and a compare warning all name the same budget
// with the same text. It is display only: the stored value stays exact bytes.
// The largest unit that fits is used, whole when possible and one decimal
// otherwise, so 1536MiB reads as 1.5GiB rather than 1536MiB.
func FormatBytes(n int64) string {
	units := []struct {
		suffix string
		factor int64
	}{
		{"GiB", 1 << 30},
		{"MiB", 1 << 20},
		{"KiB", 1 << 10},
	}
	for _, u := range units {
		if n < u.factor {
			continue
		}
		if n%u.factor == 0 {
			return fmt.Sprintf("%d%s", n/u.factor, u.suffix)
		}
		return fmt.Sprintf("%.1f%s", float64(n)/float64(u.factor), u.suffix)
	}
	return fmt.Sprintf("%dB", n)
}

// ParseBytes reads a byte size such as 48GiB, 512MiB, 1024KiB or a plain
// number of bytes, and returns the exact byte count. Only whole units are
// accepted: a memory budget with a fraction is a mistake worth surfacing, not
// a value worth silently rounding.
func ParseBytes(s string) (int64, error) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0, errors.New("empty size")
	}
	multiplier := int64(1)
	for _, unit := range []struct {
		suffix string
		factor int64
	}{
		{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10},
		{"GB", 1_000_000_000}, {"MB", 1_000_000}, {"KB", 1_000}, {"B", 1},
	} {
		if len(t) > len(unit.suffix) && strings.EqualFold(t[len(t)-len(unit.suffix):], unit.suffix) {
			multiplier = unit.factor
			t = strings.TrimSpace(t[:len(t)-len(unit.suffix)])
			break
		}
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("size %q is not a whole number of bytes", s)
	}
	if n < 0 {
		return 0, fmt.Errorf("size %q is negative", s)
	}
	if n > math.MaxInt64/multiplier {
		return 0, fmt.Errorf("size %q is too large", s)
	}
	return n * multiplier, nil
}

// Violation is a safety event reported by a sandbox. It is data, not a verdict:
// agentbox's denial feed is incomplete, so a trial only fails under --strict.
type Violation struct {
	Kind      string
	Path      string
	Operation string
	Raw       string
}
