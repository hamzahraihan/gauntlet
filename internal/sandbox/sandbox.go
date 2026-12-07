// Package sandbox wraps the command that runs an agent. Confinement is a
// recorded fact, not a pass/fail verdict: violations are data and only fail a
// trial under --strict, because agentbox's denial feed is incomplete.
package sandbox

import (
	"context"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/proc"
)

type Runner interface {
	Kind() model.SandboxKind
	// Network is the sandbox network mode for the run: agentbox's --net
	// value, or empty when no sandbox applies one (sandbox: none runs the
	// agent on the host network, which no mode here describes).
	Network() model.SandboxNet
	// MemoryBytes is the per-Run memory budget passed to the sandbox, or 0
	// when none is passed and the sandbox's own default applies.
	MemoryBytes() int64
	Available(ctx context.Context) bool
	Run(ctx context.Context, spec proc.Spec) (Result, error)
}

type Result struct {
	proc.Result
	Violations []model.Violation
	// Limits are agentbox resource-limit kinds; each also appears as a
	// violation. A limit hit means budget_exceeded, not failed.
	Limits []string
	// SetupFailed means the sandbox itself could not start the child (policy,
	// missing bubblewrap, unmountable view): provisioning, so not_run.
	SetupFailed bool
}

// None runs the agent unconfined. This is a degraded mode, visible in every
// report and rejected by --require-sandbox.
func None() Runner { return noneRunner{} }

type noneRunner struct{}

func (noneRunner) Kind() model.SandboxKind { return model.SandboxNone }

func (noneRunner) Network() model.SandboxNet { return "" }

func (noneRunner) MemoryBytes() int64 { return 0 }

func (noneRunner) Available(ctx context.Context) bool { return true }

func (noneRunner) Run(ctx context.Context, spec proc.Spec) (Result, error) {
	res, err := proc.Run(ctx, spec)
	return Result{Result: res}, err
}
