// Package report renders a finished run as a terminal table and as Markdown,
// JSON and HTML artifacts. Rendering is pure: it reads only the RunResult it is
// given, with no file IO, clock or database access, so the same result always
// renders the same text.
//
// PassRate, IntervalLow and IntervalHigh are treated as fractions in [0, 1],
// matching the CellScore fields. Degradation is never collapsed: the workspace
// and sandbox kinds are always both shown in the header, so a fallback checkout
// or an unconfined agent stays visible.
package report

import (
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

// Render returns the terminal report: a header, the per-cell table and an
// outcome summary.
func Render(res model.RunResult) (string, error) {
	var b strings.Builder
	writeTextHeader(&b, res.Manifest)
	b.WriteString("\n")
	writeCellTable(&b, res)
	b.WriteString("\n")
	writeOutcomeSummary(&b, res)
	return b.String(), nil
}

// JSON returns the machine-readable report: the aggregated run result as
// indented JSON, for dashboards, the MCP server and the future results page.
// The same fields that back the terminal table are exposed, minus the local
// trace ID, which is not persisted.
func JSON(res model.RunResult) (string, error) {
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b) + "\n", nil
}

// HTML returns the static HTML report: the same header facts, cell table and
// outcome breakdown as the other formats, as one self-contained page with
// inline styling and no scripts, for the future results page.
func HTML(res model.RunResult) (string, error) {
	var b strings.Builder
	if err := htmlReport.Execute(&b, newHTMLView(res)); err != nil {
		return "", err
	}
	return b.String(), nil
}

// HTMLRuns returns one static HTML page stitched from several runs, newest
// first: a linked index plus a section per run, for the public results page.
func HTMLRuns(results []model.RunResult) (string, error) {
	views := make([]htmlView, 0, len(results))
	for _, res := range results {
		views = append(views, newHTMLView(res))
	}
	var b strings.Builder
	if err := htmlResults.Execute(&b, views); err != nil {
		return "", err
	}
	return b.String(), nil
}

// Markdown returns the Markdown report: the same header facts, the cell table,
// and a per-outcome breakdown that always states how not_run is treated.
func Markdown(res model.RunResult) (string, error) {
	var b strings.Builder

	fmt.Fprintf(&b, "# Gauntlet report: %s\n\n", orDash(res.Manifest.ID))
	writeMarkdownHeader(&b, res.Manifest)
	b.WriteString("\n## Cells\n\n")
	writeMarkdownTable(&b, res)
	b.WriteString("\n## Outcomes\n\n")
	writeMarkdownOutcomes(&b, res)
	return b.String(), nil
}

func writeTextHeader(b *strings.Builder, m model.RunManifest) {
	fmt.Fprintf(b, "run:       %s\n", orDash(m.ID))
	fmt.Fprintf(b, "suite:     %s\n", orDash(m.Suite))
	fmt.Fprintf(b, "status:    %s\n", orDash(string(m.Status)))
	fmt.Fprintf(b, "workspace: %s  sandbox: %s%s%s\n", kindOrUnknown(string(m.Workspace)), kindOrUnknown(string(m.Sandbox)), sandboxNetSuffix(m), traceExportSuffix(m))
	fmt.Fprintf(b, "trials:    %d  parallel: %d\n", m.Trials, m.Parallel)
	fmt.Fprintf(b, "started:   %s\n", formatTime(m.StartedAt))
	if m.Status != "" && m.Status != model.RunCompleted {
		fmt.Fprintf(b, "warning:   run is %s; results may be incomplete\n", m.Status)
	}
}

func writeMarkdownHeader(b *strings.Builder, m model.RunManifest) {
	fmt.Fprintf(b, "- run: %s\n", orDash(m.ID))
	fmt.Fprintf(b, "- suite: %s\n", orDash(m.Suite))
	fmt.Fprintf(b, "- status: %s\n", orDash(string(m.Status)))
	fmt.Fprintf(b, "- workspace: %s  sandbox: %s%s%s\n", kindOrUnknown(string(m.Workspace)), kindOrUnknown(string(m.Sandbox)), sandboxNetSuffix(m), traceExportSuffix(m))
	fmt.Fprintf(b, "- trials: %d  parallel: %d\n", m.Trials, m.Parallel)
	fmt.Fprintf(b, "- started: %s\n", formatTime(m.StartedAt))
	if m.Status != "" && m.Status != model.RunCompleted {
		fmt.Fprintf(b, "\n> warning: run is %s; results may be incomplete\n", m.Status)
	}
}

func writeCellTable(b *strings.Builder, res model.RunResult) {
	tw := tabwriter.NewWriter(b, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TASK\tPROFILE\tPASS\tRATE\t95% CI\tN\tNOT_RUN\tAGENT\tCOST\tDIFF\tVIOL")

	for _, c := range res.Cells {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\t%d\t%d\n",
			orDash(c.TaskID),
			orDash(c.Profile),
			fmt.Sprintf("%d/%d", c.Passed, c.Ran),
			formatRate(c),
			formatCI(c),
			c.Ran,
			c.NotRun,
			formatMeanDuration(c.MeanDuration),
			formatCost(c.MeanCostUSD),
			c.Diff.Files,
			c.Violations,
		)
	}
	tw.Flush()

	if len(res.Cells) == 0 {
		b.WriteString("(no cells)\n")
	}
}

func writeMarkdownTable(b *strings.Builder, res model.RunResult) {
	b.WriteString("| TASK | PROFILE | PASS | RATE | 95% CI | N | NOT_RUN | AGENT | COST | DIFF | VIOL |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")

	for _, c := range res.Cells {
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %d | %d | %s | %s | %d | %d |\n",
			mdEscape(orDash(c.TaskID)),
			mdEscape(orDash(c.Profile)),
			fmt.Sprintf("%d/%d", c.Passed, c.Ran),
			formatRate(c),
			formatCI(c),
			c.Ran,
			c.NotRun,
			formatMeanDuration(c.MeanDuration),
			formatCost(c.MeanCostUSD),
			c.Diff.Files,
			c.Violations,
		)
	}

	if len(res.Cells) == 0 {
		b.WriteString("\n_No cells._\n")
	}
}

func writeOutcomeSummary(b *strings.Builder, res model.RunResult) {
	c := countOutcomes(res)
	fmt.Fprintf(b, "outcomes: passed %d, failed %d, timeout %d, budget_exceeded %d, tampered %d, not_run %d",
		c.Passed, c.Failed, c.Timeout, c.BudgetExceeded, c.Tampered, c.NotRun)
	if c.Other > 0 {
		fmt.Fprintf(b, ", other %d", c.Other)
	}
	b.WriteString("\n")
	if c.NotRun > 0 {
		b.WriteString("not_run trials never started and are excluded from the pass rate.\n")
	}
}

func writeMarkdownOutcomes(b *strings.Builder, res model.RunResult) {
	c := countOutcomes(res)
	b.WriteString("| OUTCOME | COUNT |\n")
	b.WriteString("| --- | --- |\n")
	fmt.Fprintf(b, "| passed | %d |\n", c.Passed)
	fmt.Fprintf(b, "| failed | %d |\n", c.Failed)
	fmt.Fprintf(b, "| timeout | %d |\n", c.Timeout)
	fmt.Fprintf(b, "| budget_exceeded | %d |\n", c.BudgetExceeded)
	fmt.Fprintf(b, "| tampered | %d |\n", c.Tampered)
	fmt.Fprintf(b, "| not_run | %d |\n", c.NotRun)
	if c.Other > 0 {
		fmt.Fprintf(b, "| other | %d |\n", c.Other)
	}
	fmt.Fprintf(b, "| total | %d |\n", c.total())
	b.WriteString("\nPass rate excludes `not_run` trials: a trial that never started because provisioning failed is counted above but not scored.\n")
}

type outcomeCounts struct {
	Passed         int
	Failed         int
	Timeout        int
	BudgetExceeded int
	Tampered       int
	NotRun         int
	Other          int
}

func (c outcomeCounts) total() int {
	return c.Passed + c.Failed + c.Timeout + c.BudgetExceeded + c.Tampered + c.NotRun + c.Other
}

// countOutcomes prefers the scored cell aggregates, falling back to raw trials
// so a report still works when cells are absent. It never iterates a map, so
// the result is order independent.
func countOutcomes(res model.RunResult) outcomeCounts {
	var c outcomeCounts
	if len(res.Cells) > 0 {
		for _, cell := range res.Cells {
			c.Passed += cell.Passed
			c.Failed += cell.Failed
			c.Timeout += cell.Timeout
			c.BudgetExceeded += cell.BudgetExceeded
			c.Tampered += cell.Tampered
			c.NotRun += cell.NotRun
			c.Other += cell.Other
		}
		return c
	}

	for _, t := range res.Trials {
		switch t.Outcome {
		case model.Passed:
			c.Passed++
		case model.Failed:
			c.Failed++
		case model.Timeout:
			c.Timeout++
		case model.BudgetExceeded:
			c.BudgetExceeded++
		case model.Tampered:
			c.Tampered++
		case model.NotRun:
			c.NotRun++
		default:
			c.Other++
		}
	}
	return c
}

func formatRate(c model.CellScore) string {
	if c.Ran == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%d%%", pct(c.PassRate))
}

func formatCI(c model.CellScore) string {
	if c.Insufficient {
		return "insufficient trials"
	}
	if c.Ran == 0 {
		return "n/a"
	}
	return fmt.Sprintf("[%d%%, %d%%]", pct(c.IntervalLow), pct(c.IntervalHigh))
}

// formatMeanDuration renders a cell's mean agent time. Zero means no trial
// recorded an agent step, which is unknown, not instant.
func formatMeanDuration(d time.Duration) string {
	if d <= 0 {
		return "n/a"
	}
	return d.Round(time.Millisecond).String()
}

func formatCost(p *float64) string {
	if p == nil {
		return "n/a"
	}
	return fmt.Sprintf("$%.2f", *p)
}

func pct(v float64) int {
	return int(math.Round(v * 100))
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return t.Format(time.RFC3339)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// traceExportSuffix extends the header line only when a trace-export
// outcome was recorded, so reports of older runs keep their exact shape.
func traceExportSuffix(m model.RunManifest) string {
	if m.TraceExport == "" {
		return ""
	}
	return "  trace-export: " + string(m.TraceExport)
}

// sandboxNetSuffix extends the header line only when a network mode was
// recorded, so reports of older or unconfined runs keep their exact shape.
func sandboxNetSuffix(m model.RunManifest) string {
	suffix := ""
	if m.SandboxNet != "" {
		suffix += "  sandbox-net: " + string(m.SandboxNet)
	}
	if m.SandboxMemoryBytes > 0 {
		suffix += "  sandbox-memory: " + model.FormatBytes(m.SandboxMemoryBytes)
	}
	return suffix
}

func kindOrUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func mdEscape(s string) string {
	return strings.ReplaceAll(s, "|", `\|`)
}

// htmlStyle is shared by the single-run report and the multi-run results page.
const htmlStyle = `:root { color-scheme: light dark; }
body { font: 15px/1.5 system-ui, -apple-system, "Segoe UI", sans-serif; margin: 2rem auto; max-width: 62rem; padding: 0 1rem; }
h1 { font-size: 1.4rem; margin: 0 0 .5rem; }
h2 { font-size: 1.05rem; margin: 2rem 0 .5rem; }
h3 { font-size: .95rem; margin: 1.25rem 0 .5rem; }
dl { display: grid; grid-template-columns: max-content 1fr; gap: .15rem 1rem; margin: 0; }
dt { color: #767676; }
dd { margin: 0; }
table { border-collapse: collapse; width: 100%; }
th, td { padding: .35rem .6rem; border-bottom: 1px solid #8883; text-align: left; vertical-align: top; }
th { font-size: .78rem; text-transform: uppercase; letter-spacing: .04em; color: #767676; font-weight: 600; }
td.num { text-align: right; font-variant-numeric: tabular-nums; }
.warn { margin: .75rem 0 0; padding: .5rem .75rem; border-left: 4px solid #b58900; background: #b589001a; }
.muted { color: #767676; }
nav ul { padding-left: 1.2rem; }
section { margin-top: 2.5rem; }`

// htmlReport is the static page. Every model value goes through the template,
// so html/template escapes task ids, profile names and statuses.
var htmlReport = template.Must(template.New("report").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Gauntlet report: {{.ID}}</title>
<style>
` + htmlStyle + `
</style>
</head>
<body>
<main>
<h1>Gauntlet report</h1>
<dl>
<dt>run</dt><dd>{{.ID}}</dd>
<dt>suite</dt><dd>{{.Suite}}</dd>
<dt>status</dt><dd>{{.Status}}</dd>
<dt>workspace</dt><dd>{{.Workspace}}</dd>
<dt>sandbox</dt><dd>{{.Sandbox}}</dd>
<dt>trials</dt><dd>{{.Trials}} (parallel {{.Parallel}})</dd>
<dt>started</dt><dd>{{.Started}}</dd>
</dl>
{{if .Warning}}<p class="warn">run is {{.Status}}; results may be incomplete</p>{{end}}
<h2>Cells</h2>
{{if .Cells}}<table>
<thead><tr><th>Task</th><th>Profile</th><th>Pass</th><th>Rate</th><th>95% CI</th><th>N</th><th>Not run</th><th>Agent</th><th>Cost</th><th>Diff</th><th>Viol</th></tr></thead>
<tbody>
{{range .Cells}}<tr><td>{{.Task}}</td><td>{{.Profile}}</td><td>{{.Pass}}</td><td>{{.Rate}}</td><td>{{.CI}}</td><td class="num">{{.N}}</td><td class="num">{{.NotRun}}</td><td>{{.Agent}}</td><td>{{.Cost}}</td><td class="num">{{.Diff}}</td><td class="num">{{.Viol}}</td></tr>
{{end}}</tbody>
</table>{{else}}<p class="muted">No cells.</p>{{end}}
<h2>Outcomes</h2>
<table>
<thead><tr><th>Outcome</th><th>Count</th></tr></thead>
<tbody>
{{range .Outcomes}}<tr><td>{{.Name}}</td><td class="num">{{.Count}}</td></tr>
{{end}}</tbody>
</table>
<p class="muted">Pass rate excludes <code>not_run</code> trials: a trial that never started is counted above but not scored.</p>
</main>
</body>
</html>
`))

// htmlResults stitches runs into one page; each section is anchor-linked from
// the index at the top.
var htmlResults = template.Must(template.New("results").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Gauntlet results</title>
<style>
` + htmlStyle + `
</style>
</head>
<body>
<main>
<h1>Gauntlet results</h1>
<p class="muted">{{len .}} run(s).</p>
{{if .}}<nav><ul>
{{range .}}<li><a href="#{{.ID}}">{{.ID}}</a> <span class="muted">{{.Suite}} · {{.Status}}</span></li>
{{end}}</ul></nav>{{end}}
{{range .}}
<section id="{{.ID}}">
<h2>run {{.ID}}</h2>
<dl>
<dt>suite</dt><dd>{{.Suite}}</dd>
<dt>status</dt><dd>{{.Status}}</dd>
<dt>workspace</dt><dd>{{.Workspace}}</dd>
<dt>sandbox</dt><dd>{{.Sandbox}}</dd>
<dt>trials</dt><dd>{{.Trials}} (parallel {{.Parallel}})</dd>
<dt>started</dt><dd>{{.Started}}</dd>
</dl>
{{if .Warning}}<p class="warn">run is {{.Status}}; results may be incomplete</p>{{end}}
<h3>Cells</h3>
{{if .Cells}}<table>
<thead><tr><th>Task</th><th>Profile</th><th>Pass</th><th>Rate</th><th>95% CI</th><th>N</th><th>Not run</th><th>Agent</th><th>Cost</th><th>Diff</th><th>Viol</th></tr></thead>
<tbody>
{{range .Cells}}<tr><td>{{.Task}}</td><td>{{.Profile}}</td><td>{{.Pass}}</td><td>{{.Rate}}</td><td>{{.CI}}</td><td class="num">{{.N}}</td><td class="num">{{.NotRun}}</td><td>{{.Agent}}</td><td>{{.Cost}}</td><td class="num">{{.Diff}}</td><td class="num">{{.Viol}}</td></tr>
{{end}}</tbody>
</table>{{else}}<p class="muted">No cells.</p>{{end}}
<h3>Outcomes</h3>
<table>
<thead><tr><th>Outcome</th><th>Count</th></tr></thead>
<tbody>
{{range .Outcomes}}<tr><td>{{.Name}}</td><td class="num">{{.Count}}</td></tr>
{{end}}</tbody>
</table>
</section>
{{end}}
</main>
</body>
</html>
`))

type htmlView struct {
	ID        string
	Suite     string
	Status    string
	Workspace string
	Sandbox   string
	Trials    int
	Parallel  int
	Started   string
	Warning   bool
	Cells     []htmlCell
	Outcomes  []htmlOutcome
}

type htmlCell struct {
	Task    string
	Profile string
	Pass    string
	Rate    string
	CI      string
	N       int
	NotRun  int
	Agent   string
	Cost    string
	Diff    int
	Viol    int
}

type htmlOutcome struct {
	Name  string
	Count int
}

func newHTMLView(res model.RunResult) htmlView {
	m := res.Manifest
	sandbox := kindOrUnknown(string(m.Sandbox))
	if m.SandboxNet != "" {
		sandbox += " (net: " + string(m.SandboxNet) + ")"
	}
	if m.SandboxMemoryBytes > 0 {
		sandbox += " (memory: " + model.FormatBytes(m.SandboxMemoryBytes) + ")"
	}
	if m.TraceExport != "" {
		sandbox += " (trace-export: " + string(m.TraceExport) + ")"
	}

	v := htmlView{
		ID:        orDash(m.ID),
		Suite:     orDash(m.Suite),
		Status:    orDash(string(m.Status)),
		Workspace: kindOrUnknown(string(m.Workspace)),
		Sandbox:   sandbox,
		Trials:    m.Trials,
		Parallel:  m.Parallel,
		Started:   formatTime(m.StartedAt),
		Warning:   m.Status != "" && m.Status != model.RunCompleted,
	}

	for _, c := range res.Cells {
		v.Cells = append(v.Cells, htmlCell{
			Task:    orDash(c.TaskID),
			Profile: orDash(c.Profile),
			Pass:    fmt.Sprintf("%d/%d", c.Passed, c.Ran),
			Rate:    formatRate(c),
			CI:      formatCI(c),
			N:       c.Ran,
			NotRun:  c.NotRun,
			Agent:   formatMeanDuration(c.MeanDuration),
			Cost:    formatCost(c.MeanCostUSD),
			Diff:    c.Diff.Files,
			Viol:    c.Violations,
		})
	}

	c := countOutcomes(res)
	v.Outcomes = []htmlOutcome{
		{"passed", c.Passed},
		{"failed", c.Failed},
		{"timeout", c.Timeout},
		{"budget_exceeded", c.BudgetExceeded},
		{"tampered", c.Tampered},
		{"not_run", c.NotRun},
	}
	if c.Other > 0 {
		v.Outcomes = append(v.Outcomes, htmlOutcome{"other", c.Other})
	}
	v.Outcomes = append(v.Outcomes, htmlOutcome{"total", c.total()})
	return v
}
