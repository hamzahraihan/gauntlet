package run

import (
	"math"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

// Aggregate folds trials into one score per (task, profile) cell. Trials must
// already be ordered by task, profile and index; the first appearance of a
// cell fixes its position in the output.
//
// Pass rate is passed / ran, where ran excludes not_run. A cell with fewer
// than three ran trials is marked insufficient: one flip is not a trend.
func Aggregate(trials []model.Trial) []model.CellScore {
	type key struct{ task, profile string }
	index := map[key]int{}
	var cells []model.CellScore

	for _, t := range trials {
		k := key{t.TaskID, t.Profile}
		i, ok := index[k]
		if !ok {
			i = len(cells)
			index[k] = i
			cells = append(cells, model.CellScore{
				TaskID:    t.TaskID,
				Profile:   t.Profile,
				Workspace: t.Workspace,
				Sandbox:   t.Sandbox,
			})
		}
		c := &cells[i]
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
			// A row written by a newer version must not silently vanish from
			// the totals.
			c.Other++
		}
		c.Violations += len(t.Violations)
	}

	// Second pass for means: they need the finished per-cell counts.
	type acc struct {
		agentSeconds float64
		agentN       int
		cost         float64
		costN        int
		tokens       float64
		tokensN      int
		files        int
		added        int
		removed      int
	}
	means := make([]acc, len(cells))
	for _, t := range trials {
		i := index[key{t.TaskID, t.Profile}]
		m := &means[i]
		if scored(t.Outcome) {
			m.files += t.Diff.Files
			m.added += t.Diff.Added
			m.removed += t.Diff.Removed
		}
		if d, ok := agentDuration(t); ok {
			m.agentSeconds += d.Seconds()
			m.agentN++
		}
		if t.CostUSD != nil {
			m.cost += *t.CostUSD
			m.costN++
		}
		if t.Tokens != nil {
			m.tokens += float64(*t.Tokens)
			m.tokensN++
		}
	}

	for i := range cells {
		c := &cells[i]
		c.Ran = c.Passed + c.Failed + c.Timeout + c.BudgetExceeded + c.Tampered
		if c.Ran > 0 {
			c.PassRate = float64(c.Passed) / float64(c.Ran)
		}
		c.IntervalLow, c.IntervalHigh = wilson(c.Passed, c.Ran)
		c.Insufficient = c.Ran < 3

		m := means[i]
		if m.agentN > 0 {
			c.MeanDuration = time.Duration(m.agentSeconds / float64(m.agentN) * float64(time.Second))
		}
		if m.costN > 0 {
			v := m.cost / float64(m.costN)
			c.MeanCostUSD = &v
		}
		if m.tokensN > 0 {
			v := int(m.tokens/float64(m.tokensN) + 0.5)
			c.MeanTokens = &v
		}
		if c.Ran > 0 {
			c.Diff = model.Diff{
				Files:   roundDiv(m.files, c.Ran),
				Added:   roundDiv(m.added, c.Ran),
				Removed: roundDiv(m.removed, c.Ran),
			}
		}
	}
	return cells
}

// scored reports whether an outcome counts in the pass-rate denominator.
func scored(o model.Outcome) bool {
	switch o {
	case model.Passed, model.Failed, model.Timeout, model.BudgetExceeded, model.Tampered:
		return true
	}
	return false
}

func agentDuration(t model.Trial) (time.Duration, bool) {
	for _, s := range t.Steps {
		if s.Name == "agent" {
			return s.Duration, true
		}
	}
	return 0, false
}

func roundDiv(total, n int) int {
	if n == 0 {
		return 0
	}
	return int(float64(total)/float64(n) + 0.5)
}

// wilson is the 95% Wilson score interval for a binomial proportion.
func wilson(passed, n int) (low, high float64) {
	if n <= 0 {
		return 0, 1
	}
	const z = 1.96
	p := float64(passed) / float64(n)
	nf := float64(n)
	denom := 1 + z*z/nf
	centre := p + z*z/(2*nf)
	margin := z * math.Sqrt(p*(1-p)/nf+z*z/(4*nf*nf))
	low = (centre - margin) / denom
	high = (centre + margin) / denom
	if low < 0 {
		low = 0
	}
	if high > 1 {
		high = 1
	}
	return low, high
}
