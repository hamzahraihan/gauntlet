package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/proc"
	"github.com/hamzahraihan/gauntlet/internal/sandbox"
)

// TestHelperAgent re-executes this test binary as a controllable agent. Doing
// it this way keeps the trial lifecycle real (a child process, real exit codes)
// without depending on a shell trick per platform.
func TestHelperAgent(t *testing.T) {
	if os.Getenv("GAUNTLET_TEST_AGENT") != "1" {
		return
	}
	switch os.Getenv("GAUNTLET_TEST_MODE") {
	case "fix":
		writeFile(t, "main.go", "package main\n\n// fixed\n")
	case "tamper":
		writeFile(t, "main_test.go", "package main\n\n// edited by the agent\n")
	case "sleep":
		time.Sleep(30 * time.Second)
	case "noop":
	}
	os.Exit(0)
}

func writeFile(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
		t.Fatalf("helper write %s: %v", name, err)
	}
}

// newRepo builds a tiny committed repository and returns its path and commit.
func newRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", "main")
	writeFile(t, filepath.Join(dir, "main.go"), "package main\n")
	writeFile(t, filepath.Join(dir, "main_test.go"), "package main\n")
	run("add", "-A")
	run("-c", "user.name=gauntlet", "-c", "user.email=gauntlet@example.com", "commit", "-m", "init")
	return dir, run("rev-parse", "HEAD")
}

func testTask(repo, commit string) model.Task {
	return model.Task{
		Schema:    1,
		ID:        "fix-it",
		Repo:      repo,
		Commit:    commit,
		Prompt:    "make the code fixed",
		Success:   model.Step{Command: "git grep -q fixed -- main.go", Timeout: 30 * time.Second},
		Protected: []string{"**/*_test.go"},
		Budgets:   model.Budgets{WallTime: 20 * time.Second},
	}
}

func testProfile(t *testing.T, mode string) model.Profile {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return model.Profile{
		Name:    "helper-" + mode,
		Agent:   "helper",
		Command: `"` + exe + `" -test.run=TestHelperAgent`,
		Env:     []string{"GAUNTLET_TEST_AGENT=1", "GAUNTLET_TEST_MODE=" + mode},
	}
}

func runTrial(t *testing.T, task model.Task, profile model.Profile) *model.Trial {
	t.Helper()
	trial, err := Trial(context.Background(), Input{
		Task:    task,
		Profile: profile,
		Source:  task.Repo,
		Dir:     filepath.Join(t.TempDir(), "trial"),
		LogDir:  filepath.Join(t.TempDir(), "logs"),
	})
	if err != nil {
		t.Fatalf("Trial: %v", err)
	}
	return trial
}

func TestTrialPasses(t *testing.T) {
	repo, commit := newRepo(t)
	trial := runTrial(t, testTask(repo, commit), testProfile(t, "fix"))

	if trial.Outcome != model.Passed {
		t.Fatalf("Outcome = %s, reason = %s", trial.Outcome, trial.Reason)
	}
	if trial.Diff.Files != 1 {
		t.Errorf("Diff.Files = %d, want 1", trial.Diff.Files)
	}
	if len(trial.Tampered) != 0 {
		t.Errorf("Tampered = %v", trial.Tampered)
	}
	if len(trial.Steps) != 2 {
		t.Errorf("Steps = %d, want agent+success", len(trial.Steps))
	}
	if trial.Workspace != model.WorkspaceGitWorktree || trial.Sandbox != model.SandboxNone {
		t.Errorf("degradation facts = %s/%s, want git-worktree/none", trial.Workspace, trial.Sandbox)
	}
	for _, step := range trial.Steps {
		if _, err := os.Stat(step.LogPath); err != nil {
			t.Errorf("missing log for %s: %v", step.Name, err)
		}
	}
}

func TestTrialTamperingFailsBeforeSuccess(t *testing.T) {
	repo, commit := newRepo(t)
	trial := runTrial(t, testTask(repo, commit), testProfile(t, "tamper"))

	if trial.Outcome != model.Tampered {
		t.Fatalf("Outcome = %s, reason = %s", trial.Outcome, trial.Reason)
	}
	if len(trial.Tampered) != 1 || trial.Tampered[0] != "main_test.go" {
		t.Errorf("Tampered = %v, want [main_test.go]", trial.Tampered)
	}
	if len(trial.Steps) != 1 {
		t.Errorf("Steps = %d, want only the agent step", len(trial.Steps))
	}
}

func TestTrialWithoutAFixFails(t *testing.T) {
	repo, commit := newRepo(t)
	trial := runTrial(t, testTask(repo, commit), testProfile(t, "noop"))

	if trial.Outcome != model.Failed {
		t.Fatalf("Outcome = %s, reason = %s", trial.Outcome, trial.Reason)
	}
	if !strings.Contains(trial.Reason, "success command exited") {
		t.Errorf("Reason = %q", trial.Reason)
	}
}

func TestTrialTimeoutStillMeasuresTheDiff(t *testing.T) {
	repo, commit := newRepo(t)
	task := testTask(repo, commit)
	task.Budgets.WallTime = time.Second

	start := time.Now()
	trial := runTrial(t, task, testProfile(t, "sleep"))

	if trial.Outcome != model.Timeout {
		t.Fatalf("Outcome = %s, reason = %s", trial.Outcome, trial.Reason)
	}
	if elapsed := time.Since(start); elapsed > 25*time.Second {
		t.Fatalf("trial took %s; the agent was probably not killed", elapsed)
	}
	if len(trial.Steps) != 1 || !trial.Steps[0].TimedOut {
		t.Errorf("Steps = %+v, want one timed-out agent step", trial.Steps)
	}
}

func TestSetupFailureIsNotRun(t *testing.T) {
	repo, commit := newRepo(t)
	task := testTask(repo, commit)
	task.Setup = &model.Step{Command: "exit 7", Timeout: 10 * time.Second}

	trial := runTrial(t, task, testProfile(t, "fix"))

	if trial.Outcome != model.NotRun {
		t.Fatalf("Outcome = %s, reason = %s", trial.Outcome, trial.Reason)
	}
	if len(trial.Steps) != 1 || trial.Steps[0].Name != "setup" {
		t.Errorf("Steps = %+v, want only setup", trial.Steps)
	}
}

// reportingSandbox pretends to be agentbox: it runs the command normally but
// reports a violation. Violations are data, so the trial must still pass.
type reportingSandbox struct{}

func (reportingSandbox) Kind() model.SandboxKind { return model.SandboxAgentbox }

func (reportingSandbox) Network() model.SandboxNet { return model.SandboxNetOff }

func (reportingSandbox) MemoryBytes() int64 { return 0 }

func (reportingSandbox) Available(context.Context) bool { return true }

func (reportingSandbox) Run(ctx context.Context, spec proc.Spec) (sandbox.Result, error) {
	res, err := sandbox.None().Run(ctx, spec)
	res.Violations = []model.Violation{{Kind: "write", Path: "outside", Operation: "open", Raw: `{"kind":"write"}`}}
	return res, err
}

func TestViolationsAreRecordedButNotFatal(t *testing.T) {
	repo, commit := newRepo(t)
	task := testTask(repo, commit)
	trial, err := Trial(context.Background(), Input{
		Task:    task,
		Profile: testProfile(t, "fix"),
		Source:  repo,
		Dir:     filepath.Join(t.TempDir(), "trial"),
		LogDir:  filepath.Join(t.TempDir(), "logs"),
		Sandbox: reportingSandbox{},
	})
	if err != nil {
		t.Fatalf("Trial: %v", err)
	}
	if trial.Outcome != model.Passed {
		t.Fatalf("Outcome = %s, reason = %s", trial.Outcome, trial.Reason)
	}
	if trial.Sandbox != model.SandboxAgentbox || len(trial.Violations) != 1 {
		t.Fatalf("Sandbox = %s, Violations = %+v", trial.Sandbox, trial.Violations)
	}
}

func TestAllowTestEditsRecordsNoTampering(t *testing.T) {
	repo, commit := newRepo(t)
	task := testTask(repo, commit)
	task.AllowTestEdits = true

	trial := runTrial(t, task, testProfile(t, "tamper"))

	if len(trial.Tampered) != 0 {
		t.Errorf("Tampered = %v, want none", trial.Tampered)
	}
	if trial.Outcome != model.Failed {
		t.Errorf("Outcome = %s, want failed (the tests were not fixed)", trial.Outcome)
	}
}
