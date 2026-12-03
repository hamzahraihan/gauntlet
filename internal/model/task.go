// Package model holds the pure domain types shared across Gauntlet's packages.
// It must not import any other internal package: it exists so that producers
// and consumers of the same values never need to know about each other.
package model

import "time"

// Task is one reproducible problem: a repository pinned at a commit, a prompt,
// an optional setup step, a success command, the paths an agent must not
// change, and the budgets a trial must stay inside.
type Task struct {
	Schema         int
	ID             string
	Repo           string
	Commit         string
	Prompt         string
	Setup          *Step
	Success        Step
	Protected      []string
	AllowTestEdits bool
	Budgets        Budgets
	Tags           []string
}

// Step is a command run inside the trial's checkout with a hard timeout.
type Step struct {
	Command string
	Timeout time.Duration
}

// Budgets is the envelope shared by every profile in a run. A profile may
// tighten it, never widen it.
type Budgets struct {
	WallTime time.Duration
	// MaxCostUSD and MaxTokens are nil when the suite places no limit, so that
	// "unknown" and "zero" stay distinct all the way to the report.
	MaxCostUSD *float64
	MaxTokens  *int
}
