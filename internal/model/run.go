package model

import "time"

// RunStatus is the lifecycle of one run invocation.
type RunStatus string

const (
	RunRunning    RunStatus = "running"
	RunCompleted  RunStatus = "completed"
	RunIncomplete RunStatus = "incomplete" // interrupted or harness failure
)

// TaskRef records exactly which task spec a run used.
type TaskRef struct {
	ID       string `json:"id"`
	Repo     string `json:"repo"`
	Commit   string `json:"commit"`
	SpecHash string `json:"spec_hash"`
}

// ProfileRef records how a profile was invoked. Environment values are never
// persisted, only names: they may hold credentials.
type ProfileRef struct {
	Name    string `json:"name"`
	Agent   string `json:"agent"`
	Command string `json:"command"`
	// EnvNames and SecretFiles are names and paths only: a profile's values
	// are never recorded, because they may be credentials.
	EnvNames    []string `json:"env_names,omitempty"`
	SecretFiles []string `json:"secret_files,omitempty"`
}

// RunManifest is everything needed to reproduce and interpret a run without
// reading the trial rows.
type RunManifest struct {
	ID              string        `json:"id"`
	Suite           string        `json:"suite"`
	StartedAt       time.Time     `json:"started_at"`
	FinishedAt      time.Time     `json:"finished_at,omitempty"`
	Status          RunStatus     `json:"status"`
	GauntletVersion string        `json:"gauntlet_version"`
	GoVersion       string        `json:"go_version"`
	OS              string        `json:"os"`
	Arch            string        `json:"arch"`
	GitVersion      string        `json:"git_version"`
	Workspace       WorkspaceKind `json:"workspace"`
	Sandbox         SandboxKind   `json:"sandbox"`
	// SandboxNet is the agentbox --net mode for this run. Empty means not
	// applicable (sandbox: none) or a manifest predating the field.
	SandboxNet SandboxNet `json:"sandbox_net,omitempty"`
	// SandboxMemoryBytes is the per-Run memory budget Gauntlet passed to the
	// sandbox, in bytes. Zero means it passed none and the sandbox's own
	// default applied; that is recorded as absence, not as "unlimited".
	SandboxMemoryBytes int64 `json:"sandbox_memory_bytes,omitempty"`
	// TraceExport is the outcome of exporting this run's spans over
	// OTLP/HTTP (see TraceExportKind). Empty means the manifest predates
	// the field.
	TraceExport TraceExportKind `json:"trace_export,omitempty"`
	Trials      int             `json:"trials"`
	Parallel    int             `json:"parallel"`
	ConfigHash  string          `json:"config_hash"`
	Tasks       []TaskRef       `json:"tasks"`
	Profiles    []ProfileRef    `json:"profiles"`
}

// CellScore is the aggregate of every trial of one profile on one task. The
// pass rate is passed trials over trials that ran; not_run is excluded but
// still counted and reported.
type CellScore struct {
	TaskID         string        `json:"task_id"`
	Profile        string        `json:"profile"`
	Passed         int           `json:"passed"`
	Failed         int           `json:"failed"`
	Timeout        int           `json:"timeout"`
	BudgetExceeded int           `json:"budget_exceeded"`
	Tampered       int           `json:"tampered"`
	NotRun         int           `json:"not_run"`
	Other          int           `json:"other"` // an outcome this version does not know
	Ran            int           `json:"ran"`
	PassRate       float64       `json:"pass_rate"`
	IntervalLow    float64       `json:"interval_low"`
	IntervalHigh   float64       `json:"interval_high"`
	Insufficient   bool          `json:"insufficient"`
	MeanDuration   time.Duration `json:"mean_duration"`
	MeanCostUSD    *float64      `json:"mean_cost_usd,omitempty"`
	MeanTokens     *int          `json:"mean_tokens,omitempty"`
	Diff           Diff          `json:"mean_diff"`
	Violations     int           `json:"violations"`
	Workspace      WorkspaceKind `json:"workspace"`
	Sandbox        SandboxKind   `json:"sandbox"`
}

// RunResult is what one run produced and what the reporter consumes.
type RunResult struct {
	Manifest RunManifest `json:"manifest"`
	Trials   []Trial     `json:"trials"`
	Cells    []CellScore `json:"cells"`
	// TraceID identifies this run's spans in the local recorder. It is not
	// persisted: the store keys spans by run ID instead.
	TraceID string `json:"-"`
}
