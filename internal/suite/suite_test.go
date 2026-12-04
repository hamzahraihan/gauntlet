package suite

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testCommit = "3f9c2b1e5d7a40c8b6e2f1a9d0c3b5e7f8a1d2c4"

func taskYAML(id string) string {
	return `schema: 1
id: ` + id + `
repo: https://example.com/example/small-repo
commit: ` + testCommit + `
prompt: fix the bug
success:
  command: go test ./...
budgets:
  wall_time: 5m
`
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestLoad(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "smoke")
	writeFile(t, filepath.Join(dir, "beta.yaml"), taskYAML("beta"))
	writeFile(t, filepath.Join(dir, "alpha.yaml"), taskYAML("alpha"))
	writeFile(t, filepath.Join(dir, "notes.txt"), "not a task")

	s, err := Load(root, "smoke")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if s.Name != "smoke" {
		t.Errorf("Name = %q", s.Name)
	}
	if len(s.Entries) != 2 {
		t.Fatalf("len(Entries) = %d, want 2 (notes.txt ignored)", len(s.Entries))
	}
	if s.Entries[0].Task.ID != "alpha" || s.Entries[1].Task.ID != "beta" {
		t.Errorf("entry order = %q, %q", s.Entries[0].Task.ID, s.Entries[1].Task.ID)
	}
	if s.Entries[0].Task.Commit != testCommit {
		t.Errorf("Commit = %q", s.Entries[0].Task.Commit)
	}
	if len(s.Entries[0].SpecHash) != 64 {
		t.Errorf("SpecHash = %q, want 64 hex characters", s.Entries[0].SpecHash)
	}
}

func TestLoadMissingSuite(t *testing.T) {
	_, err := Load(t.TempDir(), "absent")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("error = %v, want it to say the suite is missing", err)
	}
}

func TestLoadEmptySuite(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "empty", "notes.txt"), "nothing here")

	_, err := Load(root, "empty")
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("error = %v, want it to say the suite is empty", err)
	}
}

func TestLoadInvalidTaskPropagates(t *testing.T) {
	root := t.TempDir()
	// id does not match the filename: task.Load must reject it.
	writeFile(t, filepath.Join(root, "broken", "alpha.yaml"), taskYAML("beta"))

	_, err := Load(root, "broken")
	if err == nil {
		t.Fatal("Load accepted an invalid task")
	}
	if !strings.Contains(err.Error(), "does not match filename") || !strings.Contains(err.Error(), "alpha.yaml") {
		t.Fatalf("error = %q, want the filename mismatch to be identified", err)
	}
}

func TestLoadRejectsNameTraversal(t *testing.T) {
	if _, err := Load(t.TempDir(), "../outside"); err == nil {
		t.Fatal("Load accepted a suite name with path separators")
	}
}

func TestSpecHashStability(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "hash", "alpha.yaml")
	writeFile(t, path, taskYAML("alpha"))

	first, err := Load(root, "hash")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	second, err := Load(root, "hash")
	if err != nil {
		t.Fatalf("Load again: %v", err)
	}
	if first.Entries[0].SpecHash != second.Entries[0].SpecHash {
		t.Fatalf("hash changed between loads: %q != %q", first.Entries[0].SpecHash, second.Entries[0].SpecHash)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if want := hex.EncodeToString(sum[:]); first.Entries[0].SpecHash != want {
		t.Fatalf("SpecHash = %q, want sha256 of the file bytes %q", first.Entries[0].SpecHash, want)
	}

	// A comment changes the raw bytes, so the hash must change even though the
	// parsed task is identical.
	writeFile(t, path, taskYAML("alpha")+"# trailing note\n")
	third, err := Load(root, "hash")
	if err != nil {
		t.Fatalf("Load after edit: %v", err)
	}
	if third.Entries[0].SpecHash == first.Entries[0].SpecHash {
		t.Fatal("SpecHash did not change when the file bytes changed")
	}
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"zeta", "alpha", "mid"} {
		writeFile(t, filepath.Join(root, name, "task.yaml"), taskYAML("task"))
	}
	writeFile(t, filepath.Join(root, "README.md"), "not a suite")

	names, err := Discover(root)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if strings.Join(names, ",") != "alpha,mid,zeta" {
		t.Fatalf("names = %v, want sorted directories only", names)
	}
}

func TestDiscoverEmptyRoot(t *testing.T) {
	names, err := Discover(t.TempDir())
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(names) != 0 {
		t.Fatalf("names = %v, want none", names)
	}
}

func TestDiscoverMissingRoot(t *testing.T) {
	if _, err := Discover(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("Discover succeeded for a missing root")
	}
}
