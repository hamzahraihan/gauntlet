package compare

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

// Render returns the terminal comparison: both run ids, drift warnings, one row
// per cell and a summary that names every verdict, so an insufficient or
// missing cell is never silently dropped.
func Render(rep Report) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "baseline: %s\n", orDash(rep.BaselineRunID))
	fmt.Fprintf(&b, "current:  %s\n", orDash(rep.CurrentRunID))
	fmt.Fprintf(&b, "suite:    %s\n", orDash(rep.Suite))
	for _, w := range rep.Warnings {
		fmt.Fprintf(&b, "warning:  %s\n", w)
	}
	b.WriteString("\n")

	tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TASK\tPROFILE\tBASELINE\tCURRENT\tNOT_RUN\tDELTA\tVERDICT")
	for _, c := range rep.Cells {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			orDash(c.TaskID),
			orDash(c.Profile),
			formatCell(c.Baseline, c.HasBaseline),
			formatCell(c.Current, c.HasCurrent),
			formatNotRun(c),
			formatDelta(c),
			c.Verdict,
		)
	}
	tw.Flush()

	clean, other := 0, 0
	for _, c := range rep.Cells {
		switch c.Verdict {
		case Clean:
			clean++
		}
		other += c.Current.Other + c.Baseline.Other
	}
	fmt.Fprintf(&b, "\n%d cell(s): %d regressed, %d improved, %d clean, %d insufficient, %d incomparable, %d no-baseline, %d not-run-in-this-run, %d other\n",
		len(rep.Cells), rep.Regressions, rep.Improved, clean, rep.Insufficient, rep.Incomparable, rep.NoBaseline, rep.NotRun, other)
	return b.String(), nil
}

// formatCell prints one side of the comparison with its own N and interval. A
// cell absent from that run shows a dash, never a zero: silence is not a result.
func formatCell(cell model.CellScore, present bool) string {
	if !present {
		return "-"
	}
	if cell.Ran == 0 {
		return "0/0 n/a"
	}
	return fmt.Sprintf("%d/%d %d%% [%d%%,%d%%]",
		cell.Passed, cell.Ran, pct(cell.PassRate), pct(cell.IntervalLow), pct(cell.IntervalHigh))
}

func formatNotRun(c Cell) string {
	if !c.HasBaseline && !c.HasCurrent {
		return "-"
	}
	return fmt.Sprintf("%d/%d", c.Baseline.NotRun, c.Current.NotRun)
}

func formatDelta(c Cell) string {
	if !c.HasBaseline || !c.HasCurrent {
		return "-"
	}
	switch c.Verdict {
	case Clean, Regressed, Improved:
		return fmt.Sprintf("%+.1f", c.Delta)
	default:
		// An unjudged cell has no delta: printing +0.0 would read as "no
		// change" on a cell that was never compared.
		return "-"
	}
}

func pct(f float64) int {
	return int(f*100 + 0.5)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
