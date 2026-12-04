// Package workspace owns where a trial's checkout comes from. Gauntlet uses
// Antakarsa for worktree lifecycle and falls back to plain git worktrees; it
// never lets a workspace provider launch the agent (profiles are gauntlet's).
package workspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

// Provider creates and removes one trial's checkout.
type Provider interface {
	Kind() model.WorkspaceKind
	Available(ctx context.Context) bool
	Create(ctx context.Context, in Input) (Checkout, error)
	Remove(ctx context.Context, c Checkout) error
}

type Input struct {
	Repo   string // git repository containing Commit
	Commit string
	Name   string // unique trial name
	Prompt string
	Dir    string // requested checkout path for the git fallback
}

type Checkout struct {
	ID     string
	Path   string
	Branch string
	Source string // repository the worktree belongs to
	Kind   model.WorkspaceKind
}

// Git is the plain git-worktree fallback. It is always available where git is.
func Git() Provider { return gitProvider{} }

type gitProvider struct{}

func (gitProvider) Kind() model.WorkspaceKind { return model.WorkspaceGitWorktree }

func (gitProvider) Available(ctx context.Context) bool {
	_, err := exec.LookPath("git")
	return err == nil
}

func (gitProvider) Create(ctx context.Context, in Input) (Checkout, error) {
	// git -C changes the directory it resolves relative paths from, so a
	// relative checkout path would land inside the source repo.
	dir, err := filepath.Abs(in.Dir)
	if err != nil {
		return Checkout{}, fmt.Errorf("workspace: %w", err)
	}
	if _, err := os.Stat(dir); err == nil {
		return Checkout{}, fmt.Errorf("workspace: %s already exists", dir)
	}
	cmd := exec.CommandContext(ctx, "git", "-C", in.Repo, "worktree", "add", "--detach", dir, in.Commit)
	if out, err := cmd.CombinedOutput(); err != nil {
		return Checkout{}, fmt.Errorf("workspace: git worktree add: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return Checkout{ID: in.Name, Path: dir, Source: in.Repo, Kind: model.WorkspaceGitWorktree}, nil
}

func (gitProvider) Remove(ctx context.Context, c Checkout) error {
	cmd := exec.CommandContext(ctx, "git", "-C", c.Source, "worktree", "remove", "--force", c.Path)
	if out, err := cmd.CombinedOutput(); err != nil {
		if rmErr := os.RemoveAll(c.Path); rmErr != nil {
			return fmt.Errorf("workspace: remove %s: %v (%s)", c.Path, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}
