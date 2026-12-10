package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Explicit run ids are stitched in the order given (for publishing a chosen
// set of runs), duplicates collapse, and an unknown id is an error.
func TestResultsHonoursExplicitRunOrder(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, ".gauntlet", "gauntlet.db")

	seedRun(t, path, "20260101T000000-aaaaaa", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 3, 0)
	seedRun(t, path, "20260102T000000-bbbbbb", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), 2, 1)

	var out, errOut bytes.Buffer
	code := runCLI([]string{"results", "20260101T000000-aaaaaa", "20260102T000000-bbbbbb", "20260101T000000-aaaaaa"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("results exit = %d, stderr = %s", code, errOut.String())
	}
	html := out.String()
	if n := strings.Count(html, "<section"); n != 2 {
		t.Errorf("want 2 sections (duplicate id collapsed), got %d\n%s", n, html)
	}
	first := strings.Index(html, `id="20260101T000000-aaaaaa"`)
	second := strings.Index(html, `id="20260102T000000-bbbbbb"`)
	if first < 0 || second < 0 || first > second {
		t.Errorf("sections out of the given order (first=%d second=%d)\n%s", first, second, html)
	}

	out.Reset()
	errOut.Reset()
	code = runCLI([]string{"results", "20260101T000000-missing"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("results missing exit = %d, want 2; stdout = %s", code, out.String())
	}
	if !strings.Contains(errOut.String(), "20260101T000000-missing") {
		t.Errorf("stderr = %q, want it to name the missing run", errOut.String())
	}
}
