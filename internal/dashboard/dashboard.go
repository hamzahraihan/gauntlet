// Package dashboard serves recorded runs as read-only pages and JSON over
// HTTP: an index of runs, a run's report, its span tree, a task by profile
// matrix, a baseline regression view, per-cell trends and the raw results.
// The report and trace renderers are reused, so the web view and the
// terminal output never drift apart.
package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/hamzahraihan/gauntlet/internal/compare"
	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/report"
	"github.com/hamzahraihan/gauntlet/internal/run"
	"github.com/hamzahraihan/gauntlet/internal/store"
	"github.com/hamzahraihan/gauntlet/internal/trace"
)

// Runs is the slice of the store a dashboard needs.
type Runs interface {
	List(ctx context.Context) ([]string, error)
	Load(ctx context.Context, runID string) (model.RunResult, error)
	LoadSpans(ctx context.Context, runID string) ([]model.Span, error)
	Baseline(ctx context.Context, suite string) (store.Baseline, error)
}

// Options configure a dashboard handler.
type Options struct {
	// Limit caps how many runs a page or the API returns, newest first.
	// Zero or less means 20; values above maxLimit are clamped.
	Limit int
	// Suite, when set, only includes runs from that suite.
	Suite string
	// Token is the session token every request must present, as ?token= or
	// the cookie it sets. New rejects every request when it is empty, so a
	// caller can never serve the dashboard unauthenticated by accident.
	Token string
	// Hosts is the Host-header allowlist. Empty allows only loopback names
	// (127.0.0.1, localhost, ::1); "*" allows any host. A non-loopback
	// listener needs its own name here.
	Hosts []string
}

// maxLimit bounds ?limit=, so a crafted query cannot make the dashboard
// allocate an enormous slice.
const maxLimit = 200

// New returns the read-only dashboard handler, guarded by the Host, origin
// and session-token checks described on Options.
func New(runs Runs, opts Options) http.Handler {
	if opts.Limit <= 0 {
		opts.Limit = 20
	}
	if opts.Limit > maxLimit {
		opts.Limit = maxLimit
	}
	h := &handler{runs: runs, opts: opts}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.index)
	mux.HandleFunc("GET /run/{id}", h.runPage)
	mux.HandleFunc("GET /run/{id}/trace", h.tracePage)
	mux.HandleFunc("GET /compare", h.comparePage)
	mux.HandleFunc("GET /matrix", h.matrixPage)
	mux.HandleFunc("GET /baseline", h.baselinePage)
	mux.HandleFunc("GET /trends", h.trendsPage)
	mux.HandleFunc("GET /api/runs", h.api)
	mux.HandleFunc("GET /api/runs/{id}", h.apiRun)
	return guard(mux, opts)
}

type handler struct {
	runs Runs
	opts Options
}

// recent loads up to opts.Limit runs, newest first, with cells aggregated.
func (h *handler) recent(ctx context.Context, opts Options) ([]model.RunResult, error) {
	ids, err := h.runs.List(ctx)
	if err != nil {
		return nil, err
	}
	results := make([]model.RunResult, 0, min(opts.Limit, len(ids)))
	for i := len(ids) - 1; i >= 0 && len(results) < opts.Limit; i-- {
		res, err := h.runs.Load(ctx, ids[i])
		if err != nil {
			return nil, err
		}
		if opts.Suite != "" && res.Manifest.Suite != opts.Suite {
			continue
		}
		res.Cells = run.Aggregate(res.Trials)
		results = append(results, res)
	}
	return results, nil
}

// options applies the suite and limit query parameters over the defaults.
func (h *handler) options(r *http.Request) (Options, error) {
	opts := h.opts
	q := r.URL.Query()
	if q.Has("suite") {
		opts.Suite = q.Get("suite")
	}
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 {
			return Options{}, errors.New("limit must be a positive integer")
		}
		opts.Limit = min(n, maxLimit)
	}
	return opts, nil
}

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	opts, err := h.options(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	results, err := h.recent(r.Context(), opts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	rows := make([]runSummary, 0, len(results))
	for _, res := range results {
		rows = append(rows, summarize(res))
	}
	writePage(w, indexHTML, indexView{Suite: opts.Suite, Limit: opts.Limit, Runs: rows})
}

func (h *handler) runPage(w http.ResponseWriter, r *http.Request) {
	res, err := h.loadAggregated(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRunError(w, r, err)
		return
	}
	page, err := report.HTML(res)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, page)
}

func (h *handler) tracePage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// Load first: LoadSpans cannot tell a missing run from a run without spans.
	if _, err := h.runs.Load(r.Context(), id); errors.Is(err, store.ErrRunNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	spans, err := h.runs.LoadSpans(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	view := traceView{ID: id}
	if len(spans) > 0 {
		view.Tree = trace.Render(spans)
	}
	writePage(w, traceHTML, view)
}

// comparePage puts two runs' cells side by side. a is the current run and b
// the baseline; both default to the two newest runs.
func (h *handler) comparePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	aID, bID := q.Get("a"), q.Get("b")

	ids, err := h.runs.List(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	newest := make([]string, 0, len(ids))
	for i := len(ids) - 1; i >= 0; i-- {
		newest = append(newest, ids[i])
	}
	if aID == "" && len(newest) > 0 {
		aID = newest[0]
	}
	if bID == "" {
		for i, id := range newest {
			if id == aID && i+1 < len(newest) {
				bID = newest[i+1]
				break
			}
		}
	}

	view := compareView{Note: "No runs recorded yet."}
	if aID != "" && bID != "" {
		view.Note = ""
		current, err := h.loadAggregated(ctx, aID)
		if err != nil {
			writeRunError(w, r, err)
			return
		}
		baseline, err := h.loadAggregated(ctx, bID)
		if err != nil {
			writeRunError(w, r, err)
			return
		}
		view.Current = summarize(current)
		view.Baseline = summarize(baseline)
		view.Rows = compareCells(baseline.Cells, current.Cells)
	} else if aID != "" {
		view.Note = "No earlier run to compare against."
	}
	writePage(w, compareHTML, view)
}

// matrixPage pivots one run's cells into task rows by profile columns, so a
// run reads as a grid at a glance. ?run selects the run (default: the newest,
// honouring the suite filter); a missing cell means that profile did not run
// that task in the run.
func (h *handler) matrixPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	view := matrixView{Note: "No runs recorded yet."}

	var res model.RunResult
	found := false
	if id := r.URL.Query().Get("run"); id != "" {
		loaded, err := h.loadAggregated(ctx, id)
		if err != nil {
			writeRunError(w, r, err)
			return
		}
		res, found = loaded, true
	} else {
		opts, err := h.options(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		results, err := h.recent(ctx, Options{Limit: 1, Suite: opts.Suite})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if len(results) > 0 {
			res, found = results[0], true
		} else if opts.Suite != "" {
			view.Note = "No runs match."
		}
	}

	if found {
		view.Note = ""
		view.Run = summarize(res)
		view.Profiles, view.Rows = buildMatrix(res.Cells)
	}
	writePage(w, matrixHTML, view)
}

// baselinePage compares the newest run in a suite against the suite's stored
// baseline, using the same verdicts as `gauntlet compare`. The suite comes
// from ?suite=, then the server default, then the newest run overall.
func (h *handler) baselinePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	view := baselineView{Note: "No runs recorded yet."}

	suite := h.opts.Suite
	if q := r.URL.Query(); q.Has("suite") {
		suite = q.Get("suite")
	}
	results, err := h.recent(ctx, Options{Limit: 1, Suite: suite})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(results) == 0 {
		if suite != "" {
			view.Note = "No runs match."
			view.Suite = suite
		}
		writePage(w, baselineHTML, view)
		return
	}
	current := results[0]
	view.Suite = current.Manifest.Suite

	base, err := h.runs.Baseline(ctx, view.Suite)
	if errors.Is(err, store.ErrNoBaseline) {
		view.Note = fmt.Sprintf("No baseline set for suite %q.", view.Suite)
		writePage(w, baselineHTML, view)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if current.Manifest.ID == base.RunID {
		view.Note = "The newest run is the baseline; run something newer to compare against it."
		writePage(w, baselineHTML, view)
		return
	}
	if len(current.Cells) == 0 {
		view.Note = "The newest run has no cells to compare."
		writePage(w, baselineHTML, view)
		return
	}

	// The frozen baseline cells are the reference, even if the baseline run's
	// trials were re-aggregated since; Compare still needs its manifest for
	// drift warnings.
	baseline, err := h.loadAggregated(ctx, base.RunID)
	if err != nil {
		writeRunError(w, r, err)
		return
	}
	baseline.Cells = base.Cells
	if len(baseline.Cells) == 0 {
		view.Note = "The baseline has no cells to compare against."
		writePage(w, baselineHTML, view)
		return
	}
	rep, err := compare.Compare(current, baseline)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	view.Note = ""
	view.Baseline = summarize(baseline)
	view.Current = summarize(current)
	view.Regressions = rep.Regressions
	view.Improved = rep.Improved
	view.Insufficient = rep.Insufficient
	view.Warnings = rep.Warnings
	view.Rows = baselineRows(rep.Cells)
	writePage(w, baselineHTML, view)
}

// trendsPage shows how each cell's pass rate has moved across the newest
// runs in a suite, oldest first. The suite comes from ?suite=, then the
// server default, then the newest run overall; ?limit= caps the window.
func (h *handler) trendsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	view := trendsView{Note: "No runs recorded yet."}

	suite := h.opts.Suite
	if q := r.URL.Query(); q.Has("suite") {
		suite = q.Get("suite")
	}
	// Resolve the suite from the newest matching run when none is configured,
	// so a bare /trends follows the latest activity like /baseline does.
	if suite == "" {
		newest, err := h.recent(ctx, Options{Limit: 1})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if len(newest) == 0 {
			writePage(w, trendsHTML, view)
			return
		}
		suite = newest[0].Manifest.Suite
	}
	view.Suite = suite

	opts, err := h.options(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	opts.Suite = suite
	results, err := h.recent(ctx, opts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(results) == 0 {
		view.Note = "No runs match."
		writePage(w, trendsHTML, view)
		return
	}

	// Oldest first: trends read left to right in time.
	chrono := make([]model.RunResult, 0, len(results))
	for i := len(results) - 1; i >= 0; i-- {
		chrono = append(chrono, results[i])
	}
	view.Note = ""
	view.Limit = opts.Limit
	for _, res := range chrono {
		view.Runs = append(view.Runs, summarize(res))
	}
	view.Rows = buildTrends(chrono)
	writePage(w, trendsHTML, view)
}

func (h *handler) api(w http.ResponseWriter, r *http.Request) {
	opts, err := h.options(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	results, err := h.recent(r.Context(), opts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, results)
}

func (h *handler) apiRun(w http.ResponseWriter, r *http.Request) {
	res, err := h.loadAggregated(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRunError(w, r, err)
		return
	}
	writeJSON(w, res)
}

// loadAggregated loads one run and recomputes its cell aggregates.
func (h *handler) loadAggregated(ctx context.Context, id string) (model.RunResult, error) {
	res, err := h.runs.Load(ctx, id)
	if err != nil {
		return model.RunResult{}, err
	}
	res.Cells = run.Aggregate(res.Trials)
	return res, nil
}

// writeRunError maps a load failure to 404 for unknown runs, 500 otherwise.
func writeRunError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrRunNotFound) {
		http.NotFound(w, r)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func writeJSON(w http.ResponseWriter, v any) {
	body, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(append(body, '\n'))
}

// indexView backs the runs index: the current filter and one row per run.
type indexView struct {
	Suite string
	Limit int
	Runs  []runSummary
}

// runSummary is one index row.
type runSummary struct {
	ID      string
	Suite   string
	Status  string
	Started string
	Passed  int
	Ran     int
}

func summarize(res model.RunResult) runSummary {
	sum := runSummary{
		ID:      res.Manifest.ID,
		Suite:   res.Manifest.Suite,
		Status:  string(res.Manifest.Status),
		Started: res.Manifest.StartedAt.UTC().Format("2006-01-02 15:04"),
	}
	for _, cell := range res.Cells {
		sum.Passed += cell.Passed
		sum.Ran += cell.Ran
	}
	return sum
}

// traceView backs the trace page.
type traceView struct {
	ID   string
	Tree string
}

// compareView backs the comparison page: two runs and their cells side by side.
type compareView struct {
	Baseline runSummary
	Current  runSummary
	Rows     []compareRow
	Note     string
}

// compareRow is one task and profile as seen in both runs.
type compareRow struct {
	Task    string
	Profile string
	Base    string
	Cur     string
	Delta   string
}

// compareCells pairs cells by task and profile, sorted by task then profile.
func compareCells(baseline, current []model.CellScore) []compareRow {
	type key struct{ task, profile string }
	index := func(cells []model.CellScore) map[key]model.CellScore {
		m := make(map[key]model.CellScore, len(cells))
		for _, c := range cells {
			m[key{c.TaskID, c.Profile}] = c
		}
		return m
	}
	base, cur := index(baseline), index(current)
	keys := make(map[key]struct{}, len(base)+len(cur))
	for k := range base {
		keys[k] = struct{}{}
	}
	for k := range cur {
		keys[k] = struct{}{}
	}
	sorted := make([]key, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].task != sorted[j].task {
			return sorted[i].task < sorted[j].task
		}
		return sorted[i].profile < sorted[j].profile
	})

	rows := make([]compareRow, 0, len(sorted))
	for _, k := range sorted {
		bc, bOK := base[k]
		ac, aOK := cur[k]
		row := compareRow{Task: k.task, Profile: k.profile, Base: "-", Cur: "-", Delta: "-"}
		if bOK {
			row.Base = cellRate(bc)
		}
		if aOK {
			row.Cur = cellRate(ac)
		}
		if bOK && aOK {
			row.Delta = fmt.Sprintf("%+dpp", pct(ac)-pct(bc))
		}
		rows = append(rows, row)
	}
	return rows
}

// cellRate renders a cell's pass count and rounded percentage.
func cellRate(c model.CellScore) string {
	return fmt.Sprintf("%d/%d (%d%%)", c.Passed, c.Ran, pct(c))
}

// pct is the rounded pass percentage; a cell that never ran scores 0.
func pct(c model.CellScore) int {
	if c.Ran == 0 {
		return 0
	}
	return (100*c.Passed + c.Ran/2) / c.Ran
}

// matrixView backs the task by profile matrix page.
type matrixView struct {
	Run      runSummary
	Profiles []string
	Rows     []matrixRow
	Note     string
}

// matrixRow is one task across every profile in the run.
type matrixRow struct {
	Task  string
	Cells []matrixCell
}

// matrixCell is one task-profile intersection; Class shades it by pass rate.
type matrixCell struct {
	Text  string
	Class string
}

// buildMatrix pivots cells into sorted profile columns and task rows.
func buildMatrix(cells []model.CellScore) ([]string, []matrixRow) {
	byKey := make(map[[2]string]model.CellScore, len(cells))
	profileSet := map[string]struct{}{}
	taskSet := map[string]struct{}{}
	for _, c := range cells {
		byKey[[2]string{c.TaskID, c.Profile}] = c
		profileSet[c.Profile] = struct{}{}
		taskSet[c.TaskID] = struct{}{}
	}
	profiles := make([]string, 0, len(profileSet))
	for p := range profileSet {
		profiles = append(profiles, p)
	}
	sort.Strings(profiles)
	tasks := make([]string, 0, len(taskSet))
	for t := range taskSet {
		tasks = append(tasks, t)
	}
	sort.Strings(tasks)

	rows := make([]matrixRow, 0, len(tasks))
	for _, task := range tasks {
		row := matrixRow{Task: task, Cells: make([]matrixCell, 0, len(profiles))}
		for _, profile := range profiles {
			cell, ok := byKey[[2]string{task, profile}]
			if !ok {
				row.Cells = append(row.Cells, matrixCell{Text: "-", Class: "cell-none"})
				continue
			}
			row.Cells = append(row.Cells, matrixCell{Text: cellRate(cell), Class: cellClass(cell)})
		}
		rows = append(rows, row)
	}
	return profiles, rows
}

// cellClass shades a matrix cell: full green at 100%, amber from half, red
// below that; a cell that never ran stays unshaded.
func cellClass(c model.CellScore) string {
	switch {
	case c.Ran == 0:
		return ""
	case pct(c) == 100:
		return "cell-good"
	case pct(c) >= 50:
		return "cell-mid"
	default:
		return "cell-bad"
	}
}

// baselineView backs the baseline regression page.
type baselineView struct {
	Suite        string
	Baseline     runSummary
	Current      runSummary
	Regressions  int
	Improved     int
	Insufficient int
	Warnings     []string
	Rows         []baselineRow
	Note         string
}

// baselineRow is one cell's verdict against the baseline.
type baselineRow struct {
	Task    string
	Profile string
	Base    string
	Cur     string
	Verdict string
	Class   string
}

func baselineRows(cells []compare.Cell) []baselineRow {
	rows := make([]baselineRow, 0, len(cells))
	for _, c := range cells {
		row := baselineRow{Task: c.TaskID, Profile: c.Profile, Base: "-", Cur: "-", Verdict: string(c.Verdict), Class: verdictClass(c.Verdict)}
		if c.HasBaseline {
			row.Base = cellRate(c.Baseline)
		}
		if c.HasCurrent {
			row.Cur = cellRate(c.Current)
		}
		rows = append(rows, row)
	}
	return rows
}

// verdictClass shades a baseline verdict like a matrix cell.
func verdictClass(v compare.Verdict) string {
	switch v {
	case compare.Regressed:
		return "cell-bad"
	case compare.Improved:
		return "cell-good"
	case compare.Clean:
		return ""
	default:
		return "cell-none"
	}
}

type trendsView struct {
	Suite string
	Limit int
	Runs  []runSummary // oldest first, matching the trend points
	Rows  []trendRow
	Note  string
}

// trendRow is one cell's pass-rate history across the runs in the window.
type trendRow struct {
	Task    string
	Profile string
	Points  string // oldest first, "67% → 100% → 50%"; "-" when the cell was absent
	Latest  string // cellRate of the most recent run that has the cell
	Class   string // shading for Latest, like a matrix cell
}

// buildTrends lays cell pass rates over runs (already oldest first). A run
// missing a cell contributes "-", so absent runs stay visible on the axis.
func buildTrends(runs []model.RunResult) []trendRow {
	type key struct{ task, profile string }
	points := make(map[key][]string)
	latest := make(map[key]model.CellScore)
	for i, res := range runs {
		for _, c := range res.Cells {
			k := key{c.TaskID, c.Profile}
			latest[k] = c
			pts := points[k]
			if pts == nil {
				pts = make([]string, len(runs))
				for j := range pts {
					pts[j] = "-"
				}
				points[k] = pts
			}
			pts[i] = fmt.Sprintf("%d%%", pct(c))
		}
	}
	rows := make([]trendRow, 0, len(points))
	for k, pts := range points {
		c := latest[k]
		rows = append(rows, trendRow{
			Task:    k.task,
			Profile: k.profile,
			Points:  strings.Join(pts, " → "),
			Latest:  cellRate(c),
			Class:   cellClass(c),
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Task != rows[j].Task {
			return rows[i].Task < rows[j].Task
		}
		return rows[i].Profile < rows[j].Profile
	})
	return rows
}

// writePage renders tmpl into a buffer first, so template errors still end as
// a clean 500 instead of half a page with a 200.
func writePage(w http.ResponseWriter, tmpl *template.Template, data any) {
	var b strings.Builder
	if err := tmpl.Execute(&b, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, b.String())
}

// pageStyle is shared by every dashboard page.
const pageStyle = `:root { color-scheme: light dark; }
body { font: 15px/1.5 system-ui, -apple-system, "Segoe UI", sans-serif; margin: 2rem auto; max-width: 62rem; padding: 0 1rem; }
h1 { font-size: 1.4rem; margin: 0 0 .5rem; }
table { border-collapse: collapse; width: 100%; }
th, td { padding: .35rem .6rem; border-bottom: 1px solid #8883; text-align: left; }
th { font-size: .78rem; text-transform: uppercase; letter-spacing: .04em; color: #767676; font-weight: 600; }
td.num { text-align: right; font-variant-numeric: tabular-nums; }
.muted { color: #767676; }
pre { overflow-x: auto; padding: .75rem; border: 1px solid #8883; border-radius: 4px; }`

var indexHTML = template.Must(template.New("index").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Gauntlet runs</title>
<style>
` + pageStyle + `
</style>
</head>
<body>
<main>
<h1>Gauntlet runs</h1>
<p><a href="/baseline">baseline</a> · <a href="/compare">compare</a> · <a href="/matrix">matrix</a> · <a href="/trends">trends</a></p>
<form method="get" action="/">
<input type="text" name="suite" value="{{.Suite}}" placeholder="suite" size="12">
<input type="number" name="limit" value="{{.Limit}}" min="1" style="width: 5rem">
<button type="submit">Filter</button>
</form>
{{if .Runs}}<table>
<thead><tr><th>Run</th><th>Suite</th><th>Status</th><th>Started</th><th>Passed</th><th>Ran</th><th>Links</th></tr></thead>
<tbody>
{{range .Runs}}<tr><td><a href="/run/{{.ID}}">{{.ID}}</a></td><td>{{.Suite}}</td><td>{{.Status}}</td><td>{{.Started}}</td><td class="num">{{.Passed}}</td><td class="num">{{.Ran}}</td><td><a href="/run/{{.ID}}/trace">trace</a> · <a href="/compare?a={{.ID}}">compare</a> · <a href="/matrix?run={{.ID}}">matrix</a></td></tr>
{{end}}</tbody>
</table>{{else if .Suite}}<p class="muted">No runs match.</p>{{else}}<p class="muted">No runs recorded yet.</p>{{end}}
</main>
</body>
</html>
`))

var traceHTML = template.Must(template.New("trace").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Gauntlet trace: {{.ID}}</title>
<style>
` + pageStyle + `
</style>
</head>
<body>
<main>
<h1>Gauntlet trace: {{.ID}}</h1>
{{if .Tree}}<pre>{{.Tree}}</pre>{{else}}<p class="muted">No spans were recorded for this run.</p>{{end}}
<p><a href="/run/{{.ID}}">back to the run report</a></p>
</main>
</body>
</html>
`))

var compareHTML = template.Must(template.New("compare").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Gauntlet compare</title>
<style>
` + pageStyle + `
</style>
</head>
<body>
<main>
<h1>Compare runs</h1>
<form method="get" action="/compare">
<input type="text" name="a" value="{{.Current.ID}}" placeholder="current run" size="26">
<input type="text" name="b" value="{{.Baseline.ID}}" placeholder="baseline run" size="26">
<button type="submit">Compare</button>
</form>
{{if .Note}}<p class="muted">{{.Note}}</p>{{else}}
<p>current <a href="/run/{{.Current.ID}}">{{.Current.ID}}</a> ({{.Current.Suite}}) against baseline <a href="/run/{{.Baseline.ID}}">{{.Baseline.ID}}</a> ({{.Baseline.Suite}})</p>
{{if .Rows}}<table>
<thead><tr><th>Task</th><th>Profile</th><th>Baseline</th><th>Current</th><th>Δ rate</th></tr></thead>
<tbody>
{{range .Rows}}<tr><td>{{.Task}}</td><td>{{.Profile}}</td><td>{{.Base}}</td><td>{{.Cur}}</td><td>{{.Delta}}</td></tr>
{{end}}</tbody>
</table>{{else}}<p class="muted">Neither run has cells.</p>{{end}}
{{end}}
<p><a href="/">back to runs</a></p>
</main>
</body>
</html>
`))

var matrixHTML = template.Must(template.New("matrix").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Gauntlet matrix{{if .Run.ID}}: {{.Run.ID}}{{end}}</title>
<style>
` + pageStyle + `
td.cell-good { background: #2e7d3222; }
td.cell-mid { background: #b5890022; }
td.cell-bad { background: #b3261e22; }
td.cell-none { color: #767676; }
</style>
</head>
<body>
<main>
<h1>Task × profile matrix</h1>
<form method="get" action="/matrix">
<input type="text" name="run" value="{{.Run.ID}}" placeholder="run id (default: newest)" size="26">
<button type="submit">Show</button>
</form>
{{if .Note}}<p class="muted">{{.Note}}</p>{{else}}
<p>run <a href="/run/{{.Run.ID}}">{{.Run.ID}}</a> ({{.Run.Suite}}, {{.Run.Status}}, started {{.Run.Started}})</p>
{{if .Rows}}<table>
<thead><tr><th>Task</th>{{range .Profiles}}<th>{{.}}</th>{{end}}</tr></thead>
<tbody>
{{range .Rows}}<tr><td>{{.Task}}</td>{{range .Cells}}<td{{if .Class}} class="{{.Class}}"{{end}}>{{.Text}}</td>{{end}}</tr>
{{end}}</tbody>
</table>{{else}}<p class="muted">This run has no cells.</p>{{end}}
{{end}}
<p><a href="/">back to runs</a></p>
</main>
</body>
</html>
`))

var baselineHTML = template.Must(template.New("baseline").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Gauntlet baseline{{if .Suite}}: {{.Suite}}{{end}}</title>
<style>
` + pageStyle + `
td.cell-good { background: #2e7d3222; }
td.cell-mid { background: #b5890022; }
td.cell-bad { background: #b3261e22; }
td.cell-none { color: #767676; }
</style>
</head>
<body>
<main>
<h1>Baseline regressions</h1>
<form method="get" action="/baseline">
<input type="text" name="suite" value="{{.Suite}}" placeholder="suite" size="16">
<button type="submit">Show</button>
</form>
{{if .Note}}<p class="muted">{{.Note}}</p>{{else}}
<p>newest <a href="/run/{{.Current.ID}}">{{.Current.ID}}</a> (started {{.Current.Started}}) against baseline <a href="/run/{{.Baseline.ID}}">{{.Baseline.ID}}</a> (started {{.Baseline.Started}})</p>
<p>{{.Regressions}} regressed · {{.Improved}} improved · {{.Insufficient}} insufficient</p>
{{if .Warnings}}<ul>
{{range .Warnings}}<li>{{.}}</li>
{{end}}</ul>{{end}}
{{if .Rows}}<table>
<thead><tr><th>Task</th><th>Profile</th><th>Baseline</th><th>Current</th><th>Verdict</th></tr></thead>
<tbody>
{{range .Rows}}<tr><td>{{.Task}}</td><td>{{.Profile}}</td><td>{{.Base}}</td><td>{{.Cur}}</td><td{{if .Class}} class="{{.Class}}"{{end}}>{{.Verdict}}</td></tr>
{{end}}</tbody>
</table>{{else}}<p class="muted">No cells to compare.</p>{{end}}
{{end}}
<p><a href="/">back to runs</a></p>
</main>
</body>
</html>
`))

var trendsHTML = template.Must(template.New("trends").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Gauntlet trends{{if .Suite}}: {{.Suite}}{{end}}</title>
<style>
` + pageStyle + `
td.cell-good { background: #2e7d3222; }
td.cell-mid { background: #b5890022; }
td.cell-bad { background: #b3261e22; }
td.cell-none { color: #767676; }
</style>
</head>
<body>
<main>
<h1>Trends{{if .Suite}}: {{.Suite}}{{end}}</h1>
<form method="get" action="/trends">
<input type="text" name="suite" value="{{.Suite}}" placeholder="suite" size="16">
<input type="number" name="limit" value="{{.Limit}}" min="1" style="width: 5rem">
<button type="submit">Show</button>
</form>
{{if .Note}}<p class="muted">{{.Note}}</p>{{else}}
<p class="muted">oldest → newest:
{{range .Runs}}<a href="/run/{{.ID}}">{{.ID}}</a> ({{.Started}}) · {{end}}
</p>
{{if .Rows}}<table>
<thead><tr><th>Task</th><th>Profile</th><th>Pass rate history</th><th>Latest</th></tr></thead>
<tbody>
{{range .Rows}}<tr><td>{{.Task}}</td><td>{{.Profile}}</td><td>{{.Points}}</td><td{{if .Class}} class="{{.Class}}"{{end}}>{{.Latest}}</td></tr>
{{end}}</tbody>
</table>{{else}}<p class="muted">No cells in these runs.</p>{{end}}
{{end}}
<p><a href="/">back to runs</a></p>
</main>
</body>
</html>
`))
