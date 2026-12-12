package report

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

func testManifest(id string, ws model.WorkspaceKind, sb model.SandboxKind) model.RunManifest {
	return model.RunManifest{
		ID:        id,
		Suite:     "smoke",
		Status:    model.RunCompleted,
		Workspace: ws,
		Sandbox:   sb,
		Trials:    3,
		Parallel:  2,
		StartedAt: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
	}
}

// sampleResult is a normal run: one cell, 2 of 3 trials passed, known cost.
func sampleResult() model.RunResult {
	cost := 0.05
	return model.RunResult{
		Manifest: testManifest("run-20261204-1", model.WorkspaceAntakarsa, model.SandboxAgentbox),
		Cells: []model.CellScore{{
			TaskID:       "fix-parser",
			Profile:      "opencode-a",
			Passed:       2,
			Failed:       1,
			Ran:          3,
			PassRate:     2.0 / 3.0,
			IntervalLow:  0.20,
			IntervalHigh: 0.94,
			MeanDuration: 3 * time.Second,
			MeanCostUSD:  &cost,
			Diff:         model.Diff{Files: 2},
			Violations:   1,
		}},
		Trials: []model.Trial{
			{TaskID: "fix-parser", Profile: "opencode-a", Outcome: model.Passed, Steps: []model.StepRun{{Name: "setup", Duration: 500 * time.Millisecond}, {Name: "agent", Duration: 2 * time.Second}}},
			{TaskID: "fix-parser", Profile: "opencode-a", Outcome: model.Passed, Steps: []model.StepRun{{Name: "agent", Duration: 4 * time.Second}}},
			{TaskID: "fix-parser", Profile: "opencode-a", Outcome: model.Failed, Steps: []model.StepRun{{Name: "agent", Duration: 3 * time.Second}}},
		},
	}
}

func TestRenderNormalCell(t *testing.T) {
	out, err := Render(sampleResult())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	want := []string{
		"run:       run-20261204-1",
		"suite:     smoke",
		"status:    completed",
		"workspace: antakarsa  sandbox: agentbox",
		"trials:    3  parallel: 2",
		"started:   2026-12-04T10:00:00Z",
		"TASK", "PROFILE", "PASS", "RATE", "95% CI", "NOT_RUN", "AGENT", "COST", "DIFF", "VIOL",
		"2/3",
		"67%",
		"[20%, 94%]",
		"$0.05",
		"3s", // mean of 2s, 4s, 3s
		"passed 2, failed 1",
	}
	for _, s := range want {
		if !strings.Contains(out, s) {
			t.Errorf("Render output missing %q\n---\n%s", s, out)
		}
	}
}

func TestRenderShowsSandboxNetWhenRecorded(t *testing.T) {
	res := sampleResult()
	res.Manifest.SandboxNet = model.SandboxNetProxy

	out, err := Render(res)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(out, "workspace: antakarsa  sandbox: agentbox  sandbox-net: proxy") {
		t.Errorf("Render header missing sandbox-net:\n%s", out)
	}
	md, err := Markdown(res)
	if err != nil {
		t.Fatalf("Markdown: %v", err)
	}
	if !strings.Contains(md, "- workspace: antakarsa  sandbox: agentbox  sandbox-net: proxy") {
		t.Errorf("Markdown header missing sandbox-net:\n%s", md)
	}

	// Without a recorded mode the header keeps its previous exact shape.
	res.Manifest.SandboxNet = ""
	out, _ = Render(res)
	if strings.Contains(out, "sandbox-net") {
		t.Errorf("Render showed sandbox-net with none recorded:\n%s", out)
	}
}

// A recorded budget appears beside the network mode, in the same units the run
// option used, and its absence leaves the header untouched.
func TestRenderShowsSandboxMemoryWhenRecorded(t *testing.T) {
	res := sampleResult()
	res.Manifest.SandboxNet = model.SandboxNetProxy
	res.Manifest.SandboxMemoryBytes = 48 << 30

	out, err := Render(res)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(out, "sandbox-net: proxy  sandbox-memory: 48GiB") {
		t.Errorf("Render header missing sandbox-memory:\n%s", out)
	}
	md, err := Markdown(res)
	if err != nil {
		t.Fatalf("Markdown: %v", err)
	}
	if !strings.Contains(md, "sandbox-memory: 48GiB") {
		t.Errorf("Markdown header missing sandbox-memory:\n%s", md)
	}

	res.Manifest.SandboxMemoryBytes = 0
	out, _ = Render(res)
	if strings.Contains(out, "sandbox-memory") {
		t.Errorf("Render showed a budget with none recorded:\n%s", out)
	}
}

// The trace-export outcome is a recorded fact of the run: when recorded it
// appears in every report header; when absent (a manifest predating the
// field) the headers keep their exact previous shape.
func TestRenderShowsTraceExportWhenRecorded(t *testing.T) {
	for _, kind := range []model.TraceExportKind{model.TraceExportOK, model.TraceExportFailed, model.TraceExportDisabled} {
		res := sampleResult()
		res.Manifest.TraceExport = kind

		out, err := Render(res)
		if err != nil {
			t.Fatalf("Render(%s): %v", kind, err)
		}
		if !strings.Contains(out, "trace-export: "+string(kind)) {
			t.Errorf("Render header missing trace-export %s:\n%s", kind, out)
		}
		md, err := Markdown(res)
		if err != nil {
			t.Fatalf("Markdown(%s): %v", kind, err)
		}
		if !strings.Contains(md, "trace-export: "+string(kind)) {
			t.Errorf("Markdown header missing trace-export %s:\n%s", kind, md)
		}
		html, err := HTML(res)
		if err != nil {
			t.Fatalf("HTML(%s): %v", kind, err)
		}
		if !strings.Contains(html, "trace-export: "+string(kind)) {
			t.Errorf("HTML header missing trace-export %s", kind)
		}
	}

	res := sampleResult()
	out, _ := Render(res)
	if strings.Contains(out, "trace-export") {
		t.Errorf("Render showed trace-export with none recorded:\n%s", out)
	}
	md, _ := Markdown(res)
	if strings.Contains(md, "trace-export") {
		t.Errorf("Markdown showed trace-export with none recorded:\n%s", md)
	}
	html, _ := HTML(res)
	if strings.Contains(html, "trace-export") {
		t.Errorf("HTML showed trace-export with none recorded")
	}
}

func TestRenderAllNotRunCell(t *testing.T) {
	res := model.RunResult{
		Manifest: testManifest("run-empty", model.WorkspaceAntakarsa, model.SandboxAgentbox),
		Cells: []model.CellScore{{
			TaskID:       "ghost",
			Profile:      "opencode-a",
			NotRun:       3,
			Ran:          0,
			Insufficient: true,
		}},
		Trials: []model.Trial{
			{TaskID: "ghost", Profile: "opencode-a", Outcome: model.NotRun},
			{TaskID: "ghost", Profile: "opencode-a", Outcome: model.NotRun},
			{TaskID: "ghost", Profile: "opencode-a", Outcome: model.NotRun},
		},
	}

	out, err := Render(res)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	if strings.Contains(out, "0%") {
		t.Errorf("all-not_run cell rendered a 0%% rate\n---\n%s", out)
	}
	for _, s := range []string{"0/0", "n/a", "insufficient trials", "not_run 3"} {
		if !strings.Contains(out, s) {
			t.Errorf("Render output missing %q\n---\n%s", s, out)
		}
	}
}

func TestRenderNilCostAndAgent(t *testing.T) {
	res := model.RunResult{
		Manifest: testManifest("run-nocost", model.WorkspaceAntakarsa, model.SandboxAgentbox),
		Cells: []model.CellScore{{
			TaskID:       "t",
			Profile:      "p",
			Passed:       1,
			Ran:          1,
			PassRate:     1,
			IntervalLow:  0.20,
			IntervalHigh: 1,
			MeanCostUSD:  nil,
		}},
		Trials: []model.Trial{{
			TaskID: "t", Profile: "p", Outcome: model.Passed,
			Steps: []model.StepRun{{Name: "agent", Duration: time.Second}},
		}},
	}

	out, err := Render(res)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(out, "1/1") || !strings.Contains(out, "100%") {
		t.Errorf("missing pass rate\n---\n%s", out)
	}
	if !strings.Contains(out, "n/a") {
		t.Errorf("nil cost should render n/a\n---\n%s", out)
	}
	if strings.Contains(out, "$") {
		t.Errorf("nil cost must not render a dollar amount\n---\n%s", out)
	}
}

func TestCellNotRunIsVisible(t *testing.T) {
	res := sampleResult()
	c := &res.Cells[0]
	c.Passed, c.Failed, c.Ran, c.NotRun = 3, 0, 3, 2
	c.PassRate, c.IntervalLow, c.IntervalHigh = 1, 0.31, 1

	out, err := Render(res)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(out, "NOT_RUN") || !strings.Contains(out, "3/3") {
		t.Errorf("per-cell not_run is not visible\n---\n%s", out)
	}

	md, err := Markdown(res)
	if err != nil {
		t.Fatalf("Markdown: %v", err)
	}
	// N is 3, NOT_RUN is 2: both must appear in the row, not just in the run
	// wide outcome line.
	if !strings.Contains(md, "| 3 | 2 |") {
		t.Errorf("Markdown row hides the cell's not_run count\n---\n%s", md)
	}
}

func TestRenderDegradedHeader(t *testing.T) {
	res := sampleResult()
	res.Manifest.Workspace = model.WorkspaceGitWorktree
	res.Manifest.Sandbox = model.SandboxNone

	out, err := Render(res)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(out, "workspace: git-worktree  sandbox: none") {
		t.Errorf("degraded provider not visible in terminal header\n---\n%s", out)
	}

	md, err := Markdown(res)
	if err != nil {
		t.Fatalf("Markdown: %v", err)
	}
	if !strings.Contains(md, "workspace: git-worktree  sandbox: none") {
		t.Errorf("degraded provider not visible in Markdown header\n---\n%s", md)
	}
}

func TestRenderDeterministic(t *testing.T) {
	res := sampleResult()

	first, err := Render(res)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	second, err := Render(res)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if first != second {
		t.Errorf("Render is not deterministic\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}

	mdFirst, err := Markdown(res)
	if err != nil {
		t.Fatalf("Markdown: %v", err)
	}
	mdSecond, err := Markdown(res)
	if err != nil {
		t.Fatalf("Markdown: %v", err)
	}
	if mdFirst != mdSecond {
		t.Errorf("Markdown is not deterministic")
	}
}

func TestMarkdownOutcomeBreakdown(t *testing.T) {
	res := sampleResult()
	md, err := Markdown(res)
	if err != nil {
		t.Fatalf("Markdown: %v", err)
	}

	want := []string{
		"# Gauntlet report: run-20261204-1",
		"## Cells",
		"| TASK | PROFILE |",
		"2/3",
		"67%",
		"## Outcomes",
		"| passed | 2 |",
		"| failed | 1 |",
		"| timeout | 0 |",
		"| budget_exceeded | 0 |",
		"| tampered | 0 |",
		"| not_run | 0 |",
		"Pass rate excludes `not_run`",
	}
	for _, s := range want {
		if !strings.Contains(md, s) {
			t.Errorf("Markdown output missing %q\n---\n%s", s, md)
		}
	}
}

func TestMarkdownNotRunCounted(t *testing.T) {
	res := model.RunResult{
		Manifest: testManifest("run-notrun", model.WorkspaceGitWorktree, model.SandboxNone),
		Cells: []model.CellScore{{
			TaskID:       "ghost",
			Profile:      "p",
			NotRun:       3,
			Ran:          0,
			Insufficient: true,
		}},
		Trials: []model.Trial{
			{TaskID: "ghost", Profile: "p", Outcome: model.NotRun},
			{TaskID: "ghost", Profile: "p", Outcome: model.NotRun},
			{TaskID: "ghost", Profile: "p", Outcome: model.NotRun},
		},
	}

	md, err := Markdown(res)
	if err != nil {
		t.Fatalf("Markdown: %v", err)
	}
	if !strings.Contains(md, "| not_run | 3 |") {
		t.Errorf("Markdown outcome breakdown did not count not_run\n---\n%s", md)
	}
	if !strings.Contains(md, "insufficient trials") {
		t.Errorf("insufficient cell should say insufficient trials\n---\n%s", md)
	}
}

// JSON is the machine-readable report: it round-trips every scored field and
// never leaks the local trace ID, which the store replaces with the run ID.
func TestJSONRoundTripsTheResult(t *testing.T) {
	res := sampleResult()
	res.TraceID = "4bf92f3577b34da6a3ce929d0e0e4736"

	out, err := JSON(res)
	if err != nil {
		t.Fatalf("JSON: %v", err)
	}
	if !strings.HasSuffix(out, "\n") {
		t.Error("JSON output should end with a newline")
	}
	if strings.Contains(out, res.TraceID) {
		t.Errorf("JSON leaked the local trace ID\n---\n%s", out)
	}

	var got model.RunResult
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("JSON output is not valid JSON: %v\n---\n%s", err, out)
	}
	if got.Manifest.ID != res.Manifest.ID || got.Manifest.Suite != res.Manifest.Suite {
		t.Errorf("manifest did not round-trip: %+v", got.Manifest)
	}
	if len(got.Cells) != len(res.Cells) || got.Cells[0].TaskID != res.Cells[0].TaskID {
		t.Fatalf("cells did not round-trip: %+v", got.Cells)
	}
	if got.Cells[0].PassRate != res.Cells[0].PassRate || got.Cells[0].MeanCostUSD == nil || *got.Cells[0].MeanCostUSD != *res.Cells[0].MeanCostUSD {
		t.Errorf("scored fields did not round-trip: %+v", got.Cells[0])
	}
	if len(got.Trials) != len(res.Trials) {
		t.Errorf("trials did not round-trip: got %d, want %d", len(got.Trials), len(res.Trials))
	}
}

func TestEmptyResultDoesNotPanic(t *testing.T) {
	var res model.RunResult

	out, err := Render(res)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(out, "(no cells)") {
		t.Errorf("empty Render should mark no cells\n---\n%s", out)
	}

	md, err := Markdown(res)
	if err != nil {
		t.Fatalf("Markdown: %v", err)
	}
	if !strings.Contains(md, "_No cells._") {
		t.Errorf("empty Markdown should mark no cells\n---\n%s", md)
	}
	if !strings.Contains(md, "| total | 0 |") {
		t.Errorf("empty Markdown should total zero\n---\n%s", md)
	}
}
func TestIncompleteRunIsFlagged(t *testing.T) {
	res := sampleResult()
	res.Manifest.Status = model.RunIncomplete

	out, err := Render(res)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(out, "run is incomplete; results may be incomplete") {
		t.Errorf("Render should flag an incomplete run\n---\n%s", out)
	}

	md, err := Markdown(res)
	if err != nil {
		t.Fatalf("Markdown: %v", err)
	}
	if !strings.Contains(md, "warning: run is incomplete") {
		t.Errorf("Markdown should flag an incomplete run\n---\n%s", md)
	}
}

// HTML is the static page: it carries the same table facts and escapes every
// free-form value, since task ids and profile names come from YAML.
func TestHTMLRendersCellsAndEscapes(t *testing.T) {
	res := sampleResult()
	res.Cells[0].TaskID = `x<y>&"z"`
	res.Cells[0].Profile = `<script>alert(1)</script>`

	out, err := HTML(res)
	if err != nil {
		t.Fatalf("HTML: %v", err)
	}
	for _, s := range []string{"<!doctype html>", "</html>", "run-20261204-1", "smoke", "completed", "antakarsa", "agentbox", "2/3", "67%", "[20%, 94%]", "$0.05", "3s"} {
		if !strings.Contains(out, s) {
			t.Errorf("HTML output missing %q\n---\n%s", s, out)
		}
	}
	if !strings.Contains(out, "x&lt;y&gt;&amp;") {
		t.Errorf("task id was not escaped\n---\n%s", out)
	}
	if strings.Contains(out, "<script>alert(1)</script>") {
		t.Errorf("profile was not escaped\n---\n%s", out)
	}
}

func TestHTMLDeterministicAndEmpty(t *testing.T) {
	var empty model.RunResult
	out, err := HTML(empty)
	if err != nil {
		t.Fatalf("HTML: %v", err)
	}
	if !strings.Contains(out, "No cells.") || !strings.Contains(out, "unknown") {
		t.Errorf("empty HTML should mark no cells and unknown facts\n---\n%s", out)
	}

	res := sampleResult()
	first, err := HTML(res)
	if err != nil {
		t.Fatalf("HTML: %v", err)
	}
	second, err := HTML(res)
	if err != nil {
		t.Fatalf("HTML: %v", err)
	}
	if first != second {
		t.Error("HTML is not deterministic")
	}
}

// HTMLRuns is the results page: one index entry and one anchored section per
// run, in the order given.
func TestHTMLRunsStitchesSections(t *testing.T) {
	first := sampleResult()
	second := sampleResult()
	second.Manifest.ID = "run-20261205-2"
	second.Manifest.Suite = "public"

	out, err := HTMLRuns([]model.RunResult{first, second})
	if err != nil {
		t.Fatalf("HTMLRuns: %v", err)
	}
	for _, s := range []string{"Gauntlet results", "2 run(s)", `href="#run-20261204-1"`, `href="#run-20261205-2"`, `id="run-20261204-1"`, `id="run-20261205-2"`, "public", "</html>"} {
		if !strings.Contains(out, s) {
			t.Errorf("HTMLRuns output missing %q\n---\n%s", s, out)
		}
	}
	if n := strings.Count(out, "<section"); n != 2 {
		t.Errorf("want 2 sections, got %d", n)
	}

	empty, err := HTMLRuns(nil)
	if err != nil {
		t.Fatalf("HTMLRuns: %v", err)
	}
	if !strings.Contains(empty, "0 run(s)") {
		t.Errorf("empty results page should say 0 runs\n---\n%s", empty)
	}
}
