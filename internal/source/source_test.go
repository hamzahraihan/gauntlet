package source

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// initRepo creates a repository with one commit and returns its path and SHA.
func initRepo(t *testing.T) (dir, commit string) {
	t.Helper()
	needGit(t)
	dir = t.TempDir()
	runGit(t, dir, "init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("initial\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGit(t, dir, "add", "README.md")
	runGit(t, dir, "-c", "user.name=gauntlet", "-c", "user.email=gauntlet@example.com", "commit", "-q", "-m", "initial")
	return dir, runGit(t, dir, "rev-parse", "HEAD")
}

func addCommit(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	runGit(t, dir, "add", name)
	runGit(t, dir, "-c", "user.name=gauntlet", "-c", "user.email=gauntlet@example.com", "commit", "-q", "-m", name)
	return runGit(t, dir, "rev-parse", "HEAD")
}

func headOf(t *testing.T, dir string) string {
	t.Helper()
	return runGit(t, dir, "rev-parse", "HEAD")
}

func headBranch(t *testing.T, dir string) string {
	t.Helper()
	return runGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD")
}

// fileURL turns a local path into a file:// URL, with percent-encoding so
// spaces in the temp path survive.
func fileURL(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

func TestPrepareLocalTwiceUsesSameCache(t *testing.T) {
	src, commit := initRepo(t)
	cache := t.TempDir()
	r := New(cache, false)
	ctx := context.Background()

	first, err := r.Prepare(ctx, src, commit)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	second, err := r.Prepare(ctx, src, commit)
	if err != nil {
		t.Fatalf("Prepare again: %v", err)
	}
	if first != second {
		t.Fatalf("cache path changed: %q != %q", first, second)
	}
	if !strings.HasPrefix(filepath.Clean(first), filepath.Clean(cache)+string(filepath.Separator)) {
		t.Errorf("cache %q is not under %q", first, cache)
	}
	if got := headOf(t, first); got != commit {
		t.Errorf("cache HEAD = %q, want %q", got, commit)
	}
	if got := headBranch(t, first); got != baseBranch {
		t.Errorf("cache branch = %q, want %q", got, baseBranch)
	}
}

func TestPrepareLocalLeavesSourceUntouched(t *testing.T) {
	src, commit := initRepo(t)
	beforeHead := headOf(t, src)
	beforeRef := runGit(t, src, "symbolic-ref", "HEAD")

	r := New(t.TempDir(), true) // offline still works for a local repo
	if _, err := r.Prepare(context.Background(), src, commit); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	if got := headOf(t, src); got != beforeHead {
		t.Errorf("source HEAD moved: %q -> %q", beforeHead, got)
	}
	if got := runGit(t, src, "symbolic-ref", "HEAD"); got != beforeRef {
		t.Errorf("source branch changed: %q -> %q", beforeRef, got)
	}
	if got := runGit(t, src, "status", "--porcelain"); got != "" {
		t.Errorf("source working tree changed: %q", got)
	}
}

func TestPrepareLocalMissingCommit(t *testing.T) {
	src, _ := initRepo(t)
	missing := strings.Repeat("d", 40)
	r := New(t.TempDir(), false)

	_, err := r.Prepare(context.Background(), src, missing)
	if err == nil {
		t.Fatal("Prepare accepted a missing commit")
	}
	if !strings.Contains(err.Error(), "missing") || !strings.Contains(err.Error(), missing) {
		t.Fatalf("error = %q, want it to name the missing commit", err)
	}
}

func TestPrepareRejectsInvalidInput(t *testing.T) {
	r := New(t.TempDir(), false)
	ctx := context.Background()

	if _, err := r.Prepare(ctx, "some-repo", "abc"); err == nil || !strings.Contains(err.Error(), "40-character") {
		t.Fatalf("short commit error = %v", err)
	}
	if _, err := r.Prepare(ctx, "", strings.Repeat("a", 40)); err == nil || !strings.Contains(err.Error(), "repo is required") {
		t.Fatalf("empty repo error = %v", err)
	}
	if _, err := r.Prepare(ctx, "some-repo", ""); err == nil || !strings.Contains(err.Error(), "commit is required") {
		t.Fatalf("empty commit error = %v", err)
	}
}

func TestPrepareDifferentLocalCommitsDoNotShareCache(t *testing.T) {
	src, first := initRepo(t)
	second := addCommit(t, src, "second.txt")
	r := New(t.TempDir(), false)
	ctx := context.Background()

	firstPath, err := r.Prepare(ctx, src, first)
	if err != nil {
		t.Fatalf("Prepare first: %v", err)
	}
	secondPath, err := r.Prepare(ctx, src, second)
	if err != nil {
		t.Fatalf("Prepare second: %v", err)
	}
	if firstPath == secondPath {
		t.Fatalf("both commits share cache %q", firstPath)
	}
	if got := headOf(t, firstPath); got != first {
		t.Errorf("first cache HEAD = %q, want %q", got, first)
	}
	if got := headOf(t, secondPath); got != second {
		t.Errorf("second cache HEAD = %q, want %q", got, second)
	}
}

func TestPrepareRemoteOfflineWithoutCache(t *testing.T) {
	src, commit := initRepo(t)
	r := New(t.TempDir(), true)

	_, err := r.Prepare(context.Background(), fileURL(src), commit)
	if err == nil {
		t.Fatal("Prepare cloned while offline")
	}
	if !strings.Contains(err.Error(), "offline") {
		t.Fatalf("error = %q, want it to mention offline", err)
	}
}

func TestPrepareRemoteFileURLAndReuse(t *testing.T) {
	src, commit := initRepo(t)
	cache := t.TempDir()
	r := New(cache, false)
	ctx := context.Background()
	remote := fileURL(src)

	first, err := r.Prepare(ctx, remote, commit)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !strings.HasSuffix(filepath.Base(first), "@"+commit[:12]) {
		t.Errorf("cache name %q does not end with @%s", filepath.Base(first), commit[:12])
	}
	if got := headOf(t, first); got != commit {
		t.Errorf("cache HEAD = %q, want %q", got, commit)
	}
	if got := headBranch(t, first); got != baseBranch {
		t.Errorf("cache branch = %q, want %q", got, baseBranch)
	}

	// Second prepare is online, so it fetches and then verifies the commit.
	second, err := r.Prepare(ctx, remote, commit)
	if err != nil {
		t.Fatalf("Prepare again: %v", err)
	}
	if second != first {
		t.Fatalf("cache path changed: %q != %q", first, second)
	}
	if got := headOf(t, second); got != commit {
		t.Errorf("cache HEAD after reuse = %q, want %q", got, commit)
	}
}

func TestPrepareRemoteDifferentCommitsDoNotShareCache(t *testing.T) {
	src, first := initRepo(t)
	second := addCommit(t, src, "second.txt")
	r := New(t.TempDir(), false)
	ctx := context.Background()
	remote := fileURL(src)

	firstPath, err := r.Prepare(ctx, remote, first)
	if err != nil {
		t.Fatalf("Prepare first: %v", err)
	}
	secondPath, err := r.Prepare(ctx, remote, second)
	if err != nil {
		t.Fatalf("Prepare second: %v", err)
	}
	if firstPath == secondPath {
		t.Fatalf("both commits share cache %q", firstPath)
	}
	if got := headOf(t, firstPath); got != first {
		t.Errorf("first cache HEAD = %q, want %q", got, first)
	}
	if got := headOf(t, secondPath); got != second {
		t.Errorf("second cache HEAD = %q, want %q", got, second)
	}
}
