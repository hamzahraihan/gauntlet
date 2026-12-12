// Package store persists runs, trials and baselines in SQLite. Run aggregates
// are computed from rows; a baseline is the deliberate exception, frozen as a
// cell snapshot so old comparisons keep their original meaning.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

var ErrRunNotFound = errors.New("store: run not found")
var ErrNoBaseline = errors.New("store: no baseline for suite")

// Baseline is a frozen snapshot of the cells chosen as the reference. Cells
// are stored, not recomputed: a later change to aggregation must not silently
// reinterpret an old baseline.
type Baseline struct {
	RunID string
	Cells []model.CellScore
	At    time.Time
}

// BaselineStore is the small dependency compare needs; the run scheduler does
// not have to implement or care about baselines.
type BaselineStore interface {
	// SetBaseline records runID and its cells as the one baseline for suite.
	SetBaseline(ctx context.Context, suite, runID string, cells []model.CellScore, at time.Time) error
	// Baseline returns the stored baseline for suite, or ErrNoBaseline.
	Baseline(ctx context.Context, suite string) (Baseline, error)
}

// Store is the persistence boundary. Implementations must be safe for the
// single-writer pattern the runner uses: one SaveTrial at a time.
type Store interface {
	BaselineStore
	CreateRun(ctx context.Context, m model.RunManifest) error
	SaveTrial(ctx context.Context, runID string, index int, t model.Trial) error
	// SaveSpans records a run's spans; LoadSpans returns them in start order.
	SaveSpans(ctx context.Context, runID string, spans []model.Span) error
	LoadSpans(ctx context.Context, runID string) ([]model.Span, error)
	FinishRun(ctx context.Context, runID string, status model.RunStatus, finished time.Time) error
	// RecordTraceExport patches the trace-export outcome into the stored
	// manifest JSON (frozen at CreateRun); Load returns it on the manifest.
	RecordTraceExport(ctx context.Context, runID string, kind model.TraceExportKind) error
	// Load returns the manifest and trials ordered by task, profile, index.
	Load(ctx context.Context, runID string) (model.RunResult, error)
	Latest(ctx context.Context) (string, error)
	List(ctx context.Context) ([]string, error)
	Close() error
}
