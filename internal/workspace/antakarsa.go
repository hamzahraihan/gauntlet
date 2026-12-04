package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

// Antakarsa creates the worktree and stops there: mode attach starts no
// process, which is exactly the boundary Gauntlet wants. Gauntlet launches the
// profile itself, inside the checkout Antakarsa returned.
//
// Antakarsa has no --commit flag: it branches from the repository's current
// HEAD, so the caller must leave the source cache checked out at the task's
// commit. Create verifies that instead of trusting it.
func Antakarsa() Provider { return antakarsaProvider{bin: "antakarsa"} }

type antakarsaProvider struct{ bin string }

func (antakarsaProvider) Kind() model.WorkspaceKind { return model.WorkspaceAntakarsa }

func (p antakarsaProvider) Available(ctx context.Context) bool {
	_, err := exec.LookPath(p.bin)
	return err == nil
}

func (p antakarsaProvider) Create(ctx context.Context, in Input) (Checkout, error) {
	// Trial names repeat across trials of the same cell; a suffix keeps the
	// branch and the .ak/ directory unique.
	name := in.Name + "-" + shortNonce()

	out, err := p.run(ctx, "create-task",
		"--repo", in.Repo,
		"--name", name,
		"--prompt", in.Prompt,
		"--mode", "attach",
		"--json")
	if err != nil {
		return Checkout{}, err
	}

	c, err := decodeCreate(out, in.Repo)
	if err != nil {
		return Checkout{}, err
	}

	// The whole point of a trial is starting from a known commit. If the cache
	// was not parked on it, fail here rather than score a different tree.
	head, err := gitOutput(ctx, c.Path, "rev-parse", "HEAD")
	if err != nil {
		_ = p.Remove(ctx, c)
		return Checkout{}, fmt.Errorf("workspace: antakarsa checkout: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(head), in.Commit) {
		_ = p.Remove(ctx, c)
		return Checkout{}, fmt.Errorf("workspace: antakarsa checked out %s, task wants %s", strings.TrimSpace(head), in.Commit)
	}
	return c, nil
}

func decodeCreate(out []byte, source string) (Checkout, error) {
	var res struct {
		TaskID       string `json:"task_id"`
		WorktreePath string `json:"worktree_path"`
		Branch       string `json:"branch"`
		Mode         string `json:"mode"`
		Status       string `json:"status"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return Checkout{}, fmt.Errorf("workspace: antakarsa create-task: decode: %w", err)
	}
	if res.TaskID == "" || res.WorktreePath == "" {
		return Checkout{}, fmt.Errorf("workspace: antakarsa create-task returned no task_id or worktree_path")
	}
	return Checkout{
		ID:     res.TaskID,
		Path:   res.WorktreePath,
		Branch: res.Branch,
		Source: source,
		Kind:   model.WorkspaceAntakarsa,
	}, nil
}

func (p antakarsaProvider) Remove(ctx context.Context, c Checkout) error {
	// An attached worktree is never running an agent, so kill-task always
	// needs --force.
	out, err := p.run(ctx, "kill-task",
		"--repo", c.Source,
		"--task-id", c.ID,
		"--confirm",
		"--force",
		"--json")
	if err != nil {
		return err
	}
	var res struct {
		Removed bool   `json:"removed"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return fmt.Errorf("workspace: antakarsa kill-task: decode: %w", err)
	}
	if !res.Removed && res.Reason != "" {
		return fmt.Errorf("workspace: antakarsa kill-task: %s", res.Reason)
	}
	return nil
}

func (p antakarsaProvider) run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, p.bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("workspace: antakarsa %s: %v: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func shortNonce() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "0"
	}
	return hex.EncodeToString(b[:])
}
