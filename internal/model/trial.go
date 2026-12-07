package model

import "time"

// Profile is one non-interactive way of invoking one agent: a command template
// plus environment. The agent is considered done when the process exits.
type Profile struct {
	Name    string
	Agent   string
	Command string // contains {{workdir}} and {{prompt_file}}
	Env     []string
	// Secrets are files the agent needs to authenticate, materialized in the
	// checkout for the trial and never recorded. See ADR 0009.
	Secrets []Secret
	// Budgets may only tighten the task's envelope.
	Budgets *Budgets
}

// Secret is one credential file a profile needs inside the checkout. Exactly
// one source is set: FromEnv names a host environment variable whose value is
// the file body, FromFile is a host path read for it. The body is written with
// mode 0600 and never logged, stored in the manifest, or measured as the
// agent's work.
type Secret struct {
	File     string // path inside the checkout, relative and slash-separated
	FromEnv  string
	FromFile string
}

// Diff is the size of the agent's work. The patch itself is a trial artifact,
// not part of the domain type.
type Diff struct {
	Files   int
	Added   int
	Removed int
}

// StepRun records one command the harness ran inside the checkout.
type StepRun struct {
	Name     string // "setup", "agent", "success"
	Command  string
	ExitCode int
	TimedOut bool
	Duration time.Duration
	LogPath  string
}

// Trial is one attempt by one profile at one task.
type Trial struct {
	TaskID     string
	Profile    string
	Outcome    Outcome
	Reason     string // human-readable explanation for non-passed outcomes
	Duration   time.Duration
	Diff       Diff
	Tampered   []string
	Steps      []StepRun
	Prompt     string // path to the prompt file handed to the agent
	Workspace  WorkspaceKind
	Sandbox    SandboxKind
	Violations []Violation
	// CostUSD and Tokens are nil when the agent did not report them. They are
	// never estimated and never default to zero.
	CostUSD *float64
	Tokens  *int
}
