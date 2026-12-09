// Package report renders a finished run as a terminal table and a Markdown
// artifact. Rendering is pure: it reads only the RunResult it is given, with no
// file IO, clock or database access, so the same result always renders the same
// text.
//
// PassRate, IntervalLow and IntervalHigh are treated as fractions in [0, 1],
// matching the CellScore fields. Degradation is never collapsed: the workspace
// and sandbox kinds are always both shown in the header, so a fallback checkout
// or an unconfined agent stays visible.
package report

import (
	"encoding/json"
	"fmt"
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
	fmt.Fprintf(b, "workspace: %s  sandbox: %s%s\n", kindOrUnknown(string(m.Workspace)), kindOrUnknown(string(m.Sandbox)), sandboxNetSuffix(m))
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
	fmt.Fprintf(b, "- workspace: %s  sandbox: %s%s\n", kindOrUnknown(string(m.Workspace)), kindOrUnknown(string(m.Sandbox)), sandboxNetSuffix(m))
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
