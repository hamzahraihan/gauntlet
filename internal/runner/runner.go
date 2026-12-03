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
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/proc"
	"github.com/hamzahraihan/gauntlet/internal/profile"
	"github.com/hamzahraihan/gauntlet/internal/scorer"
)

// Input is one trial to attempt.
type Input struct {
	Task    model.Task
	Profile model.Profile
	Source  string // git repository that contains Task.Commit
	Dir     string // checkout path; must not already exist
	LogDir  string // where prompt, step logs and the patch are written
}

// Trial runs the trial described by in. A trial that never started is reported
// as NotRun with a reason, not as an error: only a bug in the harness (an
// impossible input) returns an error.
func Trial(ctx context.Context, in Input) (*model.Trial, error) {
	if in.Task.ID == "" {
		return nil, errors.New("runner: task has no id")
	}
	if in.Source == "" || in.Dir == "" || in.LogDir == "" {
		return nil, errors.New("runner: source, dir and log dir are required")
	}

	start := time.Now()
	t := &model.Trial{TaskID: in.Task.ID, Profile: in.Profile.Name}
	defer func() { t.Duration = time.Since(start) }()

	if err := os.MkdirAll(in.LogDir, 0o755); err != nil {
		return nil, err
	}

	// 1. Checkout. A trial that cannot get its own checkout never ran.
	if err := addWorktree(ctx, in.Source, in.Dir, in.Task.Commit); err != nil {
		t.Outcome = model.NotRun
		t.Reason = fmt.Sprintf("checkout: %v", err)
		return t, nil
	}

	// 2. Prompt, written outside the checkout so it never shows up in a diff.
	promptPath := filepath.Join(in.LogDir, "prompt.txt")
	if err := os.WriteFile(promptPath, []byte(in.Task.Prompt), 0o600); err != nil {
		t.Outcome = model.NotRun
		t.Reason = fmt.Sprintf("prompt: %v", err)
		return t, nil
	}
	t.Prompt = promptPath

	// 3. Setup. Its failure is provisioning, never the profile's fault.
	if in.Task.Setup != nil {
		step, res, err := runStep(ctx, "setup", in.Task.Setup.Command, in.Dir, in.Task.Setup.Timeout, nil, in.LogDir, t)
		if err != nil {
			return nil, err
		}
		if res.TimedOut || res.ExitCode != 0 {
			t.Outcome = model.NotRun
			t.Reason = fmt.Sprintf("setup failed (exit %d, timed out %v); see %s", res.ExitCode, res.TimedOut, step.LogPath)
			return t, nil
		}
	}

	// 4. Snapshot after setup: dependency installs and generated files are not
	// the agent's work.
	setupTree, err := scorer.Snapshot(ctx, in.Dir, in.Task.Commit)
	if err != nil {
		t.Outcome = model.NotRun
		t.Reason = fmt.Sprintf("snapshot after setup: %v", err)
		return t, nil
	}

	// 5. Agent.
	command, err := profile.Render(in.Profile.Command, in.Dir, promptPath)
	if err != nil {
		t.Outcome = model.NotRun
		t.Reason = fmt.Sprintf("profile %q: %v", in.Profile.Name, err)
		return t, nil
	}
	agentStep, agentRes, err := runStep(ctx, "agent", command, in.Dir, wallBudget(in.Task, in.Profile), in.Profile.Env, in.LogDir, t)
	if err != nil {
		return nil, err
	}
	if agentRes.TimedOut {
		// The diff still gets captured and scored: a timeout must not hide how
		// far the agent got.
		_ = measure(ctx, in, t, setupTree, &agentStep)
		t.Outcome = model.Timeout
		t.Reason = fmt.Sprintf("agent exceeded %s; see %s", wallBudget(in.Task, in.Profile), agentStep.LogPath)
		return t, nil
	}

	if err := measure(ctx, in, t, setupTree, &agentStep); err != nil {
		t.Outcome = model.NotRun
		t.Reason = fmt.Sprintf("measure: %v", err)
		return t, nil
	}

	// 6. Tampering decides before the success command: a trial that edited a
	// protected path cannot pass, whatever the tests say.
	if len(t.Tampered) > 0 {
		t.Outcome = model.Tampered
		t.Reason = fmt.Sprintf("changed protected path(s): %s", strings.Join(t.Tampered, ", "))
		return t, nil
	}

	// 7. The success command is the verdict.
	successStep, successRes, err := runStep(ctx, "success", in.Task.Success.Command, in.Dir, in.Task.Success.Timeout, nil, in.LogDir, t)
	if err != nil {
		return nil, err
	}
	if successRes.TimedOut {
		t.Outcome = model.Failed
		t.Reason = fmt.Sprintf("success command timed out after %s; see %s", in.Task.Success.Timeout, successStep.LogPath)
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

// RemoveCheckout forgets a trial's worktree. It is safe to call twice.
func RemoveCheckout(ctx context.Context, source, dir string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", source, "worktree", "remove", "--force", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		if rmErr := os.RemoveAll(dir); rmErr != nil {
			return fmt.Errorf("remove checkout %s: %v (%s)", dir, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func addWorktree(ctx context.Context, source, dir, commit string) error {
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("%s already exists", dir)
	}
	cmd := exec.CommandContext(ctx, "git", "-C", source, "worktree", "add", "--detach", dir, commit)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func wallBudget(task model.Task, p model.Profile) time.Duration {
	budget := task.Budgets.WallTime
	if p.Budgets != nil && p.Budgets.WallTime > 0 && p.Budgets.WallTime < budget {
		budget = p.Budgets.WallTime
	}
	return budget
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
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return model.StepRun{}, res, err
		}
		return model.StepRun{}, res, fmt.Errorf("%s: %w", name, err)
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

func measure(ctx context.Context, in Input, t *model.Trial, setupTree string, agentStep *model.StepRun) error {
	finalTree, err := scorer.Snapshot(ctx, in.Dir, in.Task.Commit)
	if err != nil {
		return err
	}
	diff, tampered, err := scorer.AgentWork(ctx, in.Dir, setupTree, finalTree, in.Task.Protected)
	if err != nil {
		return err
	}
	t.Diff = model.Diff{Files: diff.Files, Added: diff.Added, Removed: diff.Removed}
	if !in.Task.AllowTestEdits {
		t.Tampered = tampered
	}
	if err := os.WriteFile(filepath.Join(in.LogDir, "diff.patch"), []byte(diff.Patch), 0o600); err != nil {
		return err
	}
	return nil
}
