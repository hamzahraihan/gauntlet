package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

func newTestStore(t *testing.T) *sqliteStore {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gauntlet.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	s, ok := st.(*sqliteStore)
	if !ok {
		t.Fatalf("Open returned %T, want *sqliteStore", st)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

func testManifest(id string, started time.Time) model.RunManifest {
	return model.RunManifest{
		ID:              id,
		Suite:           "smoke",
		StartedAt:       started,
		Status:          model.RunRunning,
		GauntletVersion: "dev",
		GoVersion:       "go1.27.1",
		OS:              "windows",
		Arch:            "amd64",
		GitVersion:      "git version 2.50.0",
		Workspace:       model.WorkspaceGitWorktree,
		Sandbox:         model.SandboxNone,
		Trials:          2,
		Parallel:        1,
		ConfigHash:      "config-hash",
		Tasks: []model.TaskRef{
			{ID: "t1", Commit: strings.Repeat("a", 40), SpecHash: "spec-1"},
		},
		Profiles: []model.ProfileRef{
			{Name: "p1", Agent: "opencode", Command: "opencode run {{prompt_file}}", EnvNames: []string{"HOME"}},
		},
	}
}

func TestOpenCreatesParentDirectories(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "deeper", "gauntlet.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	ctx := context.Background()
	if err := st.CreateRun(ctx, testManifest("run-1", time.Now())); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := st.Load(ctx, "run-1"); err != nil {
		t.Fatalf("Load after Open in nested directory: %v", err)
	}
}

func TestRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	started := time.Date(2026, 12, 4, 9, 30, 0, 123456789, time.UTC)
	finished := started.Add(90 * time.Second)
	manifest := testManifest("20261204T093000-abcdef", started)

	if err := s.CreateRun(ctx, manifest); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	// Index 0 is deliberately saved after index 1: Load must sort by task id.
	trialB := model.Trial{
		TaskID:    "t2",
		Profile:   "p1",
		Outcome:   model.Tampered,
		Reason:    "changed protected path(s): testdata/golden.txt",
		Duration:  2500 * time.Millisecond,
		Diff:      model.Diff{Files: 1, Added: 1, Removed: 4},
		Tampered:  []string{"testdata/golden.txt"},
		Steps:     []model.StepRun{{Name: "agent", Command: "opencode run", ExitCode: 0, Duration: 2 * time.Second, LogPath: "agent.log"}},
		Prompt:    "trials/t2/prompt.txt",
		Workspace: model.WorkspaceAntakarsa,
		Sandbox:   model.SandboxAgentbox,
		CostUSD:   f64(0.42),
		Tokens:    intPtr(1234),
		Violations: []model.Violation{{
			Kind: "fs", Path: "testdata", Operation: "write", Raw: "operation not permitted",
		}},
	}
	trialA := model.Trial{
		TaskID:   "t1",
		Profile:  "p1",
		Outcome:  model.Passed,
		Duration: 1500 * time.Millisecond,
		Diff:     model.Diff{Files: 2, Added: 5, Removed: 1},
		Steps: []model.StepRun{
			{Name: "setup", Command: "go mod download", ExitCode: 0, Duration: 300 * time.Millisecond, LogPath: "setup.log"},
			{Name: "agent", Command: "opencode run", ExitCode: 0, Duration: time.Second, LogPath: "agent.log"},
		},
		Prompt:    "trials/t1/prompt.txt",
		Workspace: model.WorkspaceGitWorktree,
		Sandbox:   model.SandboxNone,
	}

	if err := s.SaveTrial(ctx, manifest.ID, 1, trialB); err != nil {
		t.Fatalf("SaveTrial B: %v", err)
	}
	if err := s.SaveTrial(ctx, manifest.ID, 0, trialA); err != nil {
		t.Fatalf("SaveTrial A: %v", err)
	}
	if err := s.FinishRun(ctx, manifest.ID, model.RunCompleted, finished); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}

	// Unknown metrics stay NULL so the report can show n/a instead of a fake
	// free run; reported metrics are stored as-is.
	var cost sql.NullFloat64
	var tokens sql.NullInt64
	if err := s.db.QueryRowContext(ctx,
		`SELECT cost_usd, tokens FROM trials WHERE run_id = ? AND task_id = ? AND profile = ? AND trial_index = ?`,
		manifest.ID, "t1", "p1", 0,
	).Scan(&cost, &tokens); err != nil {
		t.Fatalf("query nullable columns: %v", err)
	}
	if cost.Valid || tokens.Valid {
		t.Errorf("unreported cost/tokens = %v/%v, want NULL/NULL", cost, tokens)
	}

	if err := s.db.QueryRowContext(ctx,
		`SELECT cost_usd, tokens FROM trials WHERE run_id = ? AND task_id = ? AND profile = ? AND trial_index = ?`,
		manifest.ID, "t2", "p1", 1,
	).Scan(&cost, &tokens); err != nil {
		t.Fatalf("query populated columns: %v", err)
	}
	if !cost.Valid || cost.Float64 != 0.42 {
		t.Errorf("reported cost = %v, want 0.42", cost)
	}
	if !tokens.Valid || tokens.Int64 != 1234 {
		t.Errorf("reported tokens = %v, want 1234", tokens)
	}

	got, err := s.Load(ctx, manifest.ID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got.Manifest.ID != manifest.ID || got.Manifest.Suite != manifest.Suite {
		t.Errorf("manifest identity = %q/%q, want %q/%q",
			got.Manifest.ID, got.Manifest.Suite, manifest.ID, manifest.Suite)
	}
	if got.Manifest.Status != model.RunCompleted {
		t.Errorf("manifest status = %q, want %q", got.Manifest.Status, model.RunCompleted)
	}
	if !got.Manifest.FinishedAt.Equal(finished) {
		t.Errorf("finished_at = %s, want %s", got.Manifest.FinishedAt, finished)
	}
	if !got.Manifest.StartedAt.Equal(started) {
		t.Errorf("started_at = %s, want %s", got.Manifest.StartedAt, started)
	}
	if got.Manifest.Trials != manifest.Trials || got.Manifest.Parallel != manifest.Parallel {
		t.Errorf("manifest trials/parallel = %d/%d, want %d/%d",
			got.Manifest.Trials, got.Manifest.Parallel, manifest.Trials, manifest.Parallel)
	}
	if !reflect.DeepEqual(got.Manifest.Tasks, manifest.Tasks) {
		t.Errorf("manifest tasks = %+v, want %+v", got.Manifest.Tasks, manifest.Tasks)
	}
	if !reflect.DeepEqual(got.Manifest.Profiles, manifest.Profiles) {
		t.Errorf("manifest profiles = %+v, want %+v", got.Manifest.Profiles, manifest.Profiles)
	}
	if got.Cells != nil {
		t.Errorf("Load returned %d cells, want nil (aggregation belongs to the caller)", len(got.Cells))
	}

	wantTrials := []model.Trial{trialA, trialB}
	if !reflect.DeepEqual(got.Trials, wantTrials) {
		t.Errorf("trials = %+v, want %+v", got.Trials, wantTrials)
	}
}

func TestSaveTrialUpsertReplaces(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	runID := "run-upsert"
	if err := s.CreateRun(ctx, testManifest(runID, time.Now())); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	first := model.Trial{
		TaskID: "t1", Profile: "p1", Outcome: model.Failed,
		Reason: "success command exited 1", Duration: 4 * time.Second,
		Diff:      model.Diff{Files: 1, Added: 2, Removed: 3},
		Workspace: model.WorkspaceGitWorktree, Sandbox: model.SandboxNone,
		CostUSD: f64(0.10), Tokens: intPtr(100),
	}
	if err := s.SaveTrial(ctx, runID, 0, first); err != nil {
		t.Fatalf("SaveTrial first: %v", err)
	}

	// A retry after a crash must replace the row, not duplicate it or fail.
	replacement := model.Trial{
		TaskID: "t1", Profile: "p1", Outcome: model.Passed,
		Duration:  6 * time.Second,
		Diff:      model.Diff{Files: 4, Added: 9, Removed: 0},
		Steps:     []model.StepRun{{Name: "success", Command: "go test ./...", ExitCode: 0, Duration: 2 * time.Second, LogPath: "success.log"}},
		Workspace: model.WorkspaceGitWorktree, Sandbox: model.SandboxNone,
	}
	if err := s.SaveTrial(ctx, runID, 0, replacement); err != nil {
		t.Fatalf("SaveTrial replacement: %v", err)
	}

	got, err := s.Load(ctx, runID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Trials) != 1 {
		t.Fatalf("got %d trials, want 1", len(got.Trials))
	}
	if !reflect.DeepEqual(got.Trials[0], replacement) {
		t.Errorf("trial = %+v, want %+v", got.Trials[0], replacement)
	}

	var rows int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM trials WHERE run_id = ?`, runID).Scan(&rows); err != nil {
		t.Fatalf("count trials: %v", err)
	}
	if rows != 1 {
		t.Errorf("row count = %d, want 1", rows)
	}

	var cost sql.NullFloat64
	var tokens sql.NullInt64
	if err := s.db.QueryRowContext(ctx,
		`SELECT cost_usd, tokens FROM trials WHERE run_id = ?`, runID,
	).Scan(&cost, &tokens); err != nil {
		t.Fatalf("query replaced nullable columns: %v", err)
	}
	if cost.Valid || tokens.Valid {
		t.Errorf("replaced cost/tokens = %v/%v, want NULL/NULL", cost, tokens)
	}
}

func TestLoadUnknownRun(t *testing.T) {
	s := newTestStore(t)
	_, err := s.Load(context.Background(), "does-not-exist")
	if !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("Load unknown = %v, want ErrRunNotFound", err)
	}
}

func TestRecordTraceExportPatchesManifest(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	started := time.Date(2026, 12, 4, 9, 30, 0, 0, time.UTC)
	manifest := testManifest("run-trace-export", started)

	if err := s.CreateRun(ctx, manifest); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	// A manifest written before the field existed (empty TraceExport)
	// loads with the outcome unset.
	got, err := s.Load(ctx, manifest.ID)
	if err != nil {
		t.Fatalf("Load before patch: %v", err)
	}
	if got.Manifest.TraceExport != "" {
		t.Errorf("TraceExport before patch = %q, want empty", got.Manifest.TraceExport)
	}

	if err := s.FinishRun(ctx, manifest.ID, model.RunCompleted, started.Add(time.Minute)); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	if err := s.RecordTraceExport(ctx, manifest.ID, model.TraceExportOK); err != nil {
		t.Fatalf("RecordTraceExport ok: %v", err)
	}
	got, err = s.Load(ctx, manifest.ID)
	if err != nil {
		t.Fatalf("Load after patch: %v", err)
	}
	if got.Manifest.TraceExport != model.TraceExportOK {
		t.Errorf("TraceExport = %q, want %q", got.Manifest.TraceExport, model.TraceExportOK)
	}
	// The patch must not disturb the rest of the manifest or the
	// lifecycle columns Load overlays status/finished from.
	if got.Manifest.ID != manifest.ID || got.Manifest.Suite != manifest.Suite ||
		got.Manifest.Status != model.RunCompleted || !reflect.DeepEqual(got.Manifest.Tasks, manifest.Tasks) {
		t.Errorf("manifest after patch = %+v, want identity/status/tasks preserved", got.Manifest)
	}

	// A later recording replaces the earlier outcome.
	if err := s.RecordTraceExport(ctx, manifest.ID, model.TraceExportFailed); err != nil {
		t.Fatalf("RecordTraceExport failed: %v", err)
	}
	got, err = s.Load(ctx, manifest.ID)
	if err != nil {
		t.Fatalf("Load after re-patch: %v", err)
	}
	if got.Manifest.TraceExport != model.TraceExportFailed {
		t.Errorf("TraceExport after re-patch = %q, want %q", got.Manifest.TraceExport, model.TraceExportFailed)
	}

	if err := s.RecordTraceExport(ctx, "does-not-exist", model.TraceExportOK); !errors.Is(err, ErrRunNotFound) {
		t.Errorf("RecordTraceExport unknown run = %v, want ErrRunNotFound", err)
	}
	if err := s.RecordTraceExport(ctx, "", model.TraceExportOK); err == nil {
		t.Error("RecordTraceExport with empty run id = nil, want error")
	}
}

func TestLatestSkipsRunning(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)

	completed := testManifest("run-completed", base)
	if err := s.CreateRun(ctx, completed); err != nil {
		t.Fatalf("CreateRun completed: %v", err)
	}
	if err := s.FinishRun(ctx, completed.ID, model.RunCompleted, base.Add(time.Minute)); err != nil {
		t.Fatalf("FinishRun completed: %v", err)
	}

	// A later run that crashed without finishing must not win Latest.
	running := testManifest("run-running", base.Add(time.Hour))
	if err := s.CreateRun(ctx, running); err != nil {
		t.Fatalf("CreateRun running: %v", err)
	}

	if got, err := s.Latest(ctx); err != nil {
		t.Fatalf("Latest: %v", err)
	} else if got != completed.ID {
		t.Errorf("Latest = %q, want %q (running run skipped)", got, completed.ID)
	}

	// Interrupted runs are not "running" and must be selectable.
	incomplete := testManifest("run-incomplete", base.Add(2*time.Hour))
	if err := s.CreateRun(ctx, incomplete); err != nil {
		t.Fatalf("CreateRun incomplete: %v", err)
	}
	if err := s.FinishRun(ctx, incomplete.ID, model.RunIncomplete, base.Add(2*time.Hour+time.Minute)); err != nil {
		t.Fatalf("FinishRun incomplete: %v", err)
	}
	if got, err := s.Latest(ctx); err != nil {
		t.Fatalf("Latest after incomplete: %v", err)
	} else if got != incomplete.ID {
		t.Errorf("Latest = %q, want %q", got, incomplete.ID)
	}

	// Only running residue: no latest result exists.
	onlyRunning := newTestStore(t)
	if err := onlyRunning.CreateRun(ctx, testManifest("still-running", base)); err != nil {
		t.Fatalf("CreateRun still-running: %v", err)
	}
	if got, err := onlyRunning.Latest(ctx); !errors.Is(err, ErrRunNotFound) {
		t.Errorf("Latest on running-only store = (%q, %v), want ErrRunNotFound", got, err)
	}
}

func TestLatestOrdersSubsecondStartTimes(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	second := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

	early := testManifest("run-early", second)
	if err := s.CreateRun(ctx, early); err != nil {
		t.Fatalf("CreateRun early: %v", err)
	}
	if err := s.FinishRun(ctx, early.ID, model.RunCompleted, second.Add(time.Minute)); err != nil {
		t.Fatalf("FinishRun early: %v", err)
	}
	late := testManifest("run-late", second.Add(500*time.Millisecond))
	if err := s.CreateRun(ctx, late); err != nil {
		t.Fatalf("CreateRun late: %v", err)
	}
	if err := s.FinishRun(ctx, late.ID, model.RunCompleted, second.Add(time.Minute)); err != nil {
		t.Fatalf("FinishRun late: %v", err)
	}

	got, err := s.Latest(ctx)
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if got != late.ID {
		t.Errorf("Latest = %q, want %q: subsecond start times must order chronologically", got, late.ID)
	}
}

func TestListOrdersByStartedAt(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 4, 7, 0, 0, 0, time.UTC)

	for _, r := range []struct {
		id      string
		started time.Time
	}{
		{"run-3", base.Add(3 * time.Hour)},
		{"run-1", base.Add(time.Hour)},
		{"run-2", base.Add(2 * time.Hour)},
	} {
		if err := s.CreateRun(ctx, testManifest(r.id, r.started)); err != nil {
			t.Fatalf("CreateRun %s: %v", r.id, err)
		}
	}

	got, err := s.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := []string{"run-1", "run-2", "run-3"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("List = %v, want %v", got, want)
	}

	empty := newTestStore(t)
	got, err = empty.List(ctx)
	if err != nil {
		t.Fatalf("List empty: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("List empty = %v, want no ids", got)
	}
}

func TestConcurrentSaveTrial(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	runID := "run-concurrent"
	if err := s.CreateRun(ctx, testManifest(runID, time.Now())); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	const n = 12
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = s.SaveTrial(ctx, runID, i, model.Trial{
				TaskID: "t1", Profile: "p1", Outcome: model.Passed,
				Duration:  time.Duration(i) * time.Millisecond,
				Diff:      model.Diff{Files: i},
				Workspace: model.WorkspaceGitWorktree, Sandbox: model.SandboxNone,
			})
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("concurrent SaveTrial %d: %v", i, err)
		}
	}

	got, err := s.Load(ctx, runID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Trials) != n {
		t.Fatalf("got %d trials, want %d", len(got.Trials), n)
	}
	for i, trial := range got.Trials {
		if trial.Duration != time.Duration(i)*time.Millisecond {
			t.Errorf("trial %d duration = %s, want %s", i, trial.Duration, time.Duration(i)*time.Millisecond)
		}
	}
}

func f64(v float64) *float64 { return &v }

func intPtr(v int) *int { return &v }

func TestBaselineSetGetAndReplace(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	if _, err := st.Baseline(ctx, "smoke"); !errors.Is(err, ErrNoBaseline) {
		t.Fatalf("Baseline before set = %v, want ErrNoBaseline", err)
	}

	first := testManifest("20260101T000000-aaaaaa", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	second := testManifest("20260102T000000-bbbbbb", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	for _, m := range []model.RunManifest{first, second} {
		if err := st.CreateRun(ctx, m); err != nil {
			t.Fatalf("CreateRun(%s): %v", m.ID, err)
		}
	}

	cells := []model.CellScore{{TaskID: "t1", Profile: "p1", Passed: 2, Ran: 3, PassRate: 2.0 / 3.0}}
	at := time.Date(2026, 1, 3, 4, 5, 6, 0, time.UTC)
	if err := st.SetBaseline(ctx, "smoke", first.ID, cells, at); err != nil {
		t.Fatalf("SetBaseline: %v", err)
	}
	got, err := st.Baseline(ctx, "smoke")
	if err != nil {
		t.Fatalf("Baseline: %v", err)
	}
	if got.RunID != first.ID || !got.At.Equal(at) {
		t.Errorf("Baseline = %s at %s, want %s at %s", got.RunID, got.At, first.ID, at)
	}
	if len(got.Cells) != 1 || got.Cells[0].Passed != 2 || got.Cells[0].Ran != 3 {
		t.Errorf("Baseline cells = %+v", got.Cells)
	}

	if err := st.SetBaseline(ctx, "smoke", second.ID, []model.CellScore{{TaskID: "t1", Profile: "p1", Passed: 3, Ran: 3}}, at.Add(time.Hour)); err != nil {
		t.Fatalf("SetBaseline replace: %v", err)
	}
	got, err = st.Baseline(ctx, "smoke")
	if err != nil {
		t.Fatalf("Baseline after replace: %v", err)
	}
	if got.RunID != second.ID {
		t.Errorf("Baseline after replace = %s, want %s", got.RunID, second.ID)
	}
	if len(got.Cells) != 1 || got.Cells[0].Passed != 3 {
		t.Errorf("snapshot did not replace: %+v", got.Cells)
	}
}

func TestBaselineRejectsUnknownRun(t *testing.T) {
	st := newTestStore(t)
	if err := st.SetBaseline(context.Background(), "smoke", "missing", nil, time.Now()); err == nil {
		t.Fatal("SetBaseline accepted a run that does not exist")
	}
}

func TestSpansRoundTrip(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	started := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	if err := st.CreateRun(ctx, testManifest("run-1", started)); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	root := model.Span{
		TraceID: "t1", SpanID: "a", Name: "run",
		Start: started, End: started.Add(4 * time.Second), Status: "Unset",
	}
	child := model.Span{
		TraceID: "t1", SpanID: "b", ParentID: "a", Name: "trial",
		Start: started.Add(time.Second), End: started.Add(2 * time.Second),
		Status:     "Error: boom",
		Attributes: map[string]string{"gauntlet.task": "go-empty-input"},
	}
	if err := st.SaveSpans(ctx, "run-1", []model.Span{child, root}); err != nil {
		t.Fatalf("SaveSpans: %v", err)
	}

	got, err := st.LoadSpans(ctx, "run-1")
	if err != nil {
		t.Fatalf("LoadSpans: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("LoadSpans returned %d spans, want 2", len(got))
	}
	// Ordered by start time, not insertion order.
	if got[0].SpanID != "a" || got[1].SpanID != "b" {
		t.Fatalf("LoadSpans order = %s, %s; want a, b", got[0].SpanID, got[1].SpanID)
	}
	if !got[0].Start.Equal(root.Start) || !got[0].End.Equal(root.End) {
		t.Errorf("root times = %v..%v, want %v..%v", got[0].Start, got[0].End, root.Start, root.End)
	}
	if got[1].ParentID != "a" || got[1].Status != "Error: boom" ||
		got[1].Attributes["gauntlet.task"] != "go-empty-input" {
		t.Errorf("child = %+v, want parent a, error status and attributes", got[1])
	}

	// The upsert replaces by (run, span) instead of duplicating.
	if err := st.SaveSpans(ctx, "run-1", []model.Span{child}); err != nil {
		t.Fatalf("SaveSpans again: %v", err)
	}
	got, err = st.LoadSpans(ctx, "run-1")
	if err != nil {
		t.Fatalf("LoadSpans again: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("after upsert LoadSpans returned %d spans, want 2", len(got))
	}

	empty, err := st.LoadSpans(ctx, "missing")
	if err != nil {
		t.Fatalf("LoadSpans(missing): %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("LoadSpans(missing) = %v, want none", empty)
	}
}
