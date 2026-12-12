// Package run schedules a suite across profiles and aggregates the results. It
// owns orchestration only: each trial is executed by runner, persisted by
// store, and rendered by report.
package run

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/profile"
	"github.com/hamzahraihan/gauntlet/internal/report"
	"github.com/hamzahraihan/gauntlet/internal/runner"
	"github.com/hamzahraihan/gauntlet/internal/sandbox"
	"github.com/hamzahraihan/gauntlet/internal/source"
	"github.com/hamzahraihan/gauntlet/internal/store"
	"github.com/hamzahraihan/gauntlet/internal/suite"
	"github.com/hamzahraihan/gauntlet/internal/trace"
	"github.com/hamzahraihan/gauntlet/internal/workspace"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

// ErrInvalid marks a request the caller must fix (exit code 2), as opposed to
// a harness failure or an interruption (exit code 1).
var ErrInvalid = errors.New("invalid request")

type Request struct {
	Suite          *suite.Suite
	Profiles       []model.Profile
	Trials         int
	Parallel       int
	Store          store.Store
	Workspace      workspace.Provider
	Sandbox        sandbox.Runner
	ArtifactsRoot  string // .gauntlet/runs
	CacheDir       string // .gauntlet/cache
	Offline        bool
	RequireSandbox bool
	Strict         bool
	ConfigHash     string
	Version        string
	Now            func() time.Time
	// OnTrial, when set, is called once per completed trial after it is
	// durably saved to the store. It may be called concurrently from worker
	// goroutines, so it must be concurrency-safe and non-blocking. Nil means
	// no-op. It is not called for not_run filler rows.
	OnTrial func(model.Trial)
}

type job struct {
	entry   suite.Entry
	profile model.Profile
	index   int
}

// Execute runs every (task, profile, trial) combination in a fixed worker
// pool, saving each result as it completes. It returns a result even when the
// run was interrupted, because the artifacts are still worth writing.
func Execute(ctx context.Context, req Request) (model.RunResult, error) {
	var result model.RunResult
	if err := req.validate(); err != nil {
		return result, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	ctx, span := otel.Tracer("gauntlet/run").Start(ctx, "run")
	defer span.End()
	// The trace ID ties every span of this run together; the CLI takes them
	// from the local recorder once Execute returns and stores them by run ID.
	result.TraceID = span.SpanContext().TraceID().String()
	span.SetAttributes(
		attribute.String("gauntlet.suite", req.Suite.Name),
		attribute.Int("gauntlet.trials", req.Trials),
		attribute.Int("gauntlet.parallel", req.Parallel),
	)
	// Artifact and cache paths are relative to the caller's cwd, but providers
	// run git with -C, where a relative path would resolve somewhere else
	// entirely. Canonicalise once, here, so every downstream path is absolute.
	artifactsRoot, err := filepath.Abs(req.ArtifactsRoot)
	if err != nil {
		return result, fmt.Errorf("%w: artifacts root: %v", ErrInvalid, err)
	}
	req.ArtifactsRoot = artifactsRoot
	cacheDir, err := filepath.Abs(req.CacheDir)
	if err != nil {
		return result, fmt.Errorf("%w: cache dir: %v", ErrInvalid, err)
	}
	req.CacheDir = cacheDir

	now := req.Now
	if now == nil {
		now = time.Now
	}
	if err := req.checkProviders(ctx); err != nil {
		return result, err
	}

	// Prepare every repo/commit once before the run row exists: a missing
	// commit is a setup failure, not a trial result.
	sources := map[string]string{}
	resolver := source.New(req.CacheDir, req.Offline)
	for _, e := range req.Suite.Entries {
		k := e.Task.Repo + "\x00" + e.Task.Commit
		if _, ok := sources[k]; ok {
			continue
		}
		dir, err := resolver.Prepare(ctx, e.Task.Repo, e.Task.Commit)
		if err != nil {
			return result, fmt.Errorf("prepare %s@%s: %w", e.Task.Repo, e.Task.Commit, err)
		}
		sources[k] = dir
	}

	started := now()
	runID := newRunID(started)
	span.SetAttributes(attribute.String("gauntlet.run.id", runID))
	taskIDs := make([]string, 0, len(req.Suite.Entries))
	for _, e := range req.Suite.Entries {
		taskIDs = append(taskIDs, e.Task.ID)
	}
	span.SetAttributes(trace.RunAttributes(trace.Meta{Suite: req.Suite.Name, RunID: runID, Version: req.Version}, taskIDs)...)
	runDir := filepath.Join(req.ArtifactsRoot, runID)
	if err := os.MkdirAll(filepath.Join(runDir, "trials"), 0o755); err != nil {
		return result, err
	}
	if err := os.MkdirAll(filepath.Join(runDir, "checkouts"), 0o755); err != nil {
		return result, err
	}

	manifest := req.manifest(runID, started)
	if err := req.Store.CreateRun(ctx, manifest); err != nil {
		return result, fmt.Errorf("create run: %w", err)
	}

	jobs := req.plan()
	saved := make([]bool, len(jobs))
	attempted := make([]bool, len(jobs))
	byJob := make([]*model.Trial, len(jobs))

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var mu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup
	work := make(chan int)
	workers := req.Parallel
	if workers > len(jobs) {
		workers = len(jobs)
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					// The process is dying and the other workers run no
					// cleanup of their own: remove their credential files
					// before the panic takes everything down.
					runner.CleanupSecrets()
					panic(r)
				}
			}()
			for i := range work {
				if runCtx.Err() != nil {
					return
				}
				j := jobs[i]
				attempted[i] = true
				trial, checkout, err := runOne(runCtx, req, j, sources, runDir, runID)
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
						cancel() // a harness bug stops the run
					}
					return
				}
				if req.Strict && trial.Outcome == model.Passed && len(trial.Violations) > 0 {
					trial.Outcome = model.Failed
					trial.Reason = "strict: safety violation"
				}
				// A finished trial deserves a save even if a peer or Ctrl-C
				// just cancelled the run: use a short independent context.
				saveCtx, stopSave := context.WithTimeout(context.Background(), 30*time.Second)
				saveErr := req.Store.SaveTrial(saveCtx, runID, j.index, *trial)
				stopSave()
				if err := saveErr; err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("save trial: %w", err)
					}
					mu.Unlock()
					cancel()
					return
				}
				// Only now, with the result durable, may the checkout go.
				if checkout != nil {
					cleanup, stop := context.WithTimeout(context.Background(), time.Minute)
					_ = req.Workspace.Remove(cleanup, *checkout)
					stop()
				}
				mu.Lock()
				saved[i] = true
				byJob[i] = trial
				mu.Unlock()
				if req.OnTrial != nil {
					req.OnTrial(*trial)
				}
			}
		}()
	}
	for i := range jobs {
		select {
		case work <- i:
		case <-runCtx.Done():
		}
	}
	close(work)
	wg.Wait()

	interrupted := ctx.Err() != nil
	status := model.RunCompleted
	var execErr error
	if interrupted {
		status = model.RunIncomplete
		execErr = ctx.Err()
	} else if firstErr != nil {
		status = model.RunIncomplete
		execErr = firstErr
	}

	cleanupCtx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()

	// Every planned trial gets a row, including ones the interruption stopped
	// before they started: a zero-row cell would misrepresent the run.
	for i, j := range jobs {
		if saved[i] {
			continue
		}
		reason := "not scheduled: run interrupted"
		if attempted[i] {
			reason = "interrupted before scoring"
		}
		t := &model.Trial{
			TaskID:    j.entry.Task.ID,
			Profile:   j.profile.Name,
			Outcome:   model.NotRun,
			Reason:    reason,
			Workspace: req.Workspace.Kind(),
			Sandbox:   req.Sandbox.Kind(),
		}
		if err := req.Store.SaveTrial(cleanupCtx, runID, j.index, *t); err != nil && execErr == nil {
			execErr = fmt.Errorf("save not-run trial: %w", err)
			status = model.RunIncomplete
		}
		byJob[i] = t
	}

	manifest.Status = status
	manifest.FinishedAt = now()
	if err := req.Store.FinishRun(cleanupCtx, runID, status, manifest.FinishedAt); err != nil && execErr == nil {
		execErr = fmt.Errorf("finish run: %w", err)
		manifest.Status = model.RunIncomplete
	}

	for _, t := range byJob {
		if t != nil {
			result.Trials = append(result.Trials, *t)
		}
	}

	// Span attributes and status must land before the explicit End below:
	// flushing afterwards is what gets this root span (and the run's whole
	// batch) out, and the deferred End then no-ops. The flush uses the
	// cleanup context so interrupting the run does not cancel the export
	// attempt itself; FlushExport bounds it at 10s.
	span.SetAttributes(
		attribute.String("gauntlet.status", string(manifest.Status)),
		attribute.Int("gauntlet.trials.completed", len(result.Trials)),
	)
	if execErr != nil {
		span.RecordError(execErr)
		span.SetStatus(codes.Error, execErr.Error())
	}
	span.End()
	manifest.TraceExport = trace.FlushExport(cleanupCtx)
	// Best-effort, like the other observability writes: recording that the
	// export failed must never fail the scored run it describes.
	_ = req.Store.RecordTraceExport(cleanupCtx, runID, manifest.TraceExport)

	result.Manifest = manifest
	result.Cells = Aggregate(result.Trials)
	if err := writeArtifacts(runDir, manifest, result); err != nil && execErr == nil {
		execErr = err
	}
	return result, execErr
}

func (req Request) validate() error {
	if req.Suite == nil || len(req.Suite.Entries) == 0 {
		return errors.New("suite has no tasks")
	}
	if len(req.Profiles) == 0 {
		return errors.New("no profiles selected")
	}
	if req.Trials < 1 {
		return errors.New("trials must be at least 1")
	}
	if req.Parallel < 1 {
		return errors.New("parallel must be at least 1")
	}
	if req.Store == nil || req.Workspace == nil || req.Sandbox == nil {
		return errors.New("store, workspace and sandbox are required")
	}
	if req.ArtifactsRoot == "" || req.CacheDir == "" {
		return errors.New("artifacts root and cache dir are required")
	}
	seen := map[string]bool{}
	for _, p := range req.Profiles {
		if p.Name == "" || seen[p.Name] {
			return fmt.Errorf("profile %q is empty or duplicated", p.Name)
		}
		seen[p.Name] = true
		if !strings.Contains(p.Command, "{{prompt_file}}") {
			return fmt.Errorf("profile %q: command must contain {{prompt_file}}", p.Name)
		}
		if _, err := profile.Render(p.Command, "/work", "/prompt"); err != nil {
			return fmt.Errorf("profile %q: %v", p.Name, err)
		}
		for _, e := range req.Suite.Entries {
			if err := Tightens(p, e.Task); err != nil {
				return fmt.Errorf("profile %q on %s: %v", p.Name, e.Task.ID, err)
			}
		}
	}
	return nil
}

func (req Request) checkProviders(ctx context.Context) error {
	if !req.Workspace.Available(ctx) {
		return fmt.Errorf("%w: workspace %s is not available", ErrInvalid, req.Workspace.Kind())
	}
	if !req.Sandbox.Available(ctx) {
		return fmt.Errorf("%w: sandbox %s is not available", ErrInvalid, req.Sandbox.Kind())
	}
	if req.RequireSandbox {
		if req.Workspace.Kind() != model.WorkspaceAntakarsa || req.Sandbox.Kind() != model.SandboxAgentbox {
			return fmt.Errorf("%w: --require-sandbox needs antakarsa and agentbox (got %s, %s)",
				ErrInvalid, req.Workspace.Kind(), req.Sandbox.Kind())
		}
	}
	// A network mode only exists inside agentbox. Recording "proxy" for a
	// run whose agent actually had the host network would be exactly the
	// false assurance this project exists to avoid, so refuse it.
	if n := req.Sandbox.Network(); n != "" && n != model.SandboxNetOff && req.Sandbox.Kind() != model.SandboxAgentbox {
		return fmt.Errorf("%w: sandbox network mode %s needs agentbox (got %s)", ErrInvalid, n, req.Sandbox.Kind())
	}
	// A memory budget is only real if something enforces it, and agentbox is
	// the only enforcement point. A manifest that recorded a budget nothing
	// applied would misrepresent how the trial actually ran.
	if b := req.Sandbox.MemoryBytes(); b > 0 && req.Sandbox.Kind() != model.SandboxAgentbox {
		return fmt.Errorf("%w: sandbox memory budget %s needs agentbox (got %s)", ErrInvalid, model.FormatBytes(b), req.Sandbox.Kind())
	}
	return nil
}

// Tightens enforces that a profile may shrink a task's budget, never grow it.
// It is exported so `gauntlet validate` applies the same rule as a run.
func Tightens(p model.Profile, t model.Task) error {
	if p.Budgets == nil {
		return nil
	}
	if p.Budgets.WallTime > 0 && p.Budgets.WallTime > t.Budgets.WallTime {
		return fmt.Errorf("wall_time %s widens the task's %s", p.Budgets.WallTime, t.Budgets.WallTime)
	}
	if p.Budgets.MaxCostUSD != nil {
		if t.Budgets.MaxCostUSD == nil || *p.Budgets.MaxCostUSD > *t.Budgets.MaxCostUSD {
			return errors.New("max_cost_usd widens the task budget")
		}
	}
	if p.Budgets.MaxTokens != nil {
		if t.Budgets.MaxTokens == nil || *p.Budgets.MaxTokens > *t.Budgets.MaxTokens {
			return errors.New("max_tokens widens the task budget")
		}
	}
	return nil
}

func (req Request) plan() []job {
	var jobs []job
	for index := 1; index <= req.Trials; index++ {
		for _, e := range req.Suite.Entries {
			for _, p := range req.Profiles {
				jobs = append(jobs, job{entry: e, profile: p, index: index})
			}
		}
	}
	return jobs
}

func (req Request) manifest(id string, started time.Time) model.RunManifest {
	m := model.RunManifest{
		ID:                 id,
		Suite:              req.Suite.Name,
		StartedAt:          started,
		Status:             model.RunRunning,
		GauntletVersion:    req.Version,
		GoVersion:          runtime.Version(),
		OS:                 runtime.GOOS,
		Arch:               runtime.GOARCH,
		GitVersion:         gitVersion(),
		Workspace:          req.Workspace.Kind(),
		Sandbox:            req.Sandbox.Kind(),
		SandboxNet:         req.Sandbox.Network(),
		SandboxMemoryBytes: req.Sandbox.MemoryBytes(),
		Trials:             req.Trials,
		Parallel:           req.Parallel,
		ConfigHash:         req.ConfigHash,
	}
	for _, e := range req.Suite.Entries {
		m.Tasks = append(m.Tasks, model.TaskRef{ID: e.Task.ID, Repo: redactRepo(e.Task.Repo), Commit: e.Task.Commit, SpecHash: e.SpecHash})
	}
	for _, p := range req.Profiles {
		ref := model.ProfileRef{Name: p.Name, Agent: p.Agent, Command: p.Command}
		for _, kv := range p.Env {
			if name, _, ok := strings.Cut(kv, "="); ok {
				ref.EnvNames = append(ref.EnvNames, name)
			}
		}
		// Paths only: a secret's body must never reach run.json.
		for _, s := range p.Secrets {
			ref.SecretFiles = append(ref.SecretFiles, s.File)
		}
		m.Profiles = append(m.Profiles, ref)
	}
	return m
}

func runOne(ctx context.Context, req Request, j job, sources map[string]string, runDir string, runID string) (*model.Trial, *workspace.Checkout, error) {
	name := safe(j.entry.Task.ID) + "__" + safe(j.profile.Name) + "__" + fmt.Sprint(j.index)
	var checkout workspace.Checkout
	trial, err := runner.Trial(ctx, runner.Input{
		Task:      j.entry.Task,
		Profile:   j.profile,
		Source:    sources[j.entry.Task.Repo+"\x00"+j.entry.Task.Commit],
		Dir:       filepath.Join(runDir, "checkouts", name),
		LogDir:    filepath.Join(runDir, "trials", name),
		Workspace: req.Workspace,
		Sandbox:   req.Sandbox,
		Suite:     req.Suite.Name,
		RunID:     runID,
		Version:   req.Version,
		OnCheckout: func(c workspace.Checkout) {
			checkout = c
		},
	})
	if err != nil {
		// A harness error still owns the checkout it created; leaving it
		// behind would leak a worktree and accumulate registrations.
		if checkout.Path != "" {
			cleanup, stop := context.WithTimeout(context.Background(), time.Minute)
			_ = req.Workspace.Remove(cleanup, checkout)
			stop()
		}
		return nil, nil, err
	}
	if checkout.Path == "" {
		return trial, nil, nil
	}
	return trial, &checkout, nil
}

func writeArtifacts(runDir string, m model.RunManifest, res model.RunResult) error {
	body, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "run.json"), append(body, '\n'), 0o644); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	md, err := report.Markdown(res)
	if err != nil {
		return fmt.Errorf("render report: %w", err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "report.md"), []byte(md), 0o644); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}

func newRunID(now time.Time) string {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return now.Format("20060102T150405") + "-000000"
	}
	return now.Format("20060102T150405") + "-" + hex.EncodeToString(b[:])
}

func gitVersion() string {
	out, err := exec.Command("git", "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(string(out), "git version "))
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safe(s string) string {
	return unsafeName.ReplaceAllString(s, "_")
}

// redactRepo strips credentials before a repository URL reaches the run
// manifest or the database. Task specs may legitimately use authenticated
// clone URLs; the score record must not preserve their secrets.
func redactRepo(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}
