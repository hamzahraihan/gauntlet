package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// runs lists recorded runs newest first; an empty store is a message, not an
// error, and extra arguments are rejected.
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
