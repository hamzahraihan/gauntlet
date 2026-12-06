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

// SandboxNet is the network mode passed to agentbox as --net. It is a
// separate fact from SandboxKind: agentbox with no network and agentbox with
// unrestricted network are confined very differently. The empty value means
// "not applicable" (no sandbox, or a manifest written before this field
// existed); agentbox itself defaults to off.
type SandboxNet string

const (
	SandboxNetOff     SandboxNet = "off"
	SandboxNetOn      SandboxNet = "on"
	SandboxNetInstall SandboxNet = "install"
	SandboxNetProxy   SandboxNet = "proxy"
)

// Valid reports whether n is a mode agentbox accepts, or empty (unset).
func (n SandboxNet) Valid() bool {
	switch n {
	case "", SandboxNetOff, SandboxNetOn, SandboxNetInstall, SandboxNetProxy:
		return true
	}
	return false
}

// Violation is a safety event reported by a sandbox. It is data, not a verdict:
// agentbox's denial feed is incomplete, so a trial only fails under --strict.
type Violation struct {
	Kind      string
	Path      string
	Operation string
	Raw       string
}
