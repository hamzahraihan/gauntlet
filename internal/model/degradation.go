package model

// Degradation is recorded as two independent facts, never collapsed into one
// flag. A real worktree with no confinement and a bare checkout with no
// confinement are different risks.

type WorkspaceKind string

const (
	WorkspaceAntakarsa   WorkspaceKind = "antakarsa"
	WorkspaceGitWorktree WorkspaceKind = "git-worktree"
)

type SandboxKind string

const (
	SandboxAgentbox SandboxKind = "agentbox"
	SandboxNone     SandboxKind = "none"
)

// Violation is a safety event reported by a sandbox. It is data, not a verdict:
// agentbox's denial feed is incomplete, so a trial only fails under --strict.
type Violation struct {
	Kind      string
	Path      string
	Operation string
	Raw       string
}
