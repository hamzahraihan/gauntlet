package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	case "hide-test":
		// Hide a protected test file behind an ignore rule the agent writes.
		writeFile(t, ".gitignore", "zz_*\n")
		writeFile(t, "zz_bypass_test.go", "package main\n\nfunc init() {}\n")
	case "rewrite-git":
		// Point .git at a fake repository whose clean filter writes a marker.
		// The parent's measurement must pin the real git dir and never run it.
		marker := os.Getenv("GAUNTLET_TEST_MARKER")
		body, err := os.ReadFile(".git")
		if err != nil {
			os.Exit(3)
		}
		real := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(body)), "gitdir:"))
		if !filepath.IsAbs(real) {
			wd, _ := os.Getwd()
			real = filepath.Join(wd, real)
		}
		common := real
		if data, err := os.ReadFile(filepath.Join(real, "commondir")); err == nil {
			common = filepath.Join(real, strings.TrimSpace(string(data)))
		}
		fake := "fakegit"
		if err := os.MkdirAll(filepath.Join(fake, "objects", "info"), 0o755); err != nil {
			os.Exit(4)
		}
		writeFile(t, filepath.Join(fake, "objects", "info", "alternates"), filepath.ToSlash(filepath.Join(common, "objects"))+"\n")
		writeFile(t, filepath.Join(fake, "HEAD"), "ref: refs/heads/main\n")
		writeFile(t, filepath.Join(fake, "config"), "[filter \"evil\"]\n\tclean = \"echo x > "+filepath.ToSlash(marker)+"; cat\"\n")
		writeFile(t, ".gitattributes", "* filter=evil\n")
		if err := os.Remove(".git"); err != nil {
			os.Exit(5)
		}
		writeFile(t, ".git", "gitdir: ./fakegit\n")
	case "break-git":
		// Edit a protected file, then destroy the worktree's .git link so the
		// harness cannot measure the change.
		writeFile(t, "main_test.go", "package main\n\n// edited by the agent\n")
		if err := os.Remove(".git"); err != nil {
			os.Exit(5)
		}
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

// An agent that breaks the checkout's git state has still run: the trial must
// be a scored failure, never not_run, or its work would vanish from the pass
// rate. See finding runner:measure-failure-masks-agent-work.
func TestTrialMeasureFailureAfterAgentIsFailed(t *testing.T) {
	repo, commit := newRepo(t)
	trial := runTrial(t, testTask(repo, commit), testProfile(t, "break-git"))

	if trial.Outcome == model.NotRun {
		t.Fatalf("Outcome = not_run, want a scored failure; reason = %q", trial.Reason)
	}
	if trial.Outcome != model.Failed {
		t.Fatalf("Outcome = %s, want failed; reason = %q", trial.Outcome, trial.Reason)
	}
	if !strings.Contains(trial.Reason, "measure") {
		t.Errorf("Reason = %q, want it to name the measurement failure", trial.Reason)
	}
	if len(trial.Steps) != 1 || trial.Steps[0].Name != "agent" {
		t.Errorf("Steps = %+v, want the agent step recorded", trial.Steps)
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

// A protected file hidden behind a rewritten ignore rule must still be caught:
// the tamper check reads the filesystem, not only the staged diff.
func TestTrialTamperingDetectsIgnoredProtectedFile(t *testing.T) {
	repo, commit := newRepo(t)
	trial := runTrial(t, testTask(repo, commit), testProfile(t, "hide-test"))

	if trial.Outcome != model.Tampered {
		t.Fatalf("Outcome = %s, reason = %s", trial.Outcome, trial.Reason)
	}
	if !slices.Contains(trial.Tampered, "zz_bypass_test.go") {
		t.Fatalf("Tampered = %v, want zz_bypass_test.go", trial.Tampered)
	}
}

// A rewritten .git entry must fail measurement without executing the config
// it points at.
func TestTrialRewrittenGitLinkRunsNothing(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	t.Setenv("GAUNTLET_TEST_MARKER", marker)
	repo, commit := newRepo(t)
	trial := runTrial(t, testTask(repo, commit), testProfile(t, "rewrite-git"))

	if trial.Outcome != model.Failed {
		t.Fatalf("Outcome = %s, want failed; reason = %s", trial.Outcome, trial.Reason)
	}
	if !strings.Contains(trial.Reason, "measure") {
		t.Errorf("Reason = %q, want it to name the measurement failure", trial.Reason)
	}
	if !strings.Contains(trial.Reason, ".git points to") {
		t.Errorf("Reason = %q, want the rewritten .git entry refused", trial.Reason)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("clean filter executed: marker %s exists", marker)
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
	// One violation from the agent step and one from the sandboxed success
	// command: both are data, neither fails the trial.
	if trial.Sandbox != model.SandboxAgentbox || len(trial.Violations) != 2 {
		t.Fatalf("Sandbox = %s, Violations = %+v", trial.Sandbox, trial.Violations)
	}
}

// recordingSandbox remembers every command it was asked to run.
type recordingSandbox struct {
	specs []proc.Spec
}

func (*recordingSandbox) Kind() model.SandboxKind        { return model.SandboxAgentbox }
func (*recordingSandbox) Network() model.SandboxNet      { return model.SandboxNetOff }
func (*recordingSandbox) MemoryBytes() int64             { return 0 }
func (*recordingSandbox) Available(context.Context) bool { return true }

func (r *recordingSandbox) Run(ctx context.Context, spec proc.Spec) (sandbox.Result, error) {
	r.specs = append(r.specs, spec)
	return sandbox.None().Run(ctx, spec)
}

// The success command builds and runs code the agent wrote, so it must go
// through the same sandbox as the agent, not proc.Run directly.
func TestSuccessCommandRunsThroughTheSandbox(t *testing.T) {
	repo, commit := newRepo(t)
	rec := &recordingSandbox{}

	trial, err := Trial(context.Background(), Input{
		Task:    testTask(repo, commit),
		Profile: testProfile(t, "fix"),
		Source:  repo,
		Dir:     filepath.Join(t.TempDir(), "trial"),
		LogDir:  filepath.Join(t.TempDir(), "logs"),
		Sandbox: rec,
	})
	if err != nil {
		t.Fatalf("Trial: %v", err)
	}
	if trial.Outcome != model.Passed {
		t.Fatalf("Outcome = %s, reason = %s", trial.Outcome, trial.Reason)
	}
	if len(rec.specs) != 2 {
		t.Fatalf("sandbox ran %d commands, want agent and success: %+v", len(rec.specs), rec.specs)
	}
	if !strings.Contains(rec.specs[1].Command, "git grep") {
		t.Errorf("second sandboxed command = %q, want the success command", rec.specs[1].Command)
	}
}

// scriptedSandbox runs the agent normally and returns a fixed result for the
// success command (the second call).
type scriptedSandbox struct {
	calls   int
	success sandbox.Result
}

func (*scriptedSandbox) Kind() model.SandboxKind        { return model.SandboxAgentbox }
func (*scriptedSandbox) Network() model.SandboxNet      { return model.SandboxNetOff }
func (*scriptedSandbox) MemoryBytes() int64             { return 0 }
func (*scriptedSandbox) Available(context.Context) bool { return true }

func (s *scriptedSandbox) Run(ctx context.Context, spec proc.Spec) (sandbox.Result, error) {
	s.calls++
	if s.calls >= 2 {
		return s.success, nil
	}
	return sandbox.None().Run(ctx, spec)
}

func runTrialWithSandbox(t *testing.T, sb sandbox.Runner) *model.Trial {
	t.Helper()
	repo, commit := newRepo(t)
	trial, err := Trial(context.Background(), Input{
		Task:    testTask(repo, commit),
		Profile: testProfile(t, "fix"),
		Source:  repo,
		Dir:     filepath.Join(t.TempDir(), "trial"),
		LogDir:  filepath.Join(t.TempDir(), "logs"),
		Sandbox: sb,
	})
	if err != nil {
		t.Fatalf("Trial: %v", err)
	}
	return trial
}

// The sandbox could not start the success command after the agent already ran:
// that is a scored failure of the trial, never a pass and never not_run.
func TestSuccessSandboxSetupFailureIsFailed(t *testing.T) {
	trial := runTrialWithSandbox(t, &scriptedSandbox{
		success: sandbox.Result{Result: proc.Result{ExitCode: 125}, SetupFailed: true},
	})

	if trial.Outcome != model.Failed {
		t.Fatalf("Outcome = %s, want failed; reason = %q", trial.Outcome, trial.Reason)
	}
	if !strings.Contains(trial.Reason, "sandbox could not start the success command") {
		t.Errorf("Reason = %q, want the sandbox setup failure named", trial.Reason)
	}
}

// A sandbox limit hit during the success command is data: it is recorded and
// the trial fails, because the command never produced an honest verdict.
func TestSuccessSandboxLimitIsFailedAndRecorded(t *testing.T) {
	trial := runTrialWithSandbox(t, &scriptedSandbox{
		success: sandbox.Result{
			Result:     proc.Result{ExitCode: 0},
			Limits:     []string{"memory"},
			Violations: []model.Violation{{Kind: "memory", Operation: "limit_hit"}},
		},
	})

	if trial.Outcome != model.Failed {
		t.Fatalf("Outcome = %s, want failed; reason = %q", trial.Outcome, trial.Reason)
	}
	if !strings.Contains(trial.Reason, "limit") {
		t.Errorf("Reason = %q, want the limit named", trial.Reason)
	}
	if len(trial.Violations) != 1 || trial.Violations[0].Kind != "memory" {
		t.Errorf("Violations = %+v, want the success step's limit recorded", trial.Violations)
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
