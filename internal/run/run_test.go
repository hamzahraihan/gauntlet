package run

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/sandbox"
	"github.com/hamzahraihan/gauntlet/internal/store"
	"github.com/hamzahraihan/gauntlet/internal/suite"
	"github.com/hamzahraihan/gauntlet/internal/workspace"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// TestRunHelperAgent is the fake agent: when the profile starts this test
// binary with GAUNTLET_RUN_AGENT=1, it edits the checkout and exits.
func TestRunHelperAgent(t *testing.T) {
	if os.Getenv("GAUNTLET_RUN_AGENT") != "1" {
		return
	}
	if os.Getenv("GAUNTLET_RUN_MODE") == "fix" {
		if err := os.WriteFile("main.go", []byte("package main\n\n// fixed\n"), 0o644); err != nil {
			os.Exit(9)
		}
	}
	os.Exit(0)
}

func TestExecuteRunsSuitePersistsAndRenders(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	mustGitInit(t, repo)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	task := model.Task{
		Schema:    1,
		ID:        "fix-it",
		Repo:      repo,
		Commit:    headCommit(t, repo),
		Prompt:    "make it fixed",
		Success:   model.Step{Command: "git grep -q fixed -- main.go", Timeout: 30 * time.Second},
		Protected: []string{"**/*_test.go"},
		Budgets:   model.Budgets{WallTime: 30 * time.Second},
	}
	s := &suite.Suite{Name: "smoke", Entries: []suite.Entry{{Task: task, SpecHash: "spec-hash"}}}
	profile := model.Profile{
		Name:    "fake",
		Agent:   "test-binary",
		Command: `"` + exe + `" -test.run=TestRunHelperAgent "{{prompt_file}}"`,
		Env:     []string{"GAUNTLET_RUN_AGENT=1", "GAUNTLET_RUN_MODE=fix"},
	}

	st, err := store.Open(filepath.Join(root, "gauntlet.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	res, err := Execute(context.Background(), Request{
		Suite:         s,
		Profiles:      []model.Profile{profile},
		Trials:        2,
		Parallel:      2,
		Store:         st,
		Workspace:     workspace.Git(),
		Sandbox:       sandbox.None(),
		ArtifactsRoot: filepath.Join(root, "runs"),
		CacheDir:      filepath.Join(root, "cache"),
		Version:       "test-version",
		Now:           func() time.Time { return fixed },
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	if res.Manifest.Status != model.RunCompleted {
		t.Errorf("status = %s", res.Manifest.Status)
	}
	// No trace.Setup ran in this test process binary path, so no endpoint
	// is configured: the run records trace export as disabled.
	if res.Manifest.TraceExport != model.TraceExportDisabled {
		t.Errorf("trace_export = %q, want %q", res.Manifest.TraceExport, model.TraceExportDisabled)
	}
	if !strings.HasPrefix(res.Manifest.ID, "20260102T030405-") {
		t.Errorf("run id = %q", res.Manifest.ID)
	}
	if len(res.Trials) != 2 {
		t.Fatalf("trials = %d", len(res.Trials))
	}
	for _, tr := range res.Trials {
		if tr.Outcome != model.Passed {
			t.Errorf("trial outcome = %s, reason = %s", tr.Outcome, tr.Reason)
		}
		if tr.Workspace != model.WorkspaceGitWorktree || tr.Sandbox != model.SandboxNone {
			t.Errorf("facts = %s/%s", tr.Workspace, tr.Sandbox)
		}
	}

	var rootSpan bool
	trialSpans := 0
	for _, span := range recorder.Ended() {
		attrs := spanAttributes(span.Attributes())
		switch span.Name() {
		case "run":
			rootSpan = true
			langfuse := map[string]string{
				"langfuse.trace.name":            "smoke run " + res.Manifest.ID,
				"langfuse.trace.metadata.suite":  "smoke",
				"langfuse.trace.metadata.run_id": res.Manifest.ID,
				"langfuse.version":               "test-version",
				"langfuse.observation.input":     `{"suite":"smoke","tasks":["fix-it"]}`,
			}
			for key, want := range langfuse {
				if attrs[key] != want {
					t.Errorf("run span %s = %q, want %q", key, attrs[key], want)
				}
			}
			if _, ok := attrs["langfuse.trace.metadata.outcome"]; ok {
				t.Error("run span carries a trial outcome")
			}
		case "trial":
			trialSpans++
			langfuse := map[string]string{
				"langfuse.trace.metadata.suite":   "smoke",
				"langfuse.trace.metadata.run_id":  res.Manifest.ID,
				"langfuse.trace.metadata.task":    "fix-it",
				"langfuse.trace.metadata.profile": "fake",
				"langfuse.trace.metadata.outcome": "passed",
				"langfuse.version":                "test-version",
			}
			for key, want := range langfuse {
				if attrs[key] != want {
					t.Errorf("trial span %s = %q, want %q", key, attrs[key], want)
				}
			}
		}
	}
	if !rootSpan {
		t.Error("no run span recorded")
	}
	if trialSpans != 2 {
		t.Errorf("recorded %d trial spans, want 2", trialSpans)
	}
	if len(res.Cells) != 1 {
		t.Fatalf("cells = %d", len(res.Cells))
	}
	cell := res.Cells[0]
	if cell.Ran != 2 || cell.Passed != 2 || cell.PassRate != 1 || !cell.Insufficient {
		t.Errorf("cell = %+v", cell)
	}

	runDir := filepath.Join(root, "runs", res.Manifest.ID)
	manifestBytes, err := os.ReadFile(filepath.Join(runDir, "run.json"))
	if err != nil {
		t.Fatalf("run.json: %v", err)
	}
	var written model.RunManifest
	if err := json.Unmarshal(manifestBytes, &written); err != nil {
		t.Fatalf("run.json is not JSON: %v", err)
	}
	if written.Status != model.RunCompleted || len(written.Tasks) != 1 || len(written.Profiles) != 1 {
		t.Errorf("manifest = %+v", written)
	}
	if written.TraceExport != model.TraceExportDisabled {
		t.Errorf("run.json trace_export = %q, want %q", written.TraceExport, model.TraceExportDisabled)
	}
	if !strings.Contains(string(manifestBytes), `"trace_export": "disabled"`) {
		t.Errorf("run.json missing trace_export fact:\n%s", manifestBytes)
	}
	if strings.Contains(string(manifestBytes), "fake=1") {
		t.Error("manifest leaked an environment value")
	}
	md, err := os.ReadFile(filepath.Join(runDir, "report.md"))
	if err != nil {
		t.Fatalf("report.md: %v", err)
	}
	if !strings.Contains(string(md), "fix-it") || !strings.Contains(string(md), "insufficient trials") {
		t.Errorf("report.md = %s", md)
	}
	if !strings.Contains(string(md), "trace-export: disabled") {
		t.Errorf("report.md missing trace-export fact:\n%s", md)
	}

	loaded, err := st.Load(context.Background(), res.Manifest.ID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(loaded.Trials) != 2 {
		t.Errorf("stored trials = %d", len(loaded.Trials))
	}
	// The DB patch made after FinishRun must survive Load.
	if loaded.Manifest.TraceExport != model.TraceExportDisabled {
		t.Errorf("stored trace_export = %q, want %q", loaded.Manifest.TraceExport, model.TraceExportDisabled)
	}
}

// unusedStore satisfies the non-nil Store check in Request.validate; a test
// that fails during source preparation must never reach it.
type unusedStore struct{ store.Store }

// A task repo may be an authenticated clone URL. When preparation fails, the
// error returned by Execute (stderr / MCP text) must not echo its credential.
func TestExecuteRedactsRepoCredentialsFromPrepareError(t *testing.T) {
	const token = "s3cret-token"
	root := t.TempDir()
	task := model.Task{
		Schema:  1,
		ID:      "creds",
		Repo:    "https://user:" + token + "@example.invalid/owner/repo.git",
		Commit:  strings.Repeat("a", 40),
		Prompt:  "unused",
		Budgets: model.Budgets{WallTime: time.Minute},
	}
	_, err := Execute(context.Background(), Request{
		Suite:         &suite.Suite{Name: "creds", Entries: []suite.Entry{{Task: task, SpecHash: "hash"}}},
		Profiles:      []model.Profile{{Name: "fake", Agent: "test-binary", Command: `echo "{{prompt_file}}"`}},
		Trials:        1,
		Parallel:      1,
		Store:         unusedStore{},
		Workspace:     workspace.Git(),
		Sandbox:       sandbox.None(),
		ArtifactsRoot: filepath.Join(root, "runs"),
		CacheDir:      filepath.Join(root, "cache"),
		Offline:       true,
	})
	if err == nil {
		t.Fatal("Execute accepted a repo that cannot be prepared")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error leaked the credential: %v", err)
	}
	if !strings.Contains(err.Error(), "prepare https://example.invalid/owner/repo.git@") {
		t.Errorf("error = %q, want it to name the redacted repo", err)
	}
}

// The network mode is a recorded fact of the run: agentbox runs carry the
// mode argv used, unconfined runs carry none (not a fake "off").
func TestManifestRecordsSandboxNet(t *testing.T) {
	req := Request{
		Suite:     &suite.Suite{Name: "smoke", Entries: []suite.Entry{{Task: model.Task{ID: "t"}}}},
		Profiles:  []model.Profile{{Name: "p"}},
		Workspace: workspace.Git(),
		Sandbox:   sandbox.AgentboxWithNet(model.SandboxNetProxy),
	}
	m := req.manifest("run-1", time.Time{})
	if m.Sandbox != model.SandboxAgentbox || m.SandboxNet != model.SandboxNetProxy {
		t.Errorf("manifest sandbox = %s net = %s, want agentbox/proxy", m.Sandbox, m.SandboxNet)
	}
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"sandbox_net":"proxy"`) {
		t.Errorf("run.json manifest missing sandbox_net: %s", body)
	}

	req.Sandbox = sandbox.Agentbox()
	if got := req.manifest("run-2", time.Time{}).SandboxNet; got != model.SandboxNetOff {
		t.Errorf("default agentbox net = %s, want off", got)
	}

	req.Sandbox = sandbox.None()
	m = req.manifest("run-3", time.Time{})
	if m.SandboxNet != "" {
		t.Errorf("unconfined net = %q, want empty", m.SandboxNet)
	}
	body, _ = json.Marshal(m)
	if strings.Contains(string(body), "sandbox_net") {
		t.Errorf("unconfined manifest must omit sandbox_net: %s", body)
	}
}

// Relative artifact and cache paths used to break the run: git resolves them
// from the -C directory, so checkouts landed inside the cache repo. The run
// boundary now makes both absolute.
func TestExecuteAcceptsRelativePaths(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	mustGitInit(t, repo)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	task := model.Task{
		Schema:  1,
		ID:      "relative",
		Repo:    repo,
		Commit:  headCommit(t, repo),
		Prompt:  "make it fixed",
		Success: model.Step{Command: "git grep -q fixed -- main.go", Timeout: 30 * time.Second},
		Budgets: model.Budgets{WallTime: 30 * time.Second},
	}
	st, err := store.Open(filepath.Join(root, "gauntlet.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	t.Chdir(root)
	res, err := Execute(context.Background(), Request{
		Suite:         &suite.Suite{Name: "relative", Entries: []suite.Entry{{Task: task, SpecHash: "hash"}}},
		Profiles:      []model.Profile{{Name: "fake", Agent: "test-binary", Command: `"` + exe + `" -test.run=TestRunHelperAgent "{{prompt_file}}"`, Env: []string{"GAUNTLET_RUN_AGENT=1", "GAUNTLET_RUN_MODE=fix"}}},
		Trials:        1,
		Parallel:      1,
		Store:         st,
		Workspace:     workspace.Git(),
		Sandbox:       sandbox.None(),
		ArtifactsRoot: "runs",
		CacheDir:      "cache",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(res.Trials) != 1 || res.Trials[0].Outcome != model.Passed {
		t.Fatalf("trials = %+v", res.Trials)
	}
	if _, err := os.Stat(filepath.Join(root, "runs", res.Manifest.ID, "run.json")); err != nil {
		t.Errorf("run.json is not under the relative artifacts root: %v", err)
	}
}

// OnTrial receives exactly the completed trials: one call per trial saved
// by a worker, and none for not_run filler rows (covered by
// TestExecuteDoesNotCallOnTrialForNotRunFillers).
func TestExecuteCallsOnTrialForCompletedTrials(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	mustGitInit(t, repo)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	task := model.Task{
		Schema:    1,
		ID:        "fix-it",
		Repo:      repo,
		Commit:    headCommit(t, repo),
		Prompt:    "make it fixed",
		Success:   model.Step{Command: "git grep -q fixed -- main.go", Timeout: 30 * time.Second},
		Protected: []string{"**/*_test.go"},
		Budgets:   model.Budgets{WallTime: 30 * time.Second},
	}
	s := &suite.Suite{Name: "smoke", Entries: []suite.Entry{{Task: task, SpecHash: "spec-hash"}}}
	profile := model.Profile{
		Name:    "fake",
		Agent:   "test-binary",
		Command: `"` + exe + `" -test.run=TestRunHelperAgent "{{prompt_file}}"`,
		Env:     []string{"GAUNTLET_RUN_AGENT=1", "GAUNTLET_RUN_MODE=fix"},
	}

	st, err := store.Open(filepath.Join(root, "gauntlet.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	var mu sync.Mutex
	var seen []model.Trial
	res, err := Execute(context.Background(), Request{
		Suite:         s,
		Profiles:      []model.Profile{profile},
		Trials:        2,
		Parallel:      2,
		Store:         st,
		Workspace:     workspace.Git(),
		Sandbox:       sandbox.None(),
		ArtifactsRoot: filepath.Join(root, "runs"),
		CacheDir:      filepath.Join(root, "cache"),
		OnTrial: func(tr model.Trial) {
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, tr)
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(res.Trials) != 2 {
		t.Fatalf("trials = %d", len(res.Trials))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != len(res.Trials) {
		t.Fatalf("OnTrial calls = %d, want %d (one per completed trial)", len(seen), len(res.Trials))
	}
	for _, tr := range seen {
		if tr.Outcome == model.NotRun {
			t.Errorf("OnTrial called for a not_run filler row: %+v", tr)
		}
		if tr.TaskID != "fix-it" || tr.Profile != "fake" || tr.Outcome != model.Passed {
			t.Errorf("OnTrial trial = %+v", tr)
		}
	}
}

// cancelOnCreateRunStore cancels ctx right after the run row is created.
// A context cancelled before Execute would die earlier, in Prepare or
// CreateRun, before any filler row is scheduled; cancelling here means the
// workers never start, so every planned trial becomes a not_run filler.
type cancelOnCreateRunStore struct {
	store.Store
	cancel context.CancelFunc
}

func (s cancelOnCreateRunStore) CreateRun(ctx context.Context, m model.RunManifest) error {
	err := s.Store.CreateRun(ctx, m)
	s.cancel()
	return err
}

// TestExecuteDoesNotCallOnTrialForNotRunFillers is the companion to
// TestExecuteCallsOnTrialForCompletedTrials: trials that never started are
// saved as not_run fillers and must not be reported through OnTrial.
func TestExecuteDoesNotCallOnTrialForNotRunFillers(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	mustGitInit(t, repo)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	task := model.Task{
		Schema:    1,
		ID:        "fix-it",
		Repo:      repo,
		Commit:    headCommit(t, repo),
		Prompt:    "make it fixed",
		Success:   model.Step{Command: "git grep -q fixed -- main.go", Timeout: 30 * time.Second},
		Protected: []string{"**/*_test.go"},
		Budgets:   model.Budgets{WallTime: 30 * time.Second},
	}
	s := &suite.Suite{Name: "smoke", Entries: []suite.Entry{{Task: task, SpecHash: "spec-hash"}}}
	profile := model.Profile{
		Name:    "fake",
		Agent:   "test-binary",
		Command: `"` + exe + `" -test.run=TestRunHelperAgent "{{prompt_file}}"`,
		Env:     []string{"GAUNTLET_RUN_AGENT=1", "GAUNTLET_RUN_MODE=fix"},
	}

	st, err := store.Open(filepath.Join(root, "gauntlet.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var seen []model.Trial
	res, err := Execute(ctx, Request{
		Suite:         s,
		Profiles:      []model.Profile{profile},
		Trials:        2,
		Parallel:      1,
		Store:         cancelOnCreateRunStore{Store: st, cancel: cancel},
		Workspace:     workspace.Git(),
		Sandbox:       sandbox.None(),
		ArtifactsRoot: filepath.Join(root, "runs"),
		CacheDir:      filepath.Join(root, "cache"),
		OnTrial: func(tr model.Trial) {
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, tr)
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute error = %v, want context.Canceled", err)
	}
	if len(res.Trials) != 2 {
		t.Fatalf("trials = %d, want 2 not_run fillers", len(res.Trials))
	}
	for _, tr := range res.Trials {
		if tr.Outcome != model.NotRun {
			t.Errorf("trial outcome = %v, want not_run: %+v", tr.Outcome, tr)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 0 {
		t.Fatalf("OnTrial calls = %d, want 0 for not_run fillers: %+v", len(seen), seen)
	}
}

func mustGitInit(t *testing.T, dir string) {
	t.Helper()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main_test.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("-c", "user.name=gauntlet", "-c", "user.email=gauntlet@example.com", "commit", "-m", "init")
}

func spanAttributes(attrs []attribute.KeyValue) map[string]string {
	out := make(map[string]string, len(attrs))
	for _, kv := range attrs {
		out[string(kv.Key)] = kv.Value.Emit()
	}
	return out
}

func headCommit(t *testing.T, repo string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse: %v", err)
	}
	return strings.TrimSpace(string(out))
}
