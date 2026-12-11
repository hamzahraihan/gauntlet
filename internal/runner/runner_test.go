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
	"github.com/hamzahraihan/gauntlet/internal/workspace"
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
	case "use-secret":
		body, err := os.ReadFile("secret.json")
		if err != nil || strings.TrimSpace(string(body)) != "secret-value" {
			os.Exit(3)
		}
		writeFile(t, "main.go", "package main\n\n// fixed\n")
	case "edit-secret":
		writeFile(t, "secret.json", "overwritten by the agent")
	case "leak-secret":
		body, err := os.ReadFile("secret.json")
		if err != nil {
			os.Exit(3)
		}
		writeFile(t, "leaked.txt", string(body))
		_, _ = os.Stdout.Write(body)
		writeFile(t, "main.go", "package main\n\n// fixed\n")
	case "symlink-secret":
		if err := os.Remove("secret.json"); err != nil {
			os.Exit(3)
		}
		if err := os.Symlink("main.go", "secret.json"); err != nil {
			os.Exit(4)
		}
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
	return runTrialAt(t, task, profile, nil)
}

// runTrialAt is runTrial with an optional OnCheckout hook, for tests that must
// look at the checkout after the trial ends.
func runTrialAt(t *testing.T, task model.Task, profile model.Profile, at func(string)) *model.Trial {
	t.Helper()
	in := Input{
		Task:    task,
		Profile: profile,
		Source:  task.Repo,
		Dir:     filepath.Join(t.TempDir(), "trial"),
		LogDir:  filepath.Join(t.TempDir(), "logs"),
		Suite:   "fixtures",
		RunID:   "run-1",
		Version: "test-version",
	}
	if at != nil {
		in.OnCheckout = func(c workspace.Checkout) { at(c.Path) }
	}
	trial, err := Trial(context.Background(), in)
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

// A secret reaches the agent, stays out of the measured diff and is removed
// once the trial is over.
func TestTrialMaterializesSecretAndKeepsItOutOfTheDiff(t *testing.T) {
	t.Setenv("GAUNTLET_TEST_SECRET", "secret-value")
	repo, commit := newRepo(t)
	p := testProfile(t, "use-secret")
	p.Secrets = []model.Secret{{File: "secret.json", FromEnv: "GAUNTLET_TEST_SECRET"}}

	var checkout string
	trial := runTrialAt(t, testTask(repo, commit), p, func(path string) { checkout = path })

	if trial.Outcome != model.Passed {
		t.Fatalf("Outcome = %s, reason = %s", trial.Outcome, trial.Reason)
	}
	if trial.Diff.Files != 1 {
		t.Errorf("Diff.Files = %d, want only main.go", trial.Diff.Files)
	}
	patch, err := os.ReadFile(filepath.Join(filepath.Dir(trial.Steps[0].LogPath), "diff.patch"))
	if err != nil {
		t.Fatalf("read patch: %v", err)
	}
	if strings.Contains(string(patch), "secret") {
		t.Errorf("patch mentions the secret file:\n%s", patch)
	}
	if _, err := os.Stat(filepath.Join(checkout, "secret.json")); !os.IsNotExist(err) {
		t.Errorf("secret file still in the checkout after the trial: %v", err)
	}
}

// A credential file the agent edits must be restored before the final
// snapshot: otherwise its content, old and new, lands in the stored patch.
func TestTrialRestoresEditedSecretBeforeMeasuring(t *testing.T) {
	t.Setenv("GAUNTLET_TEST_SECRET", "secret-value")
	repo, commit := newRepo(t)
	p := testProfile(t, "edit-secret")
	p.Secrets = []model.Secret{{File: "secret.json", FromEnv: "GAUNTLET_TEST_SECRET"}}

	trial := runTrial(t, testTask(repo, commit), p)

	// The agent changed nothing else, so the measured work is empty even
	// though it rewrote the secret; the success command then fails.
	if trial.Diff.Files != 0 || trial.Diff.Added != 0 || trial.Diff.Removed != 0 {
		t.Errorf("Diff = %+v, want empty", trial.Diff)
	}
	patch, err := os.ReadFile(filepath.Join(filepath.Dir(trial.Steps[0].LogPath), "diff.patch"))
	if err != nil {
		t.Fatalf("read patch: %v", err)
	}
	if len(patch) != 0 {
		t.Errorf("patch = %q, want empty", patch)
	}
}

// Setup runs after the secret is written, so it may consume or rewrite it; the
// snapshot must still not mistake the secret for the agent's work.
func TestTrialRestoresSecretAfterSetupBeforeSnapshot(t *testing.T) {
	t.Setenv("GAUNTLET_TEST_SECRET", "secret-value")
	repo, commit := newRepo(t)
	task := testTask(repo, commit)
	task.Setup = &model.Step{Command: "echo changed >> secret.json", Timeout: 30 * time.Second}
	p := testProfile(t, "fix")
	p.Secrets = []model.Secret{{File: "secret.json", FromEnv: "GAUNTLET_TEST_SECRET"}}

	trial := runTrial(t, task, p)

	if trial.Outcome != model.Passed {
		t.Fatalf("Outcome = %s, reason = %s", trial.Outcome, trial.Reason)
	}
	if trial.Diff.Files != 1 {
		t.Errorf("Diff.Files = %d, want only main.go", trial.Diff.Files)
	}
}

// A missing source is provisioning, not the profile's fault, and the reason
// names the variable rather than any value.
func TestTrialMissingSecretSourceIsNotRun(t *testing.T) {
	repo, commit := newRepo(t)
	p := testProfile(t, "noop")
	p.Secrets = []model.Secret{{File: "secret.json", FromEnv: "GAUNTLET_TEST_SECRET_UNSET"}}

	trial := runTrial(t, testTask(repo, commit), p)

	if trial.Outcome != model.NotRun {
		t.Fatalf("Outcome = %s, want not_run", trial.Outcome)
	}
	if !strings.Contains(trial.Reason, "GAUNTLET_TEST_SECRET_UNSET") || !strings.Contains(trial.Reason, "secret.json") {
		t.Errorf("Reason = %q, want the file and the variable", trial.Reason)
	}
}

// An agent that copies or prints a secret leaves it in the patch or the log;
// the stored artifacts must not keep the credential.
func TestTrialScrubsSecretFromArtifacts(t *testing.T) {
	t.Setenv("GAUNTLET_TEST_SECRET", "secret-value")
	repo, commit := newRepo(t)
	p := testProfile(t, "leak-secret")
	p.Secrets = []model.Secret{{File: "secret.json", FromEnv: "GAUNTLET_TEST_SECRET"}}

	trial := runTrial(t, testTask(repo, commit), p)

	dir := filepath.Dir(trial.Steps[0].LogPath)
	for _, name := range []string{"diff.patch", "agent.log"} {
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.Contains(string(body), "secret-value") {
			t.Errorf("%s keeps the secret:\n%s", name, body)
		}
		if !strings.Contains(string(body), "[redacted]") {
			t.Errorf("%s = %q, want a redaction marker", name, body)
		}
	}
}

// A secret file the agent replaced with a symlink must be restored as a
// regular file, never written through the link into another file.
func TestTrialDoesNotFollowASymlinkedSecret(t *testing.T) {
	t.Setenv("GAUNTLET_TEST_SECRET", "secret-value")
	repo, commit := newRepo(t)
	p := testProfile(t, "symlink-secret")
	p.Secrets = []model.Secret{{File: "secret.json", FromEnv: "GAUNTLET_TEST_SECRET"}}

	var checkout string
	trial := runTrialAt(t, testTask(repo, commit), p, func(path string) { checkout = path })
	if trial.Steps[0].ExitCode == 4 {
		t.Skip("symlinks are not supported here")
	}

	body, err := os.ReadFile(filepath.Join(checkout, "main.go"))
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	if strings.Contains(string(body), "secret-value") {
		t.Errorf("main.go got the secret through the symlink:\n%s", body)
	}
	patch, err := os.ReadFile(filepath.Join(filepath.Dir(trial.Steps[0].LogPath), "diff.patch"))
	if err != nil {
		t.Fatalf("read patch: %v", err)
	}
	if len(patch) != 0 {
		t.Errorf("patch = %q, want empty", patch)
	}
}

// CleanupSecrets is the dying-process path: it removes what is still live and
// is safe to call again.
func TestCleanupSecretsRemovesLiveFiles(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "secret.json")
	if err := os.WriteFile(path, []byte("secret-value"), 0o600); err != nil {
		t.Fatal(err)
	}
	trackSecret(path, root)

	CleanupSecrets()
	CleanupSecrets()

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("secret still exists after CleanupSecrets: %v", err)
	}
}

func TestSecretPathRefusesEscapesAndGit(t *testing.T) {
	root := t.TempDir()
	for _, file := range []string{"../escape.json", "a/../../escape.json", ".git/config"} {
		if _, err := secretPath(root, file); err == nil {
			t.Errorf("secretPath(%q) succeeded, want an error", file)
		}
	}
	if _, err := secretPath(root, "nested/ok.json"); err != nil {
		t.Errorf("secretPath(nested/ok.json) = %v", err)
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
