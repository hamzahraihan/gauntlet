package model

// Outcome is what happened to one trial. It is stored verbatim, so the
// strings are part of the persisted format and must not change casually.
type Outcome string

const (
	// Passed means the success command exited 0 and no protected path changed.
	Passed Outcome = "passed"
	// Failed means the success command ran and exited nonzero.
	Failed Outcome = "failed"
	// Timeout means the trial was killed after exceeding its wall-clock budget.
	Timeout Outcome = "timeout"
	// BudgetExceeded means the agent reported a cost or token count beyond the
	// task's budget. It is decided after the trial, never by killing on a guess.
	BudgetExceeded Outcome = "budget_exceeded"
	// Tampered means a protected path changed, so the trial cannot pass even if
	// the success command exited 0.
	Tampered Outcome = "tampered"
	// NotRun means the trial never started (provisioning failed). It is excluded
	// from pass rates but never hidden from reports.
	NotRun Outcome = "not_run"
)
