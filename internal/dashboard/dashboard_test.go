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
	ids       []string
	results   map[string]model.RunResult
	spans     map[string][]model.Span
	baselines map[string]store.Baseline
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

func (f *fakeRuns) Baseline(ctx context.Context, suite string) (store.Baseline, error) {
	base, ok := f.baselines[suite]
	if !ok {
		return store.Baseline{}, store.ErrNoBaseline
	}
	return base, nil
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
	setTrials("20261202T000000-bbbbbb",
		model.Trial{TaskID: "go-empty-input", Profile: "deepseek-100m", Outcome: model.Passed},
		model.Trial{TaskID: "go-empty-input", Profile: "iceman", Outcome: model.Failed},
		model.Trial{TaskID: "ts-deep-merge", Profile: "deepseek-100m", Outcome: model.Passed},
		model.Trial{TaskID: "ts-deep-merge", Profile: "deepseek-100m", Outcome: model.Failed},
		// No ts-deep-merge/iceman trial: the matrix should show a dash there.
	)
	setTrials("20261203T000000-cccccc", model.Trial{TaskID: "go-empty-input", Profile: "deepseek-100m", Outcome: model.Failed})
	return f
}

const testToken = "test-token"

// newTestHandler builds a dashboard with the token the test helpers send.
func newTestHandler(f *fakeRuns, opts Options) http.Handler {
	opts.Token = testToken
	return New(f, opts)
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "127.0.0.1:8080"
	req.AddCookie(&http.Cookie{Name: tokenCookie, Value: testToken})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestIndexShowsNewestRunsFirstAndHonorsLimit(t *testing.T) {
	h := newTestHandler(newFake(), Options{Limit: 2})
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
	h := newTestHandler(newFake(), Options{Suite: "fixtures"})
	body := get(t, h, "/").Body.String()
	if strings.Contains(body, "20261203T000000-cccccc") {
		t.Error("index should skip runs from another suite")
	}
	if !strings.Contains(body, "20261201T000000-aaaaaa") {
		t.Error("index should include runs from the selected suite")
	}
}

func TestIndexQueryOverridesFilters(t *testing.T) {
	h := newTestHandler(newFake(), Options{})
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
	h := newTestHandler(newFake(), Options{})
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
	h := newTestHandler(newFake(), Options{})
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
	h := newTestHandler(newFake(), Options{})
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
	h := newTestHandler(newFake(), Options{})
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
	h := newTestHandler(newFake(), Options{})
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
	h := newTestHandler(newFake(), Options{})
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Host = "127.0.0.1:8080"
	req.AddCookie(&http.Cookie{Name: tokenCookie, Value: testToken})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST / = %d, want 405", rec.Code)
	}
}

func TestGuardRejectsForeignHost(t *testing.T) {
	h := newTestHandler(newFake(), Options{})
	req := httptest.NewRequest(http.MethodGet, "/api/runs", nil)
	req.Host = "evil.example"
	req.AddCookie(&http.Cookie{Name: tokenCookie, Value: testToken})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("GET with foreign Host = %d, want 403", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "20261203T000000-cccccc") {
		t.Error("foreign Host leaked run data")
	}
}

func TestGuardRejectsMissingOrWrongToken(t *testing.T) {
	h := newTestHandler(newFake(), Options{})
	for _, c := range []struct {
		name  string
		path  string
		token string
	}{
		{"missing", "/", ""},
		{"wrong query token", "/?token=nope", ""},
		{"wrong cookie", "/", "nope"},
	} {
		req := httptest.NewRequest(http.MethodGet, c.path, nil)
		req.Host = "127.0.0.1:8080"
		if c.token != "" {
			req.AddCookie(&http.Cookie{Name: tokenCookie, Value: c.token})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status = %d, want 401", c.name, rec.Code)
		}
	}
}

func TestGuardQueryTokenWorksAndSetsCookie(t *testing.T) {
	h := newTestHandler(newFake(), Options{})
	req := httptest.NewRequest(http.MethodGet, "/?token="+testToken, nil)
	req.Host = "127.0.0.1:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET with the session token = %d, want 200", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != tokenCookie || cookies[0].Value != testToken || !cookies[0].HttpOnly {
		t.Errorf("cookies = %v, want one HttpOnly %s session cookie", cookies, tokenCookie)
	}
}

func TestGuardRejectsCrossSiteBrowserRequest(t *testing.T) {
	h := newTestHandler(newFake(), Options{})
	req := httptest.NewRequest(http.MethodGet, "/?token="+testToken, nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site GET = %d, want 403", rec.Code)
	}
}

func TestHugeLimitIsClamped(t *testing.T) {
	h := &handler{runs: newFake(), opts: Options{Limit: 20}}
	req := httptest.NewRequest(http.MethodGet, "/?limit=100000000", nil)
	opts, err := h.options(req)
	if err != nil {
		t.Fatalf("options: %v", err)
	}
	if opts.Limit != maxLimit {
		t.Errorf("limit = %d, want it clamped to %d", opts.Limit, maxLimit)
	}
	results, err := h.recent(context.Background(), opts)
	if err != nil {
		t.Fatalf("recent: %v", err)
	}
	if len(results) != 3 {
		t.Errorf("recent returned %d runs, want the 3 stored runs", len(results))
	}
}

func TestComparePage(t *testing.T) {
	h := newTestHandler(newFake(), Options{})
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
	h := newTestHandler(newFake(), Options{})
	body := get(t, h, "/compare").Body.String()
	for _, want := range []string{"20261203T000000-cccccc", "20261202T000000-bbbbbb"} {
		if !strings.Contains(body, want) {
			t.Errorf("default compare page missing %q", want)
		}
	}
}

func TestMatrixPage(t *testing.T) {
	h := newTestHandler(newFake(), Options{})
	rec := get(t, h, "/matrix?run=20261202T000000-bbbbbb")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET matrix = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Task × profile matrix", "20261202T000000-bbbbbb", "fixtures",
		"go-empty-input", "ts-deep-merge",
		"deepseek-100m", "iceman",
		"1/1 (100%)", "0/1 (0%)", "1/2 (50%)",
		"cell-good", "cell-bad", "cell-mid", "cell-none",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("matrix page missing %q", want)
		}
	}
	// Profiles form sorted columns: deepseek-100m before iceman.
	if strings.Index(body, "deepseek-100m") > strings.Index(body, "iceman") {
		t.Error("matrix profiles should be sorted")
	}
	// Tasks form sorted rows: go-empty-input before ts-deep-merge.
	if strings.Index(body, "go-empty-input") > strings.Index(body, "ts-deep-merge") {
		t.Error("matrix tasks should be sorted")
	}

	if rec := get(t, h, "/matrix?run=missing"); rec.Code != http.StatusNotFound {
		t.Errorf("GET matrix with a missing run = %d, want 404", rec.Code)
	}
}

func TestMatrixPageDefaultsToNewestRun(t *testing.T) {
	h := newTestHandler(newFake(), Options{})
	body := get(t, h, "/matrix").Body.String()
	if !strings.Contains(body, "20261203T000000-cccccc") {
		t.Errorf("default matrix should show the newest run, got:\n%s", body)
	}
	if !strings.Contains(body, "0/1 (0%)") {
		t.Error("default matrix should show the newest run's cell")
	}

	// The suite filter picks the newest matching run.
	body = get(t, h, "/matrix?suite=fixtures").Body.String()
	if !strings.Contains(body, "20261202T000000-bbbbbb") {
		t.Error("suite-filtered matrix should show the newest fixtures run")
	}

	empty := newTestHandler(&fakeRuns{}, Options{})
	if rec := get(t, empty, "/matrix"); !strings.Contains(rec.Body.String(), "No runs recorded yet.") {
		t.Error("matrix with no runs should say so")
	}
}

// newBaselineFake builds two fixtures runs with enough trials for a verdict:
// the baseline passed 3/3, the current run passed 2/3 on the same cell
// (a whole-trial loss) and adds a cell the baseline never had.
func newBaselineFake() *fakeRuns {
	f := &fakeRuns{
		results: map[string]model.RunResult{},
		spans:   map[string][]model.Span{},
		baselines: map[string]store.Baseline{
			"fixtures": {
				RunID: "20261201T000000-aaaaaa",
				Cells: []model.CellScore{
					{TaskID: "go-empty-input", Profile: "deepseek-100m", Passed: 3, Ran: 3, PassRate: 1},
				},
			},
		},
	}
	passed := model.Trial{TaskID: "go-empty-input", Profile: "deepseek-100m", Outcome: model.Passed}
	failed := model.Trial{TaskID: "go-empty-input", Profile: "deepseek-100m", Outcome: model.Failed}
	newCell := model.Trial{TaskID: "ts-deep-merge", Profile: "deepseek-100m", Outcome: model.Passed}
	for _, r := range []struct {
		id     string
		trials []model.Trial
	}{
		{"20261201T000000-aaaaaa", []model.Trial{passed, passed, passed}},
		{"20261202T000000-bbbbbb", []model.Trial{passed, passed, failed, newCell, newCell, newCell}},
	} {
		f.ids = append(f.ids, r.id)
		f.results[r.id] = model.RunResult{
			Manifest: model.RunManifest{ID: r.id, Suite: "fixtures", Status: model.RunCompleted},
			Trials:   r.trials,
		}
	}
	return f
}

func TestBaselinePageShowsRegressionAgainstStoredBaseline(t *testing.T) {
	h := newTestHandler(newBaselineFake(), Options{})
	rec := get(t, h, "/baseline?suite=fixtures")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET baseline = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Baseline regressions", "20261202T000000-bbbbbb", "20261201T000000-aaaaaa",
		"go-empty-input", "deepseek-100m", "3/3 (100%)", "2/3 (67%)",
		"regressed", "1 regressed", "cell-bad",
		"ts-deep-merge", "no-baseline",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("baseline page missing %q\n---\n%s", want, body)
		}
	}

	// With no suite, the newest run's suite is used.
	body = get(t, h, "/baseline").Body.String()
	if !strings.Contains(body, "regressed") {
		t.Error("default baseline page should compare the newest run's suite")
	}
}

func TestBaselinePageWithoutBaselineOrRuns(t *testing.T) {
	h := newTestHandler(newFake(), Options{})
	body := get(t, h, "/baseline?suite=fixtures").Body.String()
	if !strings.Contains(body, "No baseline set for suite") {
		t.Errorf("baseline page should say when no baseline is set:\n%s", body)
	}
	if body := get(t, h, "/baseline?suite=nope").Body.String(); !strings.Contains(body, "No runs match.") {
		t.Error("baseline page for an unknown suite should say no runs match")
	}
	empty := newTestHandler(&fakeRuns{}, Options{})
	if rec := get(t, empty, "/baseline"); !strings.Contains(rec.Body.String(), "No runs recorded yet.") {
		t.Error("baseline with no runs should say so")
	}
}

func newTrendFake() *fakeRuns {
	f := &fakeRuns{results: map[string]model.RunResult{}, spans: map[string][]model.Span{}}
	pass := func(task, profile string) model.Trial {
		return model.Trial{TaskID: task, Profile: profile, Outcome: model.Passed}
	}
	fail := func(task, profile string) model.Trial {
		return model.Trial{TaskID: task, Profile: profile, Outcome: model.Failed}
	}
	goDeep := "deepseek-100m"
	for _, r := range []struct {
		id     string
		trials []model.Trial
	}{
		{"20261201T000000-aaaaaa", []model.Trial{pass("go-empty-input", goDeep), pass("go-empty-input", goDeep), fail("go-empty-input", goDeep)}},
		{"20261202T000000-bbbbbb", []model.Trial{pass("go-empty-input", goDeep), pass("go-empty-input", goDeep), pass("go-empty-input", goDeep)}},
		{"20261203T000000-cccccc", []model.Trial{pass("go-empty-input", goDeep), fail("go-empty-input", goDeep), fail("ts-deep-merge", "iceman")}},
	} {
		f.ids = append(f.ids, r.id)
		f.results[r.id] = model.RunResult{
			Manifest: model.RunManifest{ID: r.id, Suite: "fixtures", Status: model.RunCompleted},
			Trials:   r.trials,
		}
	}
	return f
}

func TestTrendsPageShowsCellHistory(t *testing.T) {
	h := newTestHandler(newTrendFake(), Options{})
	rec := get(t, h, "/trends?suite=fixtures")
	if rec.Code != http.StatusOK {
		t.Fatalf("trends status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, s := range []string{
		"Gauntlet trends: fixtures",
		"go-empty-input", "deepseek-100m",
		"67% → 100% → 50%", // oldest first
		"1/2 (50%)",        // latest for go-empty-input/deepseek-100m
		"- → - → 0%",       // ts-deep-merge/iceman appears only in the newest run
		"0/1 (0%)",
	} {
		if !strings.Contains(body, s) {
			t.Errorf("trends page missing %q\n---\n%s", s, body)
		}
	}
	// Oldest run must be listed before the newest in the axis line.
	if strings.Index(body, "20261201T000000-aaaaaa") > strings.Index(body, "20261203T000000-cccccc") {
		t.Error("trends axis should be oldest first")
	}

	// No suite: follow the newest run's suite.
	if body := get(t, h, "/trends").Body.String(); !strings.Contains(body, "67% → 100% → 50%") {
		t.Error("bare /trends should default to the newest run's suite")
	}
	// A bad limit is a client error, like on the index.
	if rec := get(t, h, "/trends?limit=0"); rec.Code != http.StatusBadRequest {
		t.Errorf("trends?limit=0 status = %d, want 400", rec.Code)
	}
}

func TestTrendsPageWithoutRuns(t *testing.T) {
	h := newTestHandler(newTrendFake(), Options{})
	if body := get(t, h, "/trends?suite=nope").Body.String(); !strings.Contains(body, "No runs match.") {
		t.Error("trends for an unknown suite should say no runs match")
	}
	empty := newTestHandler(&fakeRuns{}, Options{})
	if body := get(t, empty, "/trends").Body.String(); !strings.Contains(body, "No runs recorded yet.") {
		t.Error("trends with no runs should say so")
	}
}
