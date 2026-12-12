package tui

import (
	"errors"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/hamzahraihan/gauntlet/internal/compare"
	gauntletmodel "github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/report"
	"github.com/hamzahraihan/gauntlet/internal/run"
	"github.com/hamzahraihan/gauntlet/internal/store"
	tracepkg "github.com/hamzahraihan/gauntlet/internal/trace"
)

// aggregate folds trials into cells exactly as the CLI's report path does.
func aggregate(trials []gauntletmodel.Trial) []gauntletmodel.CellScore {
	return run.Aggregate(trials)
}

// reportText renders a run's terminal report, or an explanation when
// rendering itself fails.
func reportText(res gauntletmodel.RunResult) string {
	text, err := report.Render(res)
	if err != nil {
		return fmt.Sprintf("report unavailable: %s\n", sanitizeLine(err.Error()))
	}
	return text
}

// loadRunsCmd lists recorded runs newest first (DataSource.List is oldest
// first, mirroring store.Store) and loads up to RunLimit of them. A run that
// fails to load individually is skipped rather than failing the whole list:
// one corrupt run directory should not hide the rest.
func (m model) loadRunsCmd() tea.Cmd {
	data, limit, ctx := m.data, m.runLimit, m.context()
	return func() tea.Msg {
		ids, err := data.List(ctx)
		if err != nil {
			return runsLoadedMsg{err: err}
		}
		var rows []runRow
		skipped := 0
		for i := len(ids) - 1; i >= 0 && len(rows) < limit; i-- {
			res, err := data.Load(ctx, ids[i])
			if err != nil {
				skipped++
				continue
			}
			rows = append(rows, summarizeRun(res))
		}
		return runsLoadedMsg{rows: rows, total: len(ids), skipped: skipped}
	}
}

// runsListNotice explains any gap between runs recorded and runs shown, so
// the limit and unreadable runs are visible instead of silent.
func runsListNotice(shown, total, skipped int) string {
	switch {
	case skipped > 0 && total > shown:
		return sanitizeLine(fmt.Sprintf("showing %d of %d runs; %d unreadable", shown, total, skipped))
	case skipped > 0:
		return sanitizeLine(fmt.Sprintf("%d run(s) unreadable and skipped", skipped))
	case total > shown:
		return sanitizeLine(fmt.Sprintf("showing %d of %d runs", shown, total))
	}
	return ""
}

// summarizeRun folds a loaded run into its list row, summing passed/ran over
// the aggregated cells like the dashboard index does.
func summarizeRun(res gauntletmodel.RunResult) runRow {
	row := runRow{
		ID:      res.Manifest.ID,
		Suite:   res.Manifest.Suite,
		Status:  string(res.Manifest.Status),
		Started: res.Manifest.StartedAt,
	}
	for _, cell := range aggregate(res.Trials) {
		row.Passed += cell.Passed
		row.Ran += cell.Ran
		row.NotRun += cell.NotRun
	}
	return row
}

// loadRunCmd loads one run by ID. Aggregation happens in Update when the
// result arrives, so this stays a thin fetch.
func (m model) loadRunCmd(runID string) tea.Cmd {
	data := m.data
	return func() tea.Msg {
		if data == nil {
			return runLoadedMsg{err: errors.New("no data source")}
		}
		res, err := data.Load(m.context(), runID)
		return runLoadedMsg{res: res, err: err}
	}
}

// loadTraceCmd loads and renders one run's spans. Empty traces and load
// failures become explanatory text, never an empty screen.
func (m model) loadTraceCmd(runID string) tea.Cmd {
	data, gen := m.data, m.traceGen
	return func() tea.Msg {
		if data == nil {
			return traceLoadedMsg{text: "no data source\n", gen: gen, runID: runID}
		}
		spans, err := data.LoadSpans(m.context(), runID)
		if err != nil {
			return traceLoadedMsg{text: fmt.Sprintf("trace unavailable: %v\n", err), gen: gen, runID: runID}
		}
		text := tracepkg.Render(spans)
		if text == "" {
			text = "no spans recorded for this run\n"
		}
		return traceLoadedMsg{text: text, gen: gen, runID: runID}
	}
}

// loadCompareCmd compares the current run against its suite's frozen
// baseline snapshot, mirroring the dashboard's baseline page: the stored
// cells are the reference (loaded.Cells = base.Cells), the baseline run is
// loaded only for its manifest/drift facts.
func (m model) loadCompareCmd() tea.Cmd {
	data, current, gen := m.data, m.current, m.compareGen
	runID := current.Manifest.ID
	return func() tea.Msg {
		if data == nil {
			return compareLoadedMsg{text: "no data source\n", gen: gen, runID: runID}
		}
		ctx := m.context()
		suite := current.Manifest.Suite
		base, err := data.Baseline(ctx, suite)
		switch {
		case errors.Is(err, store.ErrNoBaseline):
			return compareLoadedMsg{text: fmt.Sprintf("no baseline set for suite %q\n", suite), gen: gen, runID: runID}
		case err != nil:
			return compareLoadedMsg{text: fmt.Sprintf("compare unavailable: %v\n", err), gen: gen, runID: runID}
		}
		loaded, err := data.Load(ctx, base.RunID)
		if err != nil {
			return compareLoadedMsg{text: fmt.Sprintf("compare unavailable: %v\n", err), gen: gen, runID: runID}
		}
		loaded.Cells = base.Cells
		rep, err := compare.Compare(current, loaded)
		if err != nil {
			return compareLoadedMsg{text: fmt.Sprintf("compare unavailable: %v\n", err), gen: gen, runID: runID}
		}
		text, err := compare.Render(rep)
		if err != nil {
			return compareLoadedMsg{text: fmt.Sprintf("compare unavailable: %v\n", err), gen: gen, runID: runID}
		}
		return compareLoadedMsg{text: text, gen: gen, runID: runID}
	}
}

// loadTrialDetailCmd builds one trial's detail text in a command goroutine:
// the log/patch reads are bounded tail reads (see readTail), and the result
// is generation-guarded in Update like the trace/compare loads.
func (m model) loadTrialDetailCmd(trial gauntletmodel.Trial, gen int) tea.Cmd {
	return func() tea.Msg {
		return trialDetailLoadedMsg{text: trialDetailText(trial), gen: gen}
	}
}

// setBaselineCmd freezes the given cells as the suite's baseline and reports
// the outcome as a notice.
func (m model) setBaselineCmd(suite, runID string, cells []gauntletmodel.CellScore) tea.Cmd {
	data := m.data
	return func() tea.Msg {
		if data == nil {
			return noticeMsg{text: "no data source"}
		}
		if err := data.SetBaseline(m.context(), suite, runID, cells, time.Now()); err != nil {
			return noticeMsg{text: sanitizeLine(fmt.Sprintf("baseline: %v", err))}
		}
		return noticeMsg{text: fmt.Sprintf("baseline set for suite %q (%s)", suite, runID)}
	}
}
