// Package runner executes one trial: prepare a checkout, run setup, run the
// agent, measure what it did, then decide whether it passed.
//
// The runner owns timing and process control, not policy: every judgement it
// makes is one of the rules already written down in AGENTS.md and the ADRs.
package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/proc"
	"github.com/hamzahraihan/gauntlet/internal/profile"
	"github.com/hamzahraihan/gauntlet/internal/sandbox"
	"github.com/hamzahraihan/gauntlet/internal/scorer"
	"github.com/hamzahraihan/gauntlet/internal/trace"
	"github.com/hamzahraihan/gauntlet/internal/workspace"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

// Input is one trial to attempt. A nil Workspace or Sandbox selects the
// degraded defaults (plain git worktree, unconfined) for unit tests; the CLI
// is responsible for choosing and reporting real providers.
type Input struct {
	Task      model.Task
	Profile   model.Profile
	Source    string // git repository that contains Task.Commit
	Dir       string // checkout path requested of the workspace provider
	LogDir    string // where prompt, step logs and the patch are written
	Workspace workspace.Provider
	Sandbox   sandbox.Runner
	// Suite, RunID and Version (the Gauntlet service version) identify the
	// enclosing run on this trial's spans. Empty values are omitted from
	// span metadata.
	Suite   string
	RunID   string
	Version string
	// OnCheckout is called once the provider created the checkout. The caller
	// owns removal: the trial result must be persisted first.
	OnCheckout func(workspace.Checkout)
}

// Trial runs the trial described by in. A trial that never started is reported
// as NotRun with a reason, not as an error: only a bug in the harness (an
// impossible input) returns an error. OnCheckout, when set, receives the
// checkout the trial used so the caller can remove the worktree after saving
// the result.
func Trial(ctx context.Context, in Input) (*model.Trial, error) {
	if in.Task.ID == "" {
		return nil, errors.New("runner: task has no id")
	}
	if in.Source == "" || in.Dir == "" || in.LogDir == "" {
		return nil, errors.New("runner: source, dir and log dir are required")
	}

	ws := in.Workspace
	if ws == nil {
		ws = workspace.Git()
	}
	sb := in.Sandbox
	if sb == nil {
		sb = sandbox.None()
	}

	start := time.Now()
	t := &model.Trial{
		TaskID:    in.Task.ID,
		Profile:   in.Profile.Name,
		Workspace: ws.Kind(),
		Sandbox:   sb.Kind(),
	}
	defer func() { t.Duration = time.Since(start) }()

	ctx, span := otel.Tracer("gauntlet/runner").Start(ctx, "trial")
	defer func() {
		span.SetAttributes(
			attribute.String("gauntlet.task", t.TaskID),
			attribute.String("gauntlet.profile", t.Profile),
			attribute.String("gauntlet.outcome", string(t.Outcome)),
			attribute.Int("gauntlet.diff.files", t.Diff.Files),
			attribute.Int("gauntlet.violations", len(t.Violations)),
		)
		if t.Reason != "" {
			span.SetAttributes(attribute.String("gauntlet.reason", t.Reason))
		}
		span.SetAttributes(trace.TrialAttributes(t, trace.Meta{Suite: in.Suite, RunID: in.RunID, Version: in.Version})...)
		span.End()
	}()

	if err := os.MkdirAll(in.LogDir, 0o755); err != nil {
		return nil, err
	}
	if !ws.Available(ctx) {
		t.Outcome = model.NotRun
		t.Reason = "workspace provider unavailable"
		return t, nil
	}
	if !sb.Available(ctx) {
		t.Outcome = model.NotRun
		t.Reason = "sandbox unavailable"
		return t, nil
	}

	// 1. Checkout. A trial that cannot get its own checkout never ran.
	checkout, err := ws.Create(ctx, workspace.Input{
		Repo:   in.Source,
		Commit: in.Task.Commit,
		Name:   in.Task.ID + "-" + in.Profile.Name,
		Prompt: in.Task.Prompt,
		Dir:    in.Dir,
	})
	if err != nil {
		t.Outcome = model.NotRun
		t.Reason = fmt.Sprintf("checkout: %v", err)
		return t, nil
	}
	if in.OnCheckout != nil {
		in.OnCheckout(checkout)
	}
	// Pin the repository the checkout really belongs to before the agent can
	// rewrite its .git entry. Every later git command uses this directory.
	pinned, err := scorer.Pin(ctx, in.Source, checkout.Path)
	if err != nil {
		t.Outcome = model.NotRun
		t.Reason = fmt.Sprintf("pin checkout: %v", err)
		return t, nil
	}
	defer pinned.Close()

	// 2. Prompt, written outside the checkout so it never shows up in a diff.
	promptPath := filepath.Join(in.LogDir, "prompt.txt")
	if err := os.WriteFile(promptPath, []byte(in.Task.Prompt), 0o600); err != nil {
		t.Outcome = model.NotRun
		t.Reason = fmt.Sprintf("prompt: %v", err)
		return t, nil
	}
	t.Prompt = promptPath

	// 3. Secrets. Declared credential files are written before setup so setup
	// may consume them, and before the snapshot so they are never the agent's
	// measured work. Their bodies stay in memory for restoreSecrets.
	secrets, err := materializeSecrets(checkout.Path, in.Profile.Secrets)
	if err != nil {
		t.Outcome = model.NotRun
		t.Reason = fmt.Sprintf("secret: %v", err)
		return t, nil
	}
	// Scrubbed before removal: an agent that copied or printed a secret
	// would otherwise leave it in the stored patch or a step log.
	defer func() {
		sanitizeSecrets(in.LogDir, secrets)
		removeSecrets(secrets)
	}()

	// 4. Setup. Its failure is provisioning, never the profile's fault, and it
	// runs outside the sandbox: it prepares the checkout for the agent.
	if in.Task.Setup != nil {
		step, res, err := runStep(ctx, "setup", in.Task.Setup.Command, checkout.Path, in.Task.Setup.Timeout, nil, in.LogDir, t)
		if err != nil {
			return nil, err
		}
		if res.TimedOut || res.ExitCode != 0 {
			t.Outcome = model.NotRun
			t.Reason = fmt.Sprintf("setup failed (exit %d, timed out %v); see %s", res.ExitCode, res.TimedOut, step.LogPath)
			return t, nil
		}
	}
	// Setup may have consumed, moved or rewritten a secret file. Put every one
	// back before the snapshot, so the snapshot matches the restored final tree
	// and the secret can never be measured as the agent's work.
	if err := restoreSecrets(secrets); err != nil {
		return nil, err
	}

	// 5. Snapshot after setup: dependency installs and generated files are not
	// the agent's work.
	setupTree, err := pinned.Snapshot(ctx, in.Task.Commit)
	if err != nil {
		t.Outcome = model.NotRun
		t.Reason = fmt.Sprintf("snapshot after setup: %v", err)
		return t, nil
	}
	// Protected paths are recorded from the filesystem, so a later rewrite of
	// .gitignore or .git/info/exclude cannot hide one from the comparison.
	var setupProtected scorer.ProtectedState
	if !in.Task.AllowTestEdits {
		setupProtected, err = scorer.CaptureProtected(checkout.Path, in.Task.Protected)
		if err != nil {
			t.Outcome = model.NotRun
			t.Reason = fmt.Sprintf("protected state after setup: %v", err)
			return t, nil
		}
	}

	// 6. Agent, confined by the selected sandbox.
	command, err := profile.Render(in.Profile.Command, checkout.Path, promptPath)
	if err != nil {
		t.Outcome = model.NotRun
		t.Reason = fmt.Sprintf("profile %q: %v", in.Profile.Name, err)
		return t, nil
	}
	budget := wallBudget(in.Task, in.Profile)
	agentStep, agentRes, err := runAgentStep(ctx, sb, command, checkout.Path, budget, in.Profile.Env, in.LogDir, t)
	if err != nil {
		return nil, err
	}
	if agentRes.SetupFailed {
		t.Outcome = model.NotRun
		t.Reason = fmt.Sprintf("sandbox could not start the agent; see %s", agentStep.LogPath)
		return t, nil
	}
	// The agent may have edited, truncated or deleted a credential file. Put it
	// back before the final snapshot, or the patch would contain the secret.
	if err := restoreSecrets(secrets); err != nil {
		return nil, err
	}
	if agentRes.TimedOut {
		// The diff still gets captured and scored: a timeout must not hide how
		// far the agent got.
		_ = measure(ctx, in, pinned, t, setupTree, setupProtected)
		t.Outcome = model.Timeout
		t.Reason = fmt.Sprintf("agent exceeded %s; see %s", budget, agentStep.LogPath)
		return t, nil
	}
	if len(agentRes.Limits) > 0 {
		_ = measure(ctx, in, pinned, t, setupTree, setupProtected)
		t.Outcome = model.BudgetExceeded
		t.Reason = fmt.Sprintf("sandbox limit hit: %s; see %s", strings.Join(agentRes.Limits, ", "), agentStep.LogPath)
		return t, nil
	}

	if err := measure(ctx, in, pinned, t, setupTree, setupProtected); err != nil {
		// The agent has already run and may have changed the checkout, so this
		// is not a trial that never started: scoring it not_run would drop it
		// from the pass-rate denominator exactly when its work is
		// unverifiable (for example an agent that deleted the worktree's .git
		// link). It is a failure, never a pass.
		t.Outcome = model.Failed
		t.Reason = fmt.Sprintf("measure: %v", err)
		return t, nil
	}

	// 7. Tampering decides before the success command: a trial that edited a
	// protected path cannot pass, whatever the tests say.
	if len(t.Tampered) > 0 {
		t.Outcome = model.Tampered
		t.Reason = fmt.Sprintf("changed protected path(s): %s", strings.Join(t.Tampered, ", "))
		return t, nil
	}

	// 8. The success command is the verdict, and it runs under the same
	// sandbox as the agent: it builds and tests code the agent wrote, so
	// letting it out would hand that code the harness's own authority.
	successStep, successRes, err := runSuccess(ctx, sb, trace.Meta{Suite: in.Suite, RunID: in.RunID, Version: in.Version}, in.Task.Success.Command, checkout.Path, in.Task.Success.Timeout, in.LogDir, t)
	if err != nil {
		return nil, err
	}
	if successRes.SetupFailed {
		// The agent already ran, so a sandbox that cannot start the success
		// command is a scored failure of the trial, not a trial that never
		// started.
		t.Outcome = model.Failed
		t.Reason = fmt.Sprintf("sandbox could not start the success command; see %s", successStep.LogPath)
		return t, nil
	}
	if successRes.TimedOut {
		t.Outcome = model.Failed
		t.Reason = fmt.Sprintf("success command timed out after %s; see %s", in.Task.Success.Timeout, successStep.LogPath)
		return t, nil
	}
	if len(successRes.Limits) > 0 {
		// A limit hit is data, not a pass: the sandbox stopped the command
		// before it could give an honest verdict.
		t.Outcome = model.Failed
		t.Reason = fmt.Sprintf("sandbox limit hit running the success command: %s; see %s", strings.Join(successRes.Limits, ", "), successStep.LogPath)
		return t, nil
	}
	if successRes.ExitCode != 0 {
		t.Outcome = model.Failed
		t.Reason = fmt.Sprintf("success command exited %d; see %s", successRes.ExitCode, successStep.LogPath)
		return t, nil
	}
	t.Outcome = model.Passed
	return t, nil
}

func wallBudget(task model.Task, p model.Profile) time.Duration {
	budget := task.Budgets.WallTime
	if p.Budgets != nil && p.Budgets.WallTime > 0 && p.Budgets.WallTime < budget {
		budget = p.Budgets.WallTime
	}
	return budget
}

func runSuccess(ctx context.Context, sb sandbox.Runner, meta trace.Meta, command, dir string, timeout time.Duration, logDir string, t *model.Trial) (model.StepRun, sandbox.Result, error) {
	ctx, span := otel.Tracer("gauntlet/runner").Start(ctx, "success-command")
	defer span.End()

	res, err := sb.Run(ctx, proc.Spec{Command: command, Dir: dir, Timeout: timeout})
	// Violations are data from whichever step produced them: keep them even
	// when the command fails.
	t.Violations = append(t.Violations, res.Violations...)
	step, _, err := recordStep("success", command, res.Result, err, logDir, t)
	span.SetAttributes(
		attribute.Int("gauntlet.exit_code", res.ExitCode),
		attribute.Bool("gauntlet.timed_out", res.TimedOut),
		attribute.Int("gauntlet.violations", len(res.Violations)),
	)
	span.SetAttributes(trace.SuccessAttributes(res.ExitCode, res.TimedOut, t.TaskID, t.Profile, meta)...)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	return step, res, err
}

func runStep(
	ctx context.Context,
	name, command, dir string,
	timeout time.Duration,
	env []string,
	logDir string,
	t *model.Trial,
) (model.StepRun, proc.Result, error) {
	res, err := proc.Run(ctx, proc.Spec{Command: command, Dir: dir, Timeout: timeout, Env: env})
	return recordStep(name, command, res, err, logDir, t)
}

func runAgentStep(
	ctx context.Context,
	sb sandbox.Runner,
	command, dir string,
	timeout time.Duration,
	env []string,
	logDir string,
	t *model.Trial,
) (model.StepRun, sandbox.Result, error) {
	res, err := sb.Run(ctx, proc.Spec{Command: command, Dir: dir, Timeout: timeout, Env: env})
	t.Violations = append(t.Violations, res.Violations...)
	step, _, err := recordStep("agent", command, res.Result, err, logDir, t)
	return step, res, err
}

func recordStep(
	name, command string,
	res proc.Result,
	runErr error,
	logDir string,
	t *model.Trial,
) (model.StepRun, proc.Result, error) {
	if runErr != nil {
		if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
			return model.StepRun{}, res, runErr
		}
		return model.StepRun{}, res, fmt.Errorf("%s: %w", name, runErr)
	}

	step := model.StepRun{
		Name:     name,
		Command:  command,
		ExitCode: res.ExitCode,
		TimedOut: res.TimedOut,
		Duration: res.Duration,
		LogPath:  filepath.Join(logDir, name+".log"),
	}
	body := fmt.Sprintf("$ %s\n\nexit=%d timed_out=%v duration=%s\n\n--- stdout ---\n%s\n--- stderr ---\n%s\n",
		command, res.ExitCode, res.TimedOut, res.Duration, res.Stdout, res.Stderr)
	if res.Truncated {
		body += "\n[output truncated]\n"
	}
	if err := os.WriteFile(step.LogPath, []byte(body), 0o600); err != nil {
		return step, res, err
	}
	t.Steps = append(t.Steps, step)
	return step, res, nil
}

func measure(ctx context.Context, in Input, checkout scorer.Repo, t *model.Trial, setupTree string, setupProtected scorer.ProtectedState) error {
	finalTree, err := checkout.Snapshot(ctx, in.Task.Commit)
	if err != nil {
		return err
	}
	diff, tampered, err := checkout.AgentWork(ctx, setupTree, finalTree, in.Task.Protected)
	if err != nil {
		return err
	}
	t.Diff = model.Diff{Files: diff.Files, Added: diff.Added, Removed: diff.Removed}
	if err := os.WriteFile(filepath.Join(in.LogDir, "diff.patch"), []byte(diff.Patch), 0o600); err != nil {
		return err
	}
	if !in.Task.AllowTestEdits {
		finalProtected, err := scorer.CaptureProtected(checkout.Worktree, in.Task.Protected)
		if err != nil {
			return err
		}
		t.Tampered = mergePaths(tampered, setupProtected.Changed(finalProtected))
	}
	return nil
}

// mergePaths unions path lists, dropping duplicates, in sorted order.
func mergePaths(lists ...[]string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, list := range lists {
		for _, p := range list {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}
