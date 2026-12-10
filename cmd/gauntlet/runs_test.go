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

// runs lists recorded runs newest first; an empty store is a message, not an
// error, and extra arguments are rejected.
func TestRunsCleanMarksAbandonedRuns(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, ".gauntlet", "gauntlet.db")

	// One completed run via seedRun, plus one created but never finished:
	// the shape an interrupted recording leaves in the store.
	seedRun(t, path, "20260101T000000-aaaaaa", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 1, 0)

	ctx := context.Background()
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	running := model.RunManifest{
		ID:        "20260103T000000-cccccc",
		Suite:     "smoke",
		StartedAt: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC),
		Status:    model.RunRunning,
		Trials:    1,
		Parallel:  1,
		Tasks:     []model.TaskRef{{ID: "t1", Commit: strings.Repeat("a", 40)}},
		Profiles:  []model.ProfileRef{{Name: "p1", Agent: "fake", Command: "fake {{prompt_file}}"}},
	}
	if err := st.CreateRun(ctx, running); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"runs", "--clean"}, &out, &errOut); code != 0 {
		t.Fatalf("runs --clean exit %d, stderr %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "marked 1 abandoned run(s) incomplete") {
		t.Errorf("output missing marked count:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "incomplete") || !strings.Contains(out.String(), "completed") {
		t.Errorf("listing should show incomplete and completed:\n%s", out.String())
	}

	st, err = store.Open(path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	res, err := st.Load(ctx, "20260103T000000-cccccc")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if res.Manifest.Status != model.RunIncomplete {
		t.Errorf("cleaned run status = %q, want %q", res.Manifest.Status, model.RunIncomplete)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	out.Reset()
	errOut.Reset()
	if code := runCLI([]string{"runs", "--clean"}, &out, &errOut); code != 0 {
		t.Fatalf("second runs --clean exit %d, stderr %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "marked 0 abandoned") {
		t.Errorf("second clean should mark nothing:\n%s", out.String())
	}
}

func TestRunsListsNewestFirst(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, ".gauntlet", "gauntlet.db")

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"runs"}, &out, &errOut); code != 0 {
		t.Fatalf("runs empty exit = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "No runs recorded.") {
		t.Errorf("empty output = %q, want %q", out.String(), "No runs recorded.")
	}

	seedRun(t, path, "20260101T000000-aaaaaa", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 3, 0)
	seedRun(t, path, "20260102T000000-bbbbbb", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), 2, 1)

	out.Reset()
	errOut.Reset()
	if code := runCLI([]string{"runs", "extra"}, &out, &errOut); code != 2 {
		t.Fatalf("runs extra exit = %d, want 2; stdout = %s", code, out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := runCLI([]string{"runs"}, &out, &errOut); code != 0 {
		t.Fatalf("runs exit = %d, stderr = %s", code, errOut.String())
	}
	text := out.String()
	for _, s := range []string{"RUN", "SUITE", "STATUS", "STARTED", "smoke", "completed", "2026-01-02 00:00"} {
		if !strings.Contains(text, s) {
			t.Errorf("runs output missing %q\n---\n%s", s, text)
		}
	}
	newer := strings.Index(text, "20260102T000000-bbbbbb")
	older := strings.Index(text, "20260101T000000-aaaaaa")
	if newer < 0 || older < 0 || newer > older {
		t.Errorf("runs not newest first (newer=%d older=%d)\n%s", newer, older, text)
	}
}
