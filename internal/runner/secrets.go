package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

// minRedactLen is the shortest secret value scrubbed from artifacts. A very
// short secret would otherwise redact ordinary text everywhere.
const minRedactLen = 8

// materializedSecret is one credential file written into the checkout, with
// the body kept only in memory so it can be restored before the diff is taken.
type materializedSecret struct {
	path string // absolute path inside the checkout
	root string // checkout the file belongs to
	body []byte
}

// liveSecrets tracks the credential files that exist in checkouts right now,
// with the checkout each belongs to. A trial removes its own files when it
// returns, even while a panic unwinds it, but a process that dies from a
// signal or from a panic in another goroutine runs no such cleanup; the CLI
// calls CleanupSecrets on those paths.
var (
	liveSecretsMu sync.Mutex
	liveSecrets   = map[string]string{}
)

func trackSecret(path, root string) {
	liveSecretsMu.Lock()
	liveSecrets[path] = root
	liveSecretsMu.Unlock()
}

func untrackSecret(path string) {
	liveSecretsMu.Lock()
	delete(liveSecrets, path)
	liveSecretsMu.Unlock()
}

// CleanupSecrets removes every credential file this process still has live in
// a checkout. It is meant for a dying process (a signal handler or a panic):
// a running trial cleans up after itself. Safe to call repeatedly and from
// any goroutine.
func CleanupSecrets() {
	liveSecretsMu.Lock()
	defer liveSecretsMu.Unlock()
	for path, root := range liveSecrets {
		if checkInside(root, filepath.Dir(path)) == nil {
			_ = os.Remove(path)
		}
		delete(liveSecrets, path)
	}
}

// materializeSecrets resolves a profile's secrets and writes them into the
// checkout before setup runs, so setup may consume them. They are written
// before the post-setup snapshot, which is what keeps them out of the agent's
// measured diff; restoreSecrets and removeSecrets close the remaining holes.
//
// The body is never included in an error: a failure names the file and the
// source, not the credential.
func materializeSecrets(checkout string, secrets []model.Secret) ([]materializedSecret, error) {
	out := make([]materializedSecret, 0, len(secrets))
	for _, s := range secrets {
		full, body, err := materializeSecret(checkout, s)
		if err != nil {
			removeSecrets(out)
			return nil, err
		}
		out = append(out, materializedSecret{path: full, root: checkout, body: body})
	}
	return out, nil
}

// materializeSecret resolves and writes one declared secret.
func materializeSecret(checkout string, s model.Secret) (string, []byte, error) {
	body, err := secretBody(s)
	if err != nil {
		return "", nil, err
	}
	full, err := secretPath(checkout, s.File)
	if err != nil {
		return "", nil, err
	}
	if err := writeSecret(full, checkout, body); err != nil {
		return "", nil, fmt.Errorf("secret %s: %w", s.File, err)
	}
	trackSecret(full, checkout)
	return full, body, nil
}

func secretBody(s model.Secret) ([]byte, error) {
	switch {
	case s.FromEnv != "":
		v, ok := os.LookupEnv(s.FromEnv)
		if !ok || v == "" {
			return nil, fmt.Errorf("secret %s: environment variable %s is not set", s.File, s.FromEnv)
		}
		return []byte(v), nil
	case s.FromFile != "":
		body, err := os.ReadFile(s.FromFile)
		if err != nil {
			return nil, fmt.Errorf("secret %s: read %s: %w", s.File, s.FromFile, err)
		}
		return body, nil
	}
	return nil, fmt.Errorf("secret %s: no source", s.File)
}

// secretPath joins a declared relative path onto the checkout and refuses
// anything that would escape it or write into .git, even though the config
// loader validates the same rules: the runner is the last line before a
// credential is written.
func secretPath(checkout, file string) (string, error) {
	full := filepath.Join(checkout, filepath.FromSlash(file))
	rel, err := filepath.Rel(checkout, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("secret %s: path escapes the checkout", file)
	}
	git := ".git"
	if rel == git || strings.HasPrefix(rel, git+string(filepath.Separator)) {
		return "", fmt.Errorf("secret %s: path is inside .git", file)
	}
	return full, nil
}

// writeSecret writes body as a private regular file at path. It never follows
// a symlink out of the checkout: every operation goes through an os.Root
// opened on root, which resolves each component beneath that handle and
// refuses to leave it. A parent directory swapped for a symlink between a
// check and the write therefore cannot redirect the credential, and a symlink
// at path is replaced rather than written through.
func writeSecret(path, root string, body []byte) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("resolves outside the checkout")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := r.MkdirAll(filepath.Dir(rel), 0o700); err != nil {
		return err
	}
	// os.WriteFile would follow a symlink at path.
	if err := r.Remove(rel); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := r.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(body); err != nil {
		f.Close()
		_ = r.Remove(rel)
		return err
	}
	return f.Close()
}

// checkInside refuses a directory that resolves outside root, following
// symlinks on both sides.
func checkInside(root, dir string) error {
	want, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	got, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(want, got)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("resolves outside the checkout")
	}
	return nil
}

// restoreSecrets rewrites every secret file to its original body after the
// agent ran. A credential file the agent edited, truncated, deleted or
// replaced with a symlink must not turn into a diff entry: the patch would
// carry the secret in plain text.
func restoreSecrets(secrets []materializedSecret) error {
	for _, s := range secrets {
		if err := writeSecret(s.path, s.root, s.body); err != nil {
			return fmt.Errorf("restore secret %s: %w", filepath.Base(s.path), err)
		}
	}
	return nil
}

// removeSecrets deletes the files once the trial no longer needs them. It runs
// after the final snapshot, so the deletion is never measured as the agent's
// work.
func removeSecrets(secrets []materializedSecret) {
	for _, s := range secrets {
		if checkInside(s.root, filepath.Dir(s.path)) == nil {
			_ = os.Remove(s.path)
		}
		untrackSecret(s.path)
	}
}

// sanitizeSecrets scrubs credential bodies from the artifacts a trial leaves
// behind: the stored patch and the step logs. An agent that copies a secret
// into another file or prints it cannot be undone by restoring the secret
// file, but the stored evidence must not keep the credential. It is best
// effort: a value the agent re-encodes or splits escapes it.
func sanitizeSecrets(logDir string, secrets []materializedSecret) {
	var needles []string
	for _, s := range secrets {
		for _, n := range []string{string(s.body), strings.TrimSpace(string(s.body))} {
			if len(n) >= minRedactLen {
				needles = append(needles, n)
			}
		}
	}
	if len(needles) == 0 {
		return
	}
	paths := []string{filepath.Join(logDir, "diff.patch")}
	logs, _ := filepath.Glob(filepath.Join(logDir, "*.log"))
	paths = append(paths, logs...)
	for _, path := range paths {
		body, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		out := string(body)
		for _, n := range needles {
			out = strings.ReplaceAll(out, n, "[redacted]")
		}
		if out == string(body) {
			continue
		}
		_ = os.WriteFile(path, []byte(out), 0o600)
	}
}
