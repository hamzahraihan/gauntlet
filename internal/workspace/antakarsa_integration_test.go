package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Opt-in: this exercises the real Antakarsa binary, which is not a dependency of
// the unit suite. Run with GAUNTLET_ANTAKARSA_IT=1 and antakarsa on PATH.
func TestAntakarsaIntegration(t *testing.T) {
	if os.Getenv("GAUNTLET_ANTAKARSA_IT") != "1" {
		t.Skip("set GAUNTLET_ANTAKARSA_IT=1 and put antakarsa on PATH")
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}

	repo := t.TempDir()
	git(repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(repo, "add", "-A")
	git(repo, "-c", "user.name=gauntlet", "-c", "user.email=gauntlet@example.com", "commit", "-m", "init")
	commit := git(repo, "rev-parse", "HEAD")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	p := Antakarsa()
	if !p.Available(ctx) {
		t.Skip("antakarsa not on PATH")
	}
	c, err := p.Create(ctx, Input{
		Repo:   repo,
		Commit: commit,
		Name:   "workspace-it",
		Prompt: "do nothing",
		Dir:    filepath.Join(repo, "unused"),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() {
		// The test's own context is already cancelled by the time cleanup runs.
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), time.Minute)
		defer cleanupCancel()
		if err := p.Remove(cleanupCtx, c); err != nil {
			t.Errorf("Remove: %v", err)
		}
	})
	if c.Kind != "antakarsa" || c.ID == "" || c.Path == "" {
		t.Fatalf("Checkout = %+v", c)
	}
	if head := git(c.Path, "rev-parse", "HEAD"); head != commit {
		t.Errorf("worktree HEAD = %s, want %s", head, commit)
	}
	if _, err := os.Stat(filepath.Join(c.Path, "main.go")); err != nil {
		t.Errorf("worktree missing main.go: %v", err)
	}
}
