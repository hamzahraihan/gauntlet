package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/store"
)

// seedRun writes one completed run with a single cell: `passed` passes and
// `failed` failures, so the aggregate has something honest to compare.
func seedRun(t *testing.T, path, id string, started time.Time, passed, failed int) {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	m := model.RunManifest{
		ID:        id,
		Suite:     "smoke",
		StartedAt: started,
		Status:    model.RunRunning,
		Trials:    passed + failed,
		Parallel:  1,
		Tasks:     []model.TaskRef{{ID: "t1", Commit: strings.Repeat("a", 40)}},
		Profiles:  []model.ProfileRef{{Name: "p1", Agent: "fake", Command: "fake {{prompt_file}}"}},
	}
	if err := st.CreateRun(ctx, m); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	for i := 0; i < passed+failed; i++ {
		outcome := model.Passed
		if i >= passed {
			outcome = model.Failed
		}
		tr := model.Trial{
			TaskID:    "t1",
			Profile:   "p1",
			Outcome:   outcome,
			Duration:  time.Second,
			Workspace: model.WorkspaceGitWorktree,
			Sandbox:   model.SandboxNone,
		}
		if err := st.SaveTrial(ctx, id, i, tr); err != nil {
			t.Fatalf("SaveTrial: %v", err)
		}
	}
	if err := st.FinishRun(ctx, id, model.RunCompleted, started.Add(time.Minute)); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
}

func TestBaselineSetThenCompareFindsRegression(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, ".gauntlet", "gauntlet.db")

	seedRun(t, path, "20260101T000000-aaaaaa", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 3, 0)
	seedRun(t, path, "20260102T000000-bbbbbb", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), 2, 1)

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"baseline", "set", "20260101T000000-aaaaaa"}, &out, &errOut); code != 0 {
		t.Fatalf("baseline set exit = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "smoke = 20260101T000000-aaaaaa") {
		t.Errorf("baseline output = %q", out.String())
	}

	out.Reset()
	errOut.Reset()
	code := runCLI([]string{"compare", "20260102T000000-bbbbbb"}, &out, &errOut)
	if code != 1 {
		t.Fatalf("compare exit = %d, want 1 for a regression; stderr = %s", code, errOut.String())
	}
	for _, want := range []string{"regressed", "-1.0", "1 regressed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("compare output missing %q:\n%s", want, out.String())
		}
	}
}

func TestCompareWithoutBaselineIsInvalid(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, ".gauntlet", "gauntlet.db")
	seedRun(t, path, "20260102T000000-bbbbbb", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), 2, 1)

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"compare", "20260102T000000-bbbbbb"}, &out, &errOut); code != 2 {
		t.Fatalf("compare exit = %d, want 2; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "no baseline") {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestBaselineRejectsAThinRun(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, ".gauntlet", "gauntlet.db")
	seedRun(t, path, "20260101T000000-dddddd", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 2, 0)

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"baseline", "set", "20260101T000000-dddddd"}, &out, &errOut); code != 2 {
		t.Fatalf("baseline set exit = %d, want 2; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "too thin") {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestCompareRejectsAnIncompleteCurrentRun(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, ".gauntlet", "gauntlet.db")
	seedRun(t, path, "20260101T000000-eeeeee", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 3, 0)
	seedRun(t, path, "20260102T000000-ffffff", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), 2, 1)

	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := st.FinishRun(context.Background(), "20260102T000000-ffffff", model.RunIncomplete, time.Now()); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	st.Close()

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"baseline", "set", "20260101T000000-eeeeee"}, &out, &errOut); code != 0 {
		t.Fatalf("baseline set exit = %d, stderr = %s", code, errOut.String())
	}
	errOut.Reset()
	if code := runCLI([]string{"compare", "20260102T000000-ffffff"}, &out, &errOut); code != 2 {
		t.Fatalf("compare exit = %d, want 2; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "only completed runs can be compared") {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestCompareUsesTheStoredSnapshotOverLiveRows(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, ".gauntlet", "gauntlet.db")
	baseID := "20260101T000000-111111"
	curID := "20260102T000000-222222"
	seedRun(t, path, baseID, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 3, 0)
	seedRun(t, path, curID, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), 3, 0)

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"baseline", "set", baseID}, &out, &errOut); code != 0 {
		t.Fatalf("baseline set exit = %d, stderr = %s", code, errOut.String())
	}

	// Freeze a forged snapshot: live rows still say 3/3. A snapshot that wins
	// must make the comparison "improved", not "clean".
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := st.SetBaseline(context.Background(), "smoke", baseID, []model.CellScore{{
		TaskID: "t1", Profile: "p1", Ran: 3, Passed: 1, PassRate: 1.0 / 3.0,
	}}, time.Now().UTC()); err != nil {
		t.Fatalf("SetBaseline: %v", err)
	}
	st.Close()

	out.Reset()
	errOut.Reset()
	if code := runCLI([]string{"compare", curID}, &out, &errOut); code != 0 {
		t.Fatalf("compare exit = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "improved") {
		t.Errorf("compare did not use the stored snapshot:\n%s", out.String())
	}
}

func TestBaselineRejectsARunWithNoCells(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, ".gauntlet", "gauntlet.db")
	seedRun(t, path, "20260101T000000-333333", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 0, 0)

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"baseline", "set", "20260101T000000-333333"}, &out, &errOut); code != 2 {
		t.Fatalf("baseline set exit = %d, want 2; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "no cells") {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestBaselineRejectsAnUnfinishedRun(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, ".gauntlet", "gauntlet.db")

	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := st.CreateRun(context.Background(), model.RunManifest{
		ID:        "20260101T000000-cccccc",
		Suite:     "smoke",
		StartedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Status:    model.RunRunning,
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	st.Close()

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"baseline", "set", "20260101T000000-cccccc"}, &out, &errOut); code != 2 {
		t.Fatalf("baseline set exit = %d, want 2; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "only completed runs") {
		t.Errorf("stderr = %q", errOut.String())
	}
}
