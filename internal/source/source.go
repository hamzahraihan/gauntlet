// Package source prepares the repository checkout a trial's worktree is made
// from.
//
// A local source repository is never mutated: the commit is verified in place
// and then hardlink-cloned into the cache. Every cache is parked on a dedicated
// local branch whose HEAD is exactly the requested commit, and its name includes
// the commit, so preparing two commits of one repository never shares a cache.
// A branch (rather than a detached HEAD) is required by workspace providers
// that derive a worktree's base from the cache's current branch, such as
// Antakarsa; see docs/decisions/0007-cache-base-branch.md.
package source

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const baseBranch = "gauntlet-base"

var (
	commitPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	scpLike       = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+:`)
)

// redactedURL replaces the part of a repository location that cannot be
// parsed. Redaction fails closed: net/url rejected the string, so its userinfo
// cannot be isolated, and the raw text may carry a credential.
const redactedURL = "<redacted-url>"

// Resolver prepares cached checkouts, one per repository and commit.
type Resolver struct {
	CacheDir string
	Offline  bool
}

// New returns a resolver that keeps its caches under cacheDir. Offline forbids
// cloning a remote repository that is not cached yet.
func New(cacheDir string, offline bool) *Resolver {
	return &Resolver{CacheDir: cacheDir, Offline: offline}
}

// remoteRepo is a repository location split into the URL git is invoked with
// and the userinfo credentials it must receive out of band. Keeping them apart
// means a secret never reaches argv, the cache's git config, or an error.
type remoteRepo struct {
	url      string
	username string
	password string
	auth     bool // hand the userinfo to git as an ephemeral HTTP header
}

// parseRemote strips credentials from repo. HTTP(S) userinfo is a login and is
// passed to git through the environment; a file URL has no meaningful
// userinfo; other transports (ssh, git) use the user name to pick an account,
// so only a password is dropped there.
func parseRemote(repo string) remoteRepo {
	r := remoteRepo{url: repo}
	u, err := url.Parse(repo)
	if err != nil {
		// net/url rejected the string, so any userinfo cannot be identified
		// and stripped; never pass the raw text to git or an error message.
		r.url = redactUnparseable(repo)
		return r
	}
	if u.User == nil {
		return r
	}
	r.username = u.User.Username()
	r.password, _ = u.User.Password()
	switch u.Scheme {
	case "http", "https":
		u.User = nil
		r.auth = true
	case "file":
		u.User = nil
	default:
		if r.password == "" {
			return r
		}
		u.User = url.User(r.username)
		r.password = ""
	}
	r.url = u.String()
	return r
}

// env hands the stripped credentials to one git invocation as configuration
// in the environment (GIT_CONFIG_*): git applies http.extraHeader to its
// request, and nothing is written to disk or exposed on the command line.
func (r remoteRepo) env() []string {
	if !r.auth {
		return nil
	}
	header := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(r.username+":"+r.password))
	return []string{
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http.extraHeader",
		"GIT_CONFIG_VALUE_0=" + header,
	}
}

// RedactRepo removes URL userinfo (credentials) from a repository location
// before it is persisted or shown in an error. It fails closed: when net/url
// cannot parse the string, a URL's userinfo is dropped wholesale instead of
// being echoed.
func RedactRepo(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return redactUnparseable(raw)
	}
	if u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}

// redactUnparseable handles a repository location net/url rejected. A string
// with a scheme separator may be a URL whose userinfo cannot be located
// reliably, so all of it is replaced. A string without "://" is not a URL (an
// scp-like git@host:path or a local path), so its "@" does not delimit a
// credential and it is returned unchanged.
func redactUnparseable(raw string) string {
	if strings.Contains(raw, "://") {
		return redactedURL
	}
	return raw
}

// Prepare returns a cache directory on branch gauntlet-base with HEAD at commit.
// It may clone on first use; for a local repo it never checks out or fetches in
// the source.
func (r *Resolver) Prepare(ctx context.Context, repo, commit string) (string, error) {
	if strings.TrimSpace(repo) == "" {
		return "", fmt.Errorf("source: repo is required")
	}
	if strings.TrimSpace(commit) == "" {
		return "", fmt.Errorf("source: commit is required")
	}
	if !commitPattern.MatchString(commit) {
		return "", fmt.Errorf("source: commit %q must be a full 40-character SHA", commit)
	}
	commit = strings.ToLower(commit)
	if strings.TrimSpace(r.CacheDir) == "" {
		return "", fmt.Errorf("source: cache directory is required")
	}
	if err := os.MkdirAll(r.CacheDir, 0o755); err != nil {
		return "", fmt.Errorf("source: create cache directory %s: %w", r.CacheDir, err)
	}

	if isRemote(repo) {
		return r.prepareRemote(ctx, repo, commit)
	}
	return r.prepareLocal(ctx, repo, commit)
}

// isRemote recognizes a URL (any scheme) or the scp-like git@host:path form.
// Anything else is a local filesystem path.
func isRemote(repo string) bool {
	return strings.Contains(repo, "://") || scpLike.MatchString(repo)
}

func (r *Resolver) prepareLocal(ctx context.Context, repo, commit string) (string, error) {
	src, err := filepath.Abs(repo)
	if err != nil {
		return "", fmt.Errorf("source: resolve %q: %w", repo, err)
	}
	info, err := os.Stat(src)
	if err != nil {
		return "", fmt.Errorf("source: local repo %s: %w", repo, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("source: local repo %s is not a directory", repo)
	}
	// Verify before cloning, and only read: never checkout or fetch here.
	if err := verifyCommit(ctx, src, commit, repo); err != nil {
		return "", err
	}

	dir := filepath.Join(r.CacheDir, fmt.Sprintf("local-%s@%s", localKey(src), commit[:12]))
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		if verifyCommit(ctx, dir, commit, repo) == nil {
			if err := parkAtCommit(ctx, dir, commit); err != nil {
				return "", err
			}
			return dir, nil
		}
		// The source object was rewritten, so the cache is unusable.
		if err := os.RemoveAll(dir); err != nil {
			return "", fmt.Errorf("source: replace stale cache %s: %w", dir, err)
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("source: stat cache %s: %w", dir, err)
	}

	if err := cloneNoCheckout(ctx, parseRemote(src), dir); err != nil {
		return "", err
	}
	if err := parkAtCommit(ctx, dir, commit); err != nil {
		return "", err
	}
	return dir, nil
}

func (r *Resolver) prepareRemote(ctx context.Context, repo, commit string) (string, error) {
	remote := parseRemote(repo)
	name, err := remoteCacheName(remote.url, commit)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(r.CacheDir, name)

	present := false
	if info, err := os.Stat(dir); err == nil {
		present = info.IsDir()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("source: stat cache %s: %w", dir, err)
	}

	if !present {
		if r.Offline {
			return "", fmt.Errorf("source: offline: no cache for %s at %s (looked in %s); refusing to clone", remote.url, commit, dir)
		}
		if err := cloneNoCheckout(ctx, remote, dir); err != nil {
			return "", err
		}
		if err := setRemoteURL(ctx, dir, remote.url); err != nil {
			return "", err
		}
		if err := parkAtCommit(ctx, dir, commit); err != nil {
			return "", err
		}
		return dir, nil
	}

	// A cache written before credentials were stripped may still keep them in
	// remote.origin.url, and fetch would reuse them; point origin at the
	// credential-free URL first.
	if err := setRemoteURL(ctx, dir, remote.url); err != nil {
		return "", err
	}
	if !r.Offline {
		if ferr := fetch(ctx, dir, remote); ferr != nil {
			// The commit may already be present; only fail if it is not.
			if verr := verifyCommit(ctx, dir, commit, remote.url); verr != nil {
				return "", fmt.Errorf("%w; fetch also failed: %v", verr, ferr)
			}
		}
	}
	if err := verifyCommit(ctx, dir, commit, remote.url); err != nil {
		return "", err
	}
	if err := parkAtCommit(ctx, dir, commit); err != nil {
		return "", err
	}
	return dir, nil
}

// localKey is a short, stable fingerprint of the absolute local repo path.
func localKey(abs string) string {
	sum := sha256.Sum256([]byte(abs))
	return hex.EncodeToString(sum[:])[:8]
}

// remoteCacheName is <owner>-<repo>@<12-char commit>, so different commits of
// one repository get different directories.
func remoteCacheName(repo, commit string) (string, error) {
	trimmed := strings.TrimSuffix(strings.TrimRight(repo, `/\`), ".git")

	if i := strings.Index(trimmed, "://"); i >= 0 {
		rest := trimmed[i+len("://"):]
		j := strings.Index(rest, "/")
		if j < 0 {
			return "", fmt.Errorf("source: cannot derive owner/repo from %q", RedactRepo(repo))
		}
		trimmed = rest[j:]
	} else if j := strings.Index(trimmed, ":"); j >= 0 {
		trimmed = trimmed[j+1:]
	}

	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) < 2 {
		return "", fmt.Errorf("source: cannot derive owner/repo from %q", RedactRepo(repo))
	}
	owner := sanitize(parts[len(parts)-2])
	name := sanitize(parts[len(parts)-1])
	if owner == "" || name == "" {
		return "", fmt.Errorf("source: cannot derive owner/repo from %q", RedactRepo(repo))
	}
	return fmt.Sprintf("%s-%s@%s", owner, name, commit[:12]), nil
}

// sanitize keeps a path component usable as a directory name.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '.', r == '_', r == '-':
			return r
		default:
			return '_'
		}
	}, s)
}

func cloneNoCheckout(ctx context.Context, remote remoteRepo, dir string) error {
	cmd := exec.CommandContext(ctx, "git", "clone", "--no-checkout", "--", remote.url, dir)
	cmd.Env = append(os.Environ(), remote.env()...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		_ = os.RemoveAll(dir)
		return gitOutputError(fmt.Sprintf("source: git clone %s", remote.url), err, out)
	}
	return nil
}

func fetch(ctx context.Context, dir string, remote remoteRepo) error {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "fetch", "--quiet", "--tags")
	cmd.Env = append(os.Environ(), remote.env()...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return gitOutputError("git fetch", err, out)
	}
	return nil
}

// setRemoteURL points the cache's origin at the credential-free URL, so a
// cache created before credentials were stripped neither keeps them on disk
// nor fetches through them.
func setRemoteURL(ctx context.Context, dir, repo string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "config", "remote.origin.url", repo)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return gitOutputError(fmt.Sprintf("source: set origin in %s", dir), err, out)
	}
	return nil
}

func gitOutputError(prefix string, err error, out []byte) error {
	if msg := strings.TrimSpace(string(out)); msg != "" {
		return fmt.Errorf("%s: %v: %s", prefix, err, msg)
	}
	return fmt.Errorf("%s: %v", prefix, err)
}

// parkAtCommit checks out a dedicated local branch pointing at commit. The
// cache is never the tree an agent edits — worktrees branch from it — so a
// branch is safe here and lets providers that read the current branch create
// those worktrees. -B makes reuse reliable: it resets the branch even if a
// previous preparation left it somewhere else, and --force discards leftovers.
func parkAtCommit(ctx context.Context, dir, commit string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "checkout", "--force", "-B", baseBranch, commit)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("source: checkout %s in %s: %v: %s", commit, dir, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func verifyCommit(ctx context.Context, dir, commit, repo string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--verify", "--quiet", commit+"^{commit}")
	out, err := cmd.CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("source: commit %s is missing from %s: %s", commit, repo, msg)
		}
		return fmt.Errorf("source: commit %s is missing from %s", commit, repo)
	}
	return nil
}
