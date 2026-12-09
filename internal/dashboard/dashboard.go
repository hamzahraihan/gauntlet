// Package dashboard serves recorded runs as read-only pages and JSON over
// HTTP: an index of runs, a run's report, its span tree and the raw results.
// The report and trace renderers are reused, so the web view and the terminal
// output never drift apart.
package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"strconv"
	"strings"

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
}

// Options configure a dashboard handler.
type Options struct {
	// Limit caps how many runs a page or the API returns, newest first.
	// Zero or less means 20.
	Limit int
	// Suite, when set, only includes runs from that suite.
	Suite string
}

// New returns the read-only dashboard handler.
func New(runs Runs, opts Options) http.Handler {
	if opts.Limit <= 0 {
		opts.Limit = 20
	}
	h := &handler{runs: runs, opts: opts}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.index)
	mux.HandleFunc("GET /run/{id}", h.runPage)
	mux.HandleFunc("GET /run/{id}/trace", h.tracePage)
	mux.HandleFunc("GET /api/runs", h.api)
	mux.HandleFunc("GET /api/runs/{id}", h.apiRun)
	return mux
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
	results := make([]model.RunResult, 0, opts.Limit)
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
		opts.Limit = n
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
	res, err := h.runs.Load(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrRunNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	res.Cells = run.Aggregate(res.Trials)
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
	res, err := h.runs.Load(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrRunNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	res.Cells = run.Aggregate(res.Trials)
	writeJSON(w, res)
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
<form method="get" action="/">
<input type="text" name="suite" value="{{.Suite}}" placeholder="suite" size="12">
<input type="number" name="limit" value="{{.Limit}}" min="1" style="width: 5rem">
<button type="submit">Filter</button>
</form>
{{if .Runs}}<table>
<thead><tr><th>Run</th><th>Suite</th><th>Status</th><th>Started</th><th>Passed</th><th>Ran</th><th>Trace</th></tr></thead>
<tbody>
{{range .Runs}}<tr><td><a href="/run/{{.ID}}">{{.ID}}</a></td><td>{{.Suite}}</td><td>{{.Status}}</td><td>{{.Started}}</td><td class="num">{{.Passed}}</td><td class="num">{{.Ran}}</td><td><a href="/run/{{.ID}}/trace">trace</a></td></tr>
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
