// Package suite loads a named set of validated task specs from
// <root>/<name>/*.yaml.
//
// Each entry keeps the spec hash of the raw file bytes the task was loaded
// from, so a run can prove which spec text produced its scores.
package suite

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/task"
)

// Entry is one task in a suite plus the hash of the file it came from.
type Entry struct {
	Task     model.Task
	SpecHash string
}

// Suite is a named, ordered set of tasks.
type Suite struct {
	Name    string
	Entries []Entry
}

// Load reads every *.yaml task spec in <root>/<name>. Task ids must be unique
// and match their filenames (task.Load enforces the latter).
func Load(root, name string) (*Suite, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	dir := filepath.Join(root, name)

	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("suite %q not found: %s does not exist", name, dir)
		}
		return nil, fmt.Errorf("suite %q: %w", name, err)
	}

	var files []string
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".yaml" {
			continue
		}
		files = append(files, e.Name())
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("suite %q is empty: no *.yaml task specs in %s", name, dir)
	}

	s := &Suite{Name: name, Entries: make([]Entry, 0, len(files))}
	seen := make(map[string]string, len(files))
	for _, file := range files {
		path := filepath.Join(dir, file)
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("suite %q: read %s: %w", name, file, err)
		}
		t, err := task.Load(path)
		if err != nil {
			return nil, err
		}
		if prev, ok := seen[t.ID]; ok {
			return nil, fmt.Errorf("suite %q: duplicate task id %q in %s and %s", name, t.ID, prev, file)
		}
		seen[t.ID] = file

		sum := sha256.Sum256(raw)
		s.Entries = append(s.Entries, Entry{Task: *t, SpecHash: hex.EncodeToString(sum[:])})
	}
	return s, nil
}

// Discover lists the suite directory names under root, sorted, ignoring files.
func Discover(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("suites directory %s does not exist", root)
		}
		return nil, fmt.Errorf("discover suites under %s: %w", root, err)
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// checkName keeps the suite name a single path element: a name such as "../x"
// must not be able to read tasks outside root.
func checkName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("suite name is empty")
	}
	if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("suite name %q must be a single directory name", name)
	}
	return nil
}
