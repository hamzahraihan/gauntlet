package run

import (
	"math"
	"testing"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

func trial(task, profile string, outcome model.Outcome) model.Trial {
	return model.Trial{TaskID: task, Profile: profile, Outcome: outcome}
}

func TestAggregatePassRateExcludesNotRun(t *testing.T) {
	cells := Aggregate([]model.Trial{
		trial("t1", "p1", model.Passed),
		trial("t1", "p1", model.Failed),
		trial("t1", "p1", model.NotRun),
	})
	if len(cells) != 1 {
		t.Fatalf("cells = %d", len(cells))
	}
	c := cells[0]
	if c.Ran != 2 || c.Passed != 1 || c.NotRun != 1 {
		t.Errorf("counts = %+v", c)
	}
	if math.Abs(c.PassRate-0.5) > 1e-9 {
		t.Errorf("PassRate = %v", c.PassRate)
	}
	if !c.Insufficient {
		t.Error("2 ran trials should be insufficient")
	}
}

// A trial that ran but whose work could not be measured is a failure, not a
// trial that never started: it must stay in the pass-rate denominator.
func TestAggregateCountsMeasureFailureInDenominator(t *testing.T) {
	unmeasured := trial("t", "p", model.Failed)
	unmeasured.Reason = "measure: snapshot: fatal: not a git repository"
	cells := Aggregate([]model.Trial{
		trial("t", "p", model.Passed),
		unmeasured,
	})
	c := cells[0]
	if c.Ran != 2 || c.Passed != 1 || c.Failed != 1 {
		t.Fatalf("counts = %+v, want the unmeasured trial counted as ran", c)
	}
	if math.Abs(c.PassRate-0.5) > 1e-9 {
		t.Errorf("PassRate = %v, want 0.5", c.PassRate)
	}
}

func TestAggregateWilsonInterval(t *testing.T) {
	cells := Aggregate([]model.Trial{
		trial("t", "p", model.Passed),
		trial("t", "p", model.Passed),
		trial("t", "p", model.Failed),
	})
	c := cells[0]
	if c.Insufficient {
		t.Fatal("3 ran trials should be sufficient")
	}
	// Known Wilson 95% interval for 2/3 with n=3.
	if math.Abs(c.IntervalLow-0.2077) > 0.001 || math.Abs(c.IntervalHigh-0.9385) > 0.001 {
		t.Errorf("interval = [%v, %v]", c.IntervalLow, c.IntervalHigh)
	}
}

func TestAggregateAllNotRunIsNotZeroPercent(t *testing.T) {
	cells := Aggregate([]model.Trial{
		trial("t", "p", model.NotRun),
		trial("t", "p", model.NotRun),
	})
	c := cells[0]
	if c.Ran != 0 || c.PassRate != 0 {
		t.Errorf("counts = %+v", c)
	}
	if c.IntervalLow != 0 || c.IntervalHigh != 1 {
		t.Errorf("interval = [%v, %v], want uninformative [0,1]", c.IntervalLow, c.IntervalHigh)
	}
	if !c.Insufficient {
		t.Error("no ran trials should be insufficient")
	}
	if c.MeanCostUSD != nil || c.MeanTokens != nil {
		t.Error("unknown cost/tokens must stay nil, not zero")
	}
}

func TestAggregateMeansSkipUnknownValues(t *testing.T) {
	a := trial("t", "p", model.Passed)
	a.Steps = []model.StepRun{{Name: "agent", Duration: 2 * time.Second}}
	cost := 0.10
	a.CostUSD = &cost

	b := trial("t", "p", model.Failed)
	b.Steps = []model.StepRun{{Name: "agent", Duration: 4 * time.Second}}
	tokens := 300
	b.Tokens = &tokens

	cells := Aggregate([]model.Trial{a, b})
	c := cells[0]
	if c.MeanDuration != 3*time.Second {
		t.Errorf("MeanDuration = %s, want 3s from the agent step only", c.MeanDuration)
	}
	if c.MeanCostUSD == nil || math.Abs(*c.MeanCostUSD-0.10) > 1e-9 {
		t.Errorf("MeanCostUSD = %v, want 0.10 from the one reporting trial", c.MeanCostUSD)
	}
	if c.MeanTokens == nil || *c.MeanTokens != 300 {
		t.Errorf("MeanTokens = %v, want 300", c.MeanTokens)
	}
}

func TestAggregateSeparatesCells(t *testing.T) {
	cells := Aggregate([]model.Trial{
		trial("t1", "p1", model.Passed),
		trial("t2", "p1", model.Passed),
		trial("t1", "p2", model.Tampered),
	})
	if len(cells) != 3 {
		t.Fatalf("cells = %d", len(cells))
	}
	if cells[0].TaskID != "t1" || cells[0].Profile != "p1" {
		t.Errorf("cell order = %+v", cells[0])
	}
	if cells[2].Tampered != 1 {
		t.Errorf("tampered count = %d", cells[2].Tampered)
	}
}
