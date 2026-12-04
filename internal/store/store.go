// Package store persists runs, trials and their artifacts metadata in SQLite.
// Aggregates are computed from rows, not stored: one source of truth.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

var ErrRunNotFound = errors.New("store: run not found")

// Store is the persistence boundary. Implementations must be safe for the
// single-writer pattern the runner uses: one SaveTrial at a time.
type Store interface {
	CreateRun(ctx context.Context, m model.RunManifest) error
	SaveTrial(ctx context.Context, runID string, index int, t model.Trial) error
	FinishRun(ctx context.Context, runID string, status model.RunStatus, finished time.Time) error
	// Load returns the manifest and trials ordered by task, profile, index.
	Load(ctx context.Context, runID string) (model.RunResult, error)
	Latest(ctx context.Context) (string, error)
	List(ctx context.Context) ([]string, error)
	Close() error
}
