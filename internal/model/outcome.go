package model

// Outcome is what happened to one trial. It is stored verbatim, so the
// strings are part of the persisted format and must not change casually.
type Outcome string

const (
	// Passed means the success command exited 0 and no protected path changed.
	Passed Outcome = "passed"
	// Failed means the trial ran but did not pass: the success command exited
	// nonzero, or the agent's work could not be measured afterwards.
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
	// from pass rates but never hidden from reports. A trial whose agent ran but
	// whose work could not be measured is Failed, not NotRun, so it stays in the
	// pass-rate denominator.
	NotRun Outcome = "not_run"
)
