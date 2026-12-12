package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
	_ "modernc.org/sqlite"
)

const (
	createRuns = `
CREATE TABLE IF NOT EXISTS runs (
	id            TEXT PRIMARY KEY,
	suite         TEXT NOT NULL,
	started_at    TEXT NOT NULL,
	finished_at   TEXT,
	status        TEXT NOT NULL,
	manifest_json TEXT NOT NULL
)`

	createTrials = `
CREATE TABLE IF NOT EXISTS trials (
	run_id       TEXT NOT NULL REFERENCES runs(id),
	task_id      TEXT NOT NULL,
	profile      TEXT NOT NULL,
	trial_index  INTEGER NOT NULL,
	outcome      TEXT NOT NULL,
	duration_ms  INTEGER NOT NULL,
	cost_usd     REAL,
	tokens       INTEGER,
	diff_files   INTEGER NOT NULL,
	diff_added   INTEGER NOT NULL,
	diff_removed INTEGER NOT NULL,
	violations   INTEGER NOT NULL,
	workspace    TEXT NOT NULL,
	sandbox      TEXT NOT NULL,
	reason       TEXT NOT NULL,
	detail_json  TEXT NOT NULL,
	PRIMARY KEY (run_id, task_id, profile, trial_index)
)`

	// One row per suite: setting a baseline replaces the previous one. Cells
	// are snapshotted so an old baseline is not reinterpreted by later
	// aggregation changes.
	createBaselines = `
CREATE TABLE IF NOT EXISTS baselines (
	suite      TEXT PRIMARY KEY,
	run_id     TEXT NOT NULL REFERENCES runs(id),
	created_at TEXT NOT NULL,
	cells_json TEXT NOT NULL DEFAULT '[]'
)`

	// Spans are the trace of one run, kept beside its scores so `gauntlet
	// trace` can show what happened without an OTLP collector. start_ns and
	// end_ns are Unix nanoseconds: orderable and lossless.
	createSpans = `
CREATE TABLE IF NOT EXISTS spans (
	run_id          TEXT NOT NULL REFERENCES runs(id),
	trace_id        TEXT NOT NULL,
	span_id         TEXT NOT NULL,
	parent_id       TEXT NOT NULL,
	name            TEXT NOT NULL,
	start_ns        INTEGER NOT NULL,
	end_ns          INTEGER NOT NULL,
	status          TEXT NOT NULL,
	attributes_json TEXT NOT NULL,
	PRIMARY KEY (run_id, span_id)
)`
)

// sqliteStore is the only Store implementation. It deliberately keeps a single
// connection: SQLite has one writer, and serialising through database/sql also
// serialises concurrent SaveTrial calls without a mutex in this package.
type sqliteStore struct {
	db *sql.DB
}

// Open opens (creating when needed) the SQLite database at path. Parent
// directories are created. The returned Store is safe for concurrent use, but
// writes are serialised through a single connection.
func Open(path string) (Store, error) {
	if path == "" {
		return nil, errors.New("store: empty database path")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("store: create database directory: %w", err)
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)

	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA foreign_keys=ON",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("store: %s: %w", pragma, err)
		}
	}
	for _, stmt := range []string{createRuns, createTrials, createBaselines, createSpans} {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("store: create schema: %w", err)
		}
	}
	// Databases created before baselines carried a cell snapshot need the
	// column added; CREATE TABLE IF NOT EXISTS does not alter an old table.
	if _, err := db.Exec(`ALTER TABLE baselines ADD COLUMN cells_json TEXT NOT NULL DEFAULT '[]'`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column name") {
		db.Close()
		return nil, fmt.Errorf("store: migrate baselines: %w", err)
	}

	return &sqliteStore{db: db}, nil
}

// CreateRun inserts one run and its manifest. The whole manifest is stored as
// JSON; the columns are duplicated only for querying and lifecycle updates.
func (s *sqliteStore) CreateRun(ctx context.Context, m model.RunManifest) error {
	if m.ID == "" {
		return errors.New("store: run id is empty")
	}
	manifest, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("store: marshal run %q: %w", m.ID, err)
	}

	var finished any
	if !m.FinishedAt.IsZero() {
		finished = formatTime(m.FinishedAt)
	}

	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO runs (id, suite, started_at, finished_at, status, manifest_json)
		VALUES (?, ?, ?, ?, ?, ?)`,
		m.ID, m.Suite, formatTime(m.StartedAt), finished, string(m.Status), string(manifest),
	); err != nil {
		return fmt.Errorf("store: create run %q: %w", m.ID, err)
	}
	return nil
}

// SaveTrial inserts or replaces one trial. The upsert is keyed by
// (run, task, profile, index), so retrying a save after a crash is safe.
//
// cost_usd and tokens stay NULL when the agent did not report them: a nil
// pointer is bound as NULL, never coerced to zero.
func (s *sqliteStore) SaveTrial(ctx context.Context, runID string, index int, t model.Trial) error {
	if runID == "" {
		return errors.New("store: run id is empty")
	}
	if t.TaskID == "" || t.Profile == "" {
		return errors.New("store: trial task id and profile are required")
	}

	detail, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("store: marshal trial %s/%s/%d: %w", t.TaskID, t.Profile, index, err)
	}

	var costUSD any = t.CostUSD // typed nil binds as NULL
	var tokens any = t.Tokens   // typed nil binds as NULL

	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO trials (
			run_id, task_id, profile, trial_index, outcome, duration_ms,
			cost_usd, tokens, diff_files, diff_added, diff_removed, violations,
			workspace, sandbox, reason, detail_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (run_id, task_id, profile, trial_index) DO UPDATE SET
			outcome       = excluded.outcome,
			duration_ms   = excluded.duration_ms,
			cost_usd      = excluded.cost_usd,
			tokens        = excluded.tokens,
			diff_files    = excluded.diff_files,
			diff_added    = excluded.diff_added,
			diff_removed  = excluded.diff_removed,
			violations    = excluded.violations,
			workspace     = excluded.workspace,
			sandbox       = excluded.sandbox,
			reason        = excluded.reason,
			detail_json   = excluded.detail_json`,
		runID, t.TaskID, t.Profile, index, string(t.Outcome), t.Duration.Milliseconds(),
		costUSD, tokens, t.Diff.Files, t.Diff.Added, t.Diff.Removed, len(t.Violations),
		string(t.Workspace), string(t.Sandbox), t.Reason, string(detail),
	); err != nil {
		return fmt.Errorf("store: save trial %s/%s/%d: %w", t.TaskID, t.Profile, index, err)
	}
	return nil
}

// FinishRun updates only the lifecycle columns. The manifest JSON keeps the
// status it had at creation; Load overlays these columns on top of it.
func (s *sqliteStore) FinishRun(ctx context.Context, runID string, status model.RunStatus, finished time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE runs SET finished_at = ?, status = ? WHERE id = ?`,
		formatTime(finished), string(status), runID)
	if err != nil {
		return fmt.Errorf("store: finish run %q: %w", runID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: finish run %q: %w", runID, err)
	}
	if n == 0 {
		return ErrRunNotFound
	}
	return nil
}

// RecordTraceExport patches the trace-export outcome into the manifest JSON
// frozen at CreateRun, read-modify-write. FinishRun only updates lifecycle
// columns, so this is the one place the stored manifest gains a fact known
// only after the run ends. ErrRunNotFound when the run does not exist.
func (s *sqliteStore) RecordTraceExport(ctx context.Context, runID string, kind model.TraceExportKind) error {
	if runID == "" {
		return errors.New("store: run id is empty")
	}
	var manifestJSON string
	err := s.db.QueryRowContext(ctx,
		`SELECT manifest_json FROM runs WHERE id = ?`, runID).Scan(&manifestJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRunNotFound
	}
	if err != nil {
		return fmt.Errorf("store: load run %q manifest for trace export: %w", runID, err)
	}
	var manifest model.RunManifest
	if err := json.Unmarshal([]byte(manifestJSON), &manifest); err != nil {
		return fmt.Errorf("store: decode run %q manifest: %w", runID, err)
	}
	manifest.TraceExport = kind
	body, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("store: marshal run %q manifest: %w", runID, err)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE runs SET manifest_json = ? WHERE id = ?`, string(body), runID)
	if err != nil {
		return fmt.Errorf("store: record trace export for %q: %w", runID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: record trace export for %q: %w", runID, err)
	}
	if n == 0 {
		return ErrRunNotFound
	}
	return nil
}

// Load reads one run and all of its trials. Status and FinishedAt come from
// the lifecycle columns, not from the manifest written at CreateRun. Cells are
// left nil: aggregation belongs to the caller.
func (s *sqliteStore) Load(ctx context.Context, runID string) (model.RunResult, error) {
	var (
		manifestJSON string
		status       string
		finishedAt   sql.NullString
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT manifest_json, status, finished_at FROM runs WHERE id = ?`, runID,
	).Scan(&manifestJSON, &status, &finishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return model.RunResult{}, ErrRunNotFound
	}
	if err != nil {
		return model.RunResult{}, fmt.Errorf("store: load run %q: %w", runID, err)
	}

	var manifest model.RunManifest
	if err := json.Unmarshal([]byte(manifestJSON), &manifest); err != nil {
		return model.RunResult{}, fmt.Errorf("store: decode run %q manifest: %w", runID, err)
	}
	manifest.Status = model.RunStatus(status)
	if finishedAt.Valid {
		t, err := time.Parse(time.RFC3339Nano, finishedAt.String)
		if err != nil {
			return model.RunResult{}, fmt.Errorf("store: decode run %q finished_at: %w", runID, err)
		}
		manifest.FinishedAt = t.UTC()
	} else {
		manifest.FinishedAt = time.Time{}
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT detail_json FROM trials
		WHERE run_id = ?
		ORDER BY task_id, profile, trial_index`, runID)
	if err != nil {
		return model.RunResult{}, fmt.Errorf("store: load trials for %q: %w", runID, err)
	}
	defer rows.Close()

	trials := make([]model.Trial, 0)
	for rows.Next() {
		var detail string
		if err := rows.Scan(&detail); err != nil {
			return model.RunResult{}, fmt.Errorf("store: scan trial for %q: %w", runID, err)
		}
		var t model.Trial
		if err := json.Unmarshal([]byte(detail), &t); err != nil {
			return model.RunResult{}, fmt.Errorf("store: decode trial for %q: %w", runID, err)
		}
		trials = append(trials, t)
	}
	if err := rows.Err(); err != nil {
		return model.RunResult{}, fmt.Errorf("store: load trials for %q: %w", runID, err)
	}

	return model.RunResult{Manifest: manifest, Trials: trials}, nil
}

// SetBaseline makes runID its cells the one baseline for suite, replacing any
// previous baseline. Callers decide whether a run is eligible; the store keeps
// the row honest by requiring the run to exist.
func (s *sqliteStore) SetBaseline(ctx context.Context, suite, runID string, cells []model.CellScore, at time.Time) error {
	if suite == "" || runID == "" {
		return errors.New("store: baseline suite and run id are required")
	}
	if cells == nil {
		// Marshal an empty snapshot as [], never null: a JSON null decodes to a
		// nil slice and would look like a baseline that lost its cells.
		cells = []model.CellScore{}
	}
	snapshot, err := json.Marshal(cells)
	if err != nil {
		return fmt.Errorf("store: marshal baseline cells for %q: %w", suite, err)
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO baselines (suite, run_id, created_at, cells_json)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (suite) DO UPDATE SET
			run_id     = excluded.run_id,
			created_at = excluded.created_at,
			cells_json = excluded.cells_json`,
		suite, runID, formatTime(at), string(snapshot),
	); err != nil {
		return fmt.Errorf("store: set baseline for %q: %w", suite, err)
	}
	return nil
}

// Baseline returns the stored baseline for suite.
func (s *sqliteStore) Baseline(ctx context.Context, suite string) (Baseline, error) {
	var (
		runID     string
		createdAt string
		cellsJSON string
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT run_id, created_at, cells_json FROM baselines WHERE suite = ?`, suite,
	).Scan(&runID, &createdAt, &cellsJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return Baseline{}, ErrNoBaseline
	}
	if err != nil {
		return Baseline{}, fmt.Errorf("store: baseline for %q: %w", suite, err)
	}
	at, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return Baseline{}, fmt.Errorf("store: decode baseline for %q: %w", suite, err)
	}
	var cells []model.CellScore
	if err := json.Unmarshal([]byte(cellsJSON), &cells); err != nil {
		return Baseline{}, fmt.Errorf("store: decode baseline cells for %q: %w", suite, err)
	}
	return Baseline{RunID: runID, Cells: cells, At: at.UTC()}, nil
}

// SaveSpans records a run's spans. It is an upsert keyed by (run, span), so a
// retried save after a crash replaces rows instead of duplicating them.
func (s *sqliteStore) SaveSpans(ctx context.Context, runID string, spans []model.Span) error {
	if runID == "" {
		return errors.New("store: run id is empty")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: save spans for %q: %w", runID, err)
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO spans (run_id, trace_id, span_id, parent_id, name, start_ns, end_ns, status, attributes_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (run_id, span_id) DO UPDATE SET
			trace_id        = excluded.trace_id,
			parent_id       = excluded.parent_id,
			name            = excluded.name,
			start_ns        = excluded.start_ns,
			end_ns          = excluded.end_ns,
			status          = excluded.status,
			attributes_json = excluded.attributes_json`)
	if err != nil {
		return fmt.Errorf("store: save spans for %q: %w", runID, err)
	}
	defer stmt.Close()

	for _, sp := range spans {
		attrs, err := json.Marshal(sp.Attributes)
		if err != nil {
			return fmt.Errorf("store: marshal span %q: %w", sp.SpanID, err)
		}
		if _, err := stmt.ExecContext(ctx,
			runID, sp.TraceID, sp.SpanID, sp.ParentID, sp.Name,
			sp.Start.UnixNano(), sp.End.UnixNano(), sp.Status, string(attrs),
		); err != nil {
			return fmt.Errorf("store: save span %q: %w", sp.SpanID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: save spans for %q: %w", runID, err)
	}
	return nil
}

// LoadSpans returns a run's spans in start order. A run without recorded
// spans (including one from before spans were stored) yields an empty slice.
func (s *sqliteStore) LoadSpans(ctx context.Context, runID string) ([]model.Span, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT trace_id, span_id, parent_id, name, start_ns, end_ns, status, attributes_json
		FROM spans WHERE run_id = ?
		ORDER BY start_ns, span_id`, runID)
	if err != nil {
		return nil, fmt.Errorf("store: load spans for %q: %w", runID, err)
	}
	defer rows.Close()

	spans := make([]model.Span, 0)
	for rows.Next() {
		var (
			sp        model.Span
			startNS   int64
			endNS     int64
			attrsJSON string
		)
		if err := rows.Scan(&sp.TraceID, &sp.SpanID, &sp.ParentID, &sp.Name, &startNS, &endNS, &sp.Status, &attrsJSON); err != nil {
			return nil, fmt.Errorf("store: scan span for %q: %w", runID, err)
		}
		sp.Start = time.Unix(0, startNS).UTC()
		sp.End = time.Unix(0, endNS).UTC()
		if err := json.Unmarshal([]byte(attrsJSON), &sp.Attributes); err != nil {
			return nil, fmt.Errorf("store: decode span %q attributes: %w", sp.SpanID, err)
		}
		spans = append(spans, sp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: load spans for %q: %w", runID, err)
	}
	return spans, nil
}

// Latest returns the newest run that is not still marked running, so a crashed
// run's residue does not become "the latest result".
func (s *sqliteStore) Latest(ctx context.Context) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `
		SELECT id FROM runs
		WHERE status <> ?
		ORDER BY julianday(started_at) DESC, rowid DESC
		LIMIT 1`, string(model.RunRunning),
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrRunNotFound
	}
	if err != nil {
		return "", fmt.Errorf("store: latest run: %w", err)
	}
	return id, nil
}

// List returns every run id ordered oldest to newest.
func (s *sqliteStore) List(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM runs ORDER BY julianday(started_at), rowid`)
	if err != nil {
		return nil, fmt.Errorf("store: list runs: %w", err)
	}
	defer rows.Close()

	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: scan run id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list runs: %w", err)
	}
	return ids, nil
}

func (s *sqliteStore) Close() error {
	return s.db.Close()
}

// formatTime stores instants in one canonical form: UTC, RFC3339 with a
// fixed-width nanosecond fraction, so TEXT ordering is chronological even for
// timestamps whose fraction has trailing zeros.
func formatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
}
