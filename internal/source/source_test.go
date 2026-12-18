package source

import (
	"context"
	"encoding/base64"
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

// credentialFileURL is fileURL with userinfo: a task spec may hand a
// credential-bearing URL even though the file transport itself ignores it.
func credentialFileURL(path, user, pass string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", User: url.UserPassword(user, pass), Path: p}).String()
}

func TestParseRemoteSplitsCredentials(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		wantURL  string
		wantUser string
		wantPass string
		wantAuth bool
	}{
		{"https credentials", "https://user:token@example.com/owner/repo.git", "https://example.com/owner/repo.git", "user", "token", true},
		{"https token only", "https://:token@example.com/owner/repo.git", "https://example.com/owner/repo.git", "", "token", true},
		{"https username only", "https://user@example.com/owner/repo.git", "https://example.com/owner/repo.git", "user", "", true},
		{"https without credentials", "https://example.com/owner/repo.git", "https://example.com/owner/repo.git", "", "", false},
		{"file credentials", "file://user:token@/tmp/repo", "file:///tmp/repo", "user", "token", false},
		{"ssh username", "ssh://git@example.com/owner/repo.git", "ssh://git@example.com/owner/repo.git", "git", "", false},
		{"ssh password", "ssh://git:token@example.com/owner/repo.git", "ssh://git@example.com/owner/repo.git", "git", "", false},
		{"scp like", "git@example.com:owner/repo.git", "git@example.com:owner/repo.git", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseRemote(tc.in)
			if got.url != tc.wantURL || got.username != tc.wantUser || got.password != tc.wantPass || got.auth != tc.wantAuth {
				t.Errorf("parseRemote(%q) = {url:%q user:%q pass:%q auth:%v}, want {url:%q user:%q pass:%q auth:%v}",
					tc.in, got.url, got.username, got.password, got.auth,
					tc.wantURL, tc.wantUser, tc.wantPass, tc.wantAuth)
			}
		})
	}
}

func TestRemoteRepoEnvCarriesCredentials(t *testing.T) {
	remote := parseRemote("https://user:token@example.com/owner/repo.git")
	env := strings.Join(remote.env(), "\n")
	want := "GIT_CONFIG_VALUE_0=Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("user:token"))
	for _, needle := range []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader", want} {
		if !strings.Contains(env, needle) {
			t.Errorf("env = %q, want it to contain %q", env, needle)
		}
	}
	if got := parseRemote("https://example.com/owner/repo.git").env(); got != nil {
		t.Errorf("env for a credential-free URL = %q, want nil", got)
	}
}

func TestRedactRepo(t *testing.T) {
	cases := map[string]string{
		"https://token@github.com/owner/repo":   "https://github.com/owner/repo",
		"https://user:pass@example.com/o/r.git": "https://example.com/o/r.git",
		"https://github.com/owner/repo":         "https://github.com/owner/repo",
		"git@example.com:owner/repo.git":        "git@example.com:owner/repo.git",
		`C:\repos\local`:                        `C:\repos\local`,
	}
	for in, want := range cases {
		if got := RedactRepo(in); got != want {
			t.Errorf("RedactRepo(%q) = %q, want %q", in, got, want)
		}
	}
}

// malformedCredentialURLs are URLs a git user may write that net/url rejects
// while they still carry a password: a non-numeric port, a space, a raw % and a
// control character in the userinfo.
func malformedCredentialURLs(secret string) []string {
	return []string{
		"https://user:" + secret + "@example.invalid:abc/owner/repo",
		"https://user:sec ret-" + secret + "@example.invalid/owner/repo",
		"https://user:sec%zz" + secret + "@example.invalid/owner/repo",
		"https://user:sec\x01" + secret + "@example.invalid/owner/repo",
	}
}

func TestRedactRepoUnparseableURLFailsClosed(t *testing.T) {
	const secret = "s3cret-token"
	for _, in := range malformedCredentialURLs(secret) {
		got := RedactRepo(in)
		if strings.Contains(got, secret) {
			t.Errorf("RedactRepo(%q) leaked the secret: %q", in, got)
		}
		if got == in {
			t.Errorf("RedactRepo(%q) returned the raw input", in)
		}
		if !strings.Contains(got, "redacted") {
			t.Errorf("RedactRepo(%q) = %q, want a redacted placeholder", in, got)
		}
	}
}

func TestParseRemoteUnparseableURLFailsClosed(t *testing.T) {
	const secret = "s3cret-token"
	for _, in := range malformedCredentialURLs(secret) {
		got := parseRemote(in)
		if strings.Contains(got.url, secret) {
			t.Errorf("parseRemote(%q).url leaked the secret: %q", in, got.url)
		}
		if got.username != "" || got.password != "" || got.auth {
			t.Errorf("parseRemote(%q) = {user:%q pass:%q auth:%v}, want no credentials", in, got.username, got.password, got.auth)
		}
	}
}

func TestPrepareRemoteUnparseableURLErrorIsRedacted(t *testing.T) {
	const secret = "s3cret-token"
	for _, repo := range malformedCredentialURLs(secret) {
		_, err := New(t.TempDir(), true).Prepare(context.Background(), repo, strings.Repeat("a", 40))
		if err == nil {
			t.Fatalf("Prepare accepted %q", repo)
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("Prepare(%q) error leaked the credential: %v", repo, err)
		}
	}
}

func TestRemoteCacheNameErrorRedactsCredentials(t *testing.T) {
	const secret = "s3cret-token"
	repo := "https://user:" + secret + "@example.invalid:abc/repo"
	if _, err := remoteCacheName(repo, strings.Repeat("a", 40)); err == nil {
		t.Fatalf("remoteCacheName(%q) derived a name", repo)
	} else if strings.Contains(err.Error(), secret) {
		t.Errorf("remoteCacheName error leaked the credential: %v", err)
	}
}

func TestPrepareRemoteCredentialErrorIsRedacted(t *testing.T) {
	const token = "s3cret-token"
	repo := "https://user:" + token + "@example.invalid/owner/repo.git"
	_, err := New(t.TempDir(), true).Prepare(context.Background(), repo, strings.Repeat("a", 40))
	if err == nil {
		t.Fatal("Prepare accepted an uncached remote while offline")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error leaked the credential: %v", err)
	}
	if !strings.Contains(err.Error(), "https://example.invalid/owner/repo.git") {
		t.Errorf("error = %q, want the redacted URL", err)
	}
}

func TestPrepareRemoteCloneFailureRedactsCredentials(t *testing.T) {
	needGit(t)
	const token = "s3cret-token"
	missing := filepath.Join(t.TempDir(), "missing")
	repo := credentialFileURL(missing, "user", token)
	_, err := New(t.TempDir(), false).Prepare(context.Background(), repo, strings.Repeat("b", 40))
	if err == nil {
		t.Fatal("Prepare cloned a repository that does not exist")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error leaked the credential: %v", err)
	}
}

func TestPrepareRemoteFileURLCredentialsAreStripped(t *testing.T) {
	src, commit := initRepo(t)
	const token = "s3cret-token"
	repo := credentialFileURL(src, "user", token)

	dir, err := New(t.TempDir(), false).Prepare(context.Background(), repo, commit)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	config, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
	if err != nil {
		t.Fatalf("read cache config: %v", err)
	}
	if strings.Contains(string(config), token) {
		t.Fatalf("cache config kept the credential:\n%s", config)
	}
	if got, want := runGit(t, dir, "config", "remote.origin.url"), fileURL(src); got != want {
		t.Errorf("remote.origin.url = %q, want %q", got, want)
	}
}

func TestPrepareRemoteRewritesCachedCredentialURL(t *testing.T) {
	for _, offline := range []bool{false, true} {
		name := "online"
		if offline {
			name = "offline"
		}
		t.Run(name, func(t *testing.T) {
			src, commit := initRepo(t)
			cache := t.TempDir()
			clean := fileURL(src)
			cacheName, err := remoteCacheName(clean, commit)
			if err != nil {
				t.Fatalf("remoteCacheName: %v", err)
			}
			dir := filepath.Join(cache, cacheName)
			if out, err := exec.Command("git", "clone", "--no-checkout", "--", clean, dir).CombinedOutput(); err != nil {
				t.Fatalf("seed cache: %v\n%s", err, out)
			}
			const token = "s3cret-token"
			runGit(t, dir, "remote", "set-url", "origin", "https://user:"+token+"@example.invalid/owner/repo.git")

			if _, err := New(cache, offline).Prepare(context.Background(), clean, commit); err != nil {
				t.Fatalf("Prepare: %v", err)
			}
			if got := runGit(t, dir, "config", "remote.origin.url"); got != clean {
				t.Errorf("remote.origin.url = %q, want %q", got, clean)
			}
			config, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
			if err != nil {
				t.Fatalf("read cache config: %v", err)
			}
			if strings.Contains(string(config), token) {
				t.Fatalf("cache config kept the credential:\n%s", config)
			}
		})
	}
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
