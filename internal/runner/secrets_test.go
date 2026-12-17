package runner

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

const secretTestBody = "dummy-secret-body"

// A declared secret path that is a plain directory chain still gets written.
func TestWriteSecretWritesPlainPath(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "nested", "deeper", "secret.txt")

	if err := writeSecret(path, root, []byte(secretTestBody)); err != nil {
		t.Fatalf("writeSecret: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read secret: %v", err)
	}
	if string(got) != secretTestBody {
		t.Errorf("secret body = %q, want %q", got, secretTestBody)
	}
}

// A parent directory the repository or the agent turned into a symlink must be
// refused, even when the link points inside the checkout's parent tree.
func TestWriteSecretRefusesSymlinkedParent(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "sub")); err != nil {
		t.Skipf("symlinks are not supported here: %v", err)
	}

	err := writeSecret(filepath.Join(root, "sub", "secret.txt"), root, []byte(secretTestBody))
	if err == nil {
		t.Fatal("writeSecret succeeded through a symlinked parent, want an error")
	}
	if _, statErr := os.Lstat(filepath.Join(outside, "secret.txt")); !os.IsNotExist(statErr) {
		t.Errorf("secret escaped into %s: %v", outside, statErr)
	}
}

// A secret file the agent replaced with a symlink is restored as a regular
// file; the link target must never receive the credential.
func TestWriteSecretDoesNotFollowSymlinkedLeaf(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "target.txt")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "secret.txt")
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlinks are not supported here: %v", err)
	}

	if err := writeSecret(path, root, []byte(secretTestBody)); err != nil {
		t.Fatalf("writeSecret: %v", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "keep" {
		t.Errorf("symlink target = %q, %v; want it untouched", got, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != secretTestBody {
		t.Errorf("secret file = %q, %v; want the body in a regular file", got, err)
	}
}

// A descendant of the agent can still run while restoreSecrets rewrites the
// credential file. Swapping a parent directory for a symlink between the
// containment check and the write must never redirect the secret outside the
// checkout. The iteration bound keeps the test honest and fast.
func TestWriteSecretDoesNotEscapeASwappedParent(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(root, "probe")
	if err := os.Symlink(outside, probe); err != nil {
		t.Skipf("symlinks are not supported here: %v", err)
	}
	_ = os.Remove(probe)

	target := filepath.Join(outside, "secret.txt")
	path := filepath.Join(sub, "secret.txt")

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.RemoveAll(sub)
			_ = os.Mkdir(sub, 0o700)
			_ = os.Remove(sub)
			_ = os.Symlink(outside, sub)
		}
	}()
	defer func() {
		close(stop)
		wg.Wait()
	}()

	// Only race writes that start from a real directory: a write begun while
	// sub is already a symlink is rejected before the interesting window.
	const attempts = 500
	done := 0
	for spins := 0; done < attempts && spins < attempts*100; spins++ {
		if fi, err := os.Lstat(sub); err != nil || !fi.IsDir() {
			continue
		}
		_ = writeSecret(path, root, []byte(secretTestBody))
		done++
		if _, err := os.Lstat(target); err == nil {
			t.Fatalf("secret escaped the checkout on attempt %d: %s exists", done, target)
		}
	}
	if done < attempts {
		t.Fatalf("only %d raced writes ran, want %d", done, attempts)
	}
}
