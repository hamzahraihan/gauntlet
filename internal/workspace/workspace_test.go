package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

func TestGitProviderCreatesAndRemovesACheckout(t *testing.T) {
	repo := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	run(repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", "-A")
	run(repo, "-c", "user.name=gauntlet", "-c", "user.email=gauntlet@example.com", "commit", "-m", "init")
	commit := strings.TrimSpace(string(mustOutput(t, exec.Command("git", "-C", repo, "rev-parse", "HEAD"))))

	dir := filepath.Join(t.TempDir(), "trial")
	p := Git()
	if p.Kind() != model.WorkspaceGitWorktree || !p.Available(context.Background()) {
		t.Fatal("git provider should be available and report git-worktree")
	}
	c, err := p.Create(context.Background(), Input{Repo: repo, Commit: commit, Name: "trial-1", Prompt: "fix", Dir: dir})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if c.Path != dir || c.Source != repo || c.Kind != model.WorkspaceGitWorktree {
		t.Errorf("Checkout = %+v", c)
	}
	if _, err := os.Stat(filepath.Join(dir, "main.go")); err != nil {
		t.Errorf("checkout is missing main.go: %v", err)
	}
	if err := p.Remove(context.Background(), c); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("checkout still exists after Remove: %v", err)
	}
}

func mustOutput(t *testing.T, cmd *exec.Cmd) []byte {
	t.Helper()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", cmd.Args, out)
	}
	return out
}
