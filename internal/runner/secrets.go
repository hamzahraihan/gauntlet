package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

// materializedSecret is one credential file written into the checkout, with
// the body kept only in memory so it can be restored before the diff is taken.
type materializedSecret struct {
	path string // absolute path inside the checkout
	body []byte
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
		body, err := secretBody(s)
		if err != nil {
			removeSecrets(out)
			return nil, err
		}
		full, err := secretPath(checkout, s.File)
		if err != nil {
			removeSecrets(out)
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			removeSecrets(out)
			return nil, fmt.Errorf("secret %s: %w", s.File, err)
		}
		if err := os.WriteFile(full, body, 0o600); err != nil {
			removeSecrets(out)
			return nil, fmt.Errorf("secret %s: %w", s.File, err)
		}
		out = append(out, materializedSecret{path: full, body: body})
	}
	return out, nil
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
// anything that would escape it, even though the config loader validates the
// same rule: the runner is the last line before a credential is written.
func secretPath(checkout, file string) (string, error) {
	full := filepath.Join(checkout, filepath.FromSlash(file))
	rel, err := filepath.Rel(checkout, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("secret %s: path escapes the checkout", file)
	}
	return full, nil
}

// restoreSecrets rewrites every secret file to its original body after the
// agent ran. A credential file the agent edited, truncated or deleted must not
// turn into a diff entry: the patch would carry the secret in plain text.
func restoreSecrets(secrets []materializedSecret) error {
	for _, s := range secrets {
		if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(s.path, s.body, 0o600); err != nil {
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
		_ = os.Remove(s.path)
	}
}
