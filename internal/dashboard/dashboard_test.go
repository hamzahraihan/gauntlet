package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/store"
)

// fakeRuns serves a fixed set of runs, oldest to newest, like the SQLite store.
type fakeRuns struct {
	ids     []string
	results map[string]model.RunResult
	spans   map[string][]model.Span
}

func (f *fakeRuns) List(ctx context.Context) ([]string, error) { return f.ids, nil }

func (f *fakeRuns) Load(ctx context.Context, runID string) (model.RunResult, error) {
	res, ok := f.results[runID]
	if !ok {
		return model.RunResult{}, store.ErrRunNotFound
	}
	return res, nil
}

func (f *fakeRuns) LoadSpans(ctx context.Context, runID string) ([]model.Span, error) {
	return f.spans[runID], nil
}

func newFake() *fakeRuns {
	f := &fakeRuns{results: map[string]model.RunResult{}, spans: map[string][]model.Span{}}
	for _, r := range []struct{ id, suite string }{
		{"20261201T000000-aaaaaa", "fixtures"},
		{"20261202T000000-bbbbbb", "fixtures"},
		{"20261203T000000-cccccc", "public"},
	} {
		f.ids = append(f.ids, r.id)
		f.results[r.id] = model.RunResult{Manifest: model.RunManifest{
			ID: r.id, Suite: r.suite, Status: model.RunCompleted,
		}}
	}
	start := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	f.spans["20261202T000000-bbbbbb"] = []model.Span{
		{SpanID: "1", Name: "run", Start: start, End: start.Add(2 * time.Second)},
		{SpanID: "2", ParentID: "1", Name: "trial", Start: start, End: start.Add(time.Second)},
	}
	setTrials := func(id string, trials ...model.Trial) {
		res := f.results[id]
		res.Trials = trials
		f.results[id] = res
	}
	setTrials("20261202T000000-bbbbbb", model.Trial{TaskID: "go-empty-input", Profile: "deepseek-100m", Outcome: model.Passed})
	setTrials("20261203T000000-cccccc", model.Trial{TaskID: "go-empty-input", Profile: "deepseek-100m", Outcome: model.Failed})
	return f
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestIndexShowsNewestRunsFirstAndHonorsLimit(t *testing.T) {
	h := New(newFake(), Options{Limit: 2})
	rec := get(t, h, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	body := rec.Body.String()
	newest := "20261203T000000-cccccc"
	older := "20261202T000000-bbbbbb"
	for _, id := range []string{newest, older} {
		if !strings.Contains(body, id) {
			t.Errorf("index missing run %q", id)
		}
	}
	if strings.Contains(body, "20261201T000000-aaaaaa") {
		t.Error("index should cut runs beyond the limit")
	}
	if strings.Index(body, newest) > strings.Index(body, older) {
		t.Error("index should list the newest run first")
	}
}

func TestIndexFiltersBySuite(t *testing.T) {
	h := New(newFake(), Options{Suite: "fixtures"})
	body := get(t, h, "/").Body.String()
	if strings.Contains(body, "20261203T000000-cccccc") {
		t.Error("index should skip runs from another suite")
	}
	if !strings.Contains(body, "20261201T000000-aaaaaa") {
		t.Error("index should include runs from the selected suite")
	}
}

func TestIndexQueryOverridesFilters(t *testing.T) {
	h := New(newFake(), Options{})
	body := get(t, h, "/?suite=public&limit=5").Body.String()
	if strings.Contains(body, "20261202T000000-bbbbbb") {
		t.Error("suite query should drop runs from other suites")
	}
	if !strings.Contains(body, "20261203T000000-cccccc") {
		t.Error("suite query should keep runs from the named suite")
	}

	body = get(t, h, "/?limit=1").Body.String()
	if strings.Contains(body, "20261202T000000-bbbbbb") {
		t.Error("limit query should cut older runs")
	}

	for _, path := range []string{"/?limit=0", "/?limit=x"} {
		if rec := get(t, h, path); rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s = %d, want 400", path, rec.Code)
		}
	}
}

func TestAPIQueryOverridesFilters(t *testing.T) {
	h := New(newFake(), Options{})
	rec := get(t, h, "/api/runs?suite=fixtures")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/runs?suite=fixtures = %d, want 200", rec.Code)
	}
	var results []model.RunResult
	if err := json.Unmarshal(rec.Body.Bytes(), &results); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(results) != 2 {
		t.Errorf("got %d runs, want 2", len(results))
	}
}

func TestRunPageAndNotFound(t *testing.T) {
	h := New(newFake(), Options{})
	rec := get(t, h, "/run/20261202T000000-bbbbbb")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET run page = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Gauntlet report: 20261202T000000-bbbbbb", "fixtures"} {
		if !strings.Contains(body, want) {
			t.Errorf("run page missing %q", want)
		}
	}

	if rec := get(t, h, "/run/missing"); rec.Code != http.StatusNotFound {
		t.Errorf("GET missing run = %d, want 404", rec.Code)
	}
}

func TestTracePageAndNotFound(t *testing.T) {
	h := New(newFake(), Options{})
	rec := get(t, h, "/run/20261202T000000-bbbbbb/trace")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET trace page = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Gauntlet trace: 20261202T000000-bbbbbb", "<pre>", "└─ trial"} {
		if !strings.Contains(body, want) {
			t.Errorf("trace page missing %q", want)
		}
	}

	if rec := get(t, h, "/run/20261201T000000-aaaaaa/trace"); !strings.Contains(rec.Body.String(), "No spans were recorded") {
		t.Error("trace page for a run without spans should say so")
	}
	if rec := get(t, h, "/run/missing/trace"); rec.Code != http.StatusNotFound {
		t.Errorf("GET missing trace = %d, want 404", rec.Code)
	}
}

func TestAPIListRunsAsJSON(t *testing.T) {
	h := New(newFake(), Options{})
	rec := get(t, h, "/api/runs")
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var results []model.RunResult
	if err := json.Unmarshal(rec.Body.Bytes(), &results); err != nil {
		t.Fatalf("api response is not JSON: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("api returned %d runs, want 3", len(results))
	}
	if results[0].Manifest.ID != "20261203T000000-cccccc" {
		t.Errorf("api newest = %q, want the newest run first", results[0].Manifest.ID)
	}
}

func TestAPIOneRunAsJSON(t *testing.T) {
	h := New(newFake(), Options{})
	rec := get(t, h, "/api/runs/20261202T000000-bbbbbb")
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var res model.RunResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("api response is not JSON: %v", err)
	}
	if res.Manifest.ID != "20261202T000000-bbbbbb" {
		t.Errorf("api run id = %q, want the requested run", res.Manifest.ID)
	}

	if rec := get(t, h, "/api/runs/missing"); rec.Code != http.StatusNotFound {
		t.Errorf("GET missing run as JSON = %d, want 404", rec.Code)
	}
}

func TestMethodNotAllowed(t *testing.T) {
	h := New(newFake(), Options{})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST / = %d, want 405", rec.Code)
	}
}

func TestComparePage(t *testing.T) {
	h := New(newFake(), Options{})
	rec := get(t, h, "/compare?a=20261203T000000-cccccc&b=20261202T000000-bbbbbb")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET compare = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"20261203T000000-cccccc", "20261202T000000-bbbbbb",
		"go-empty-input", "deepseek-100m",
		"1/1 (100%)", "0/1 (0%)", "-100pp",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("compare page missing %q", want)
		}
	}

	if rec := get(t, h, "/compare?a=missing&b=20261202T000000-bbbbbb"); rec.Code != http.StatusNotFound {
		t.Errorf("GET compare with a missing run = %d, want 404", rec.Code)
	}
}

func TestComparePageDefaultsToNewestTwo(t *testing.T) {
	h := New(newFake(), Options{})
	body := get(t, h, "/compare").Body.String()
	for _, want := range []string{"20261203T000000-cccccc", "20261202T000000-bbbbbb"} {
		if !strings.Contains(body, want) {
			t.Errorf("default compare page missing %q", want)
		}
	}
}
