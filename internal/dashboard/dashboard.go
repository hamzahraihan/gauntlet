// Package dashboard serves recorded runs as read-only pages and JSON over
// HTTP. It reuses the report renderers, so the web view and the terminal
// output never drift apart.
package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/report"
	"github.com/hamzahraihan/gauntlet/internal/run"
	"github.com/hamzahraihan/gauntlet/internal/store"
)

// Runs is the slice of the store a dashboard needs.
type Runs interface {
	List(ctx context.Context) ([]string, error)
	Load(ctx context.Context, runID string) (model.RunResult, error)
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
	mux.HandleFunc("GET /api/runs", h.api)
	return mux
}

type handler struct {
	runs Runs
	opts Options
}

// recent loads up to Limit runs, newest first, with cells aggregated.
func (h *handler) recent(ctx context.Context) ([]model.RunResult, error) {
	ids, err := h.runs.List(ctx)
	if err != nil {
		return nil, err
	}
	results := make([]model.RunResult, 0, h.opts.Limit)
	for i := len(ids) - 1; i >= 0 && len(results) < h.opts.Limit; i-- {
		res, err := h.runs.Load(ctx, ids[i])
		if err != nil {
			return nil, err
		}
		if h.opts.Suite != "" && res.Manifest.Suite != h.opts.Suite {
			continue
		}
		res.Cells = run.Aggregate(res.Trials)
		results = append(results, res)
	}
	return results, nil
}

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	results, err := h.recent(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	page, err := report.HTMLRuns(results)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, page)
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

func (h *handler) api(w http.ResponseWriter, r *http.Request) {
	results, err := h.recent(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	body, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(append(body, '\n'))
}
