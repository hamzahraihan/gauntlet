package compare

import (
	"strings"
	"testing"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

func cell(task, profile string, passed, ran int) model.CellScore {
	rate := 0.0
	if ran > 0 {
		rate = float64(passed) / float64(ran)
	}
	return model.CellScore{
		TaskID:       task,
		Profile:      profile,
		Passed:       passed,
		Ran:          ran,
		PassRate:     rate,
		IntervalLow:  0.2,
		IntervalHigh: 0.9,
		Insufficient: ran < MinTrials,
	}
}

func run(id, suite string, cells ...model.CellScore) model.RunResult {
	return model.RunResult{
		Manifest: model.RunManifest{ID: id, Suite: suite, Status: model.RunCompleted},
		Cells:    cells,
	}
}

func TestRegressionNeedsAWholeTrial(t *testing.T) {
	rep, err := Compare(
		run("cur", "smoke", cell("t1", "p1", 2, 3)),
		run("base", "smoke", cell("t1", "p1", 3, 3)),
	)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	c := rep.Cells[0]
	if c.Verdict != Regressed || rep.Regressions != 1 || rep.ExitCode != 1 {
		t.Fatalf("verdict = %s, regressions = %d, exit = %d", c.Verdict, rep.Regressions, rep.ExitCode)
	}
	if c.Delta != -1 {
		t.Errorf("Delta = %v, want -1", c.Delta)
	}
}

func TestUnchangedRateIsClean(t *testing.T) {
	rep, err := Compare(
		run("cur", "smoke", cell("t1", "p1", 2, 3)),
		run("base", "smoke", cell("t1", "p1", 2, 3)),
	)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if got := rep.Cells[0].Verdict; got != Clean {
		t.Fatalf("Verdict = %s, want clean", got)
	}
	if rep.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", rep.ExitCode)
	}
}

func TestGainIsImproved(t *testing.T) {
	rep, err := Compare(
		run("cur", "smoke", cell("t1", "p1", 3, 3)),
		run("base", "smoke", cell("t1", "p1", 1, 3)),
	)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if got := rep.Cells[0].Verdict; got != Improved || rep.Improved != 1 {
		t.Fatalf("Verdict = %s, improved = %d", got, rep.Improved)
	}
	if rep.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", rep.ExitCode)
	}
}

func TestFewerThanThreeTrialsIsInsufficient(t *testing.T) {
	rep, err := Compare(
		run("cur", "smoke", cell("t1", "p1", 2, 2)),
		run("base", "smoke", cell("t1", "p1", 3, 3)),
	)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if got := rep.Cells[0].Verdict; got != Insufficient {
		t.Fatalf("Verdict = %s, want insufficient", got)
	}
	if rep.ExitCode != 2 {
		t.Errorf("ExitCode = %d, want 2 for insufficient input", rep.ExitCode)
	}
}

func TestUnequalTrialCountsScaleTheBaselineRate(t *testing.T) {
	tests := []struct {
		name            string
		basePass, baseN int
		curPass, curN   int
		want            Verdict
	}{
		{name: "six trials all failing against perfect baseline", basePass: 3, baseN: 3, curPass: 3, curN: 6, want: Regressed},
		{name: "six trials holding a two-thirds baseline", basePass: 2, baseN: 3, curPass: 4, curN: 6, want: Clean},
		{name: "one trial lost from nine", basePass: 9, baseN: 9, curPass: 8, curN: 9, want: Regressed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := Compare(
				run("cur", "smoke", cell("t1", "p1", tc.curPass, tc.curN)),
				run("base", "smoke", cell("t1", "p1", tc.basePass, tc.baseN)),
			)
			if err != nil {
				t.Fatalf("Compare: %v", err)
			}
			if got := rep.Cells[0].Verdict; got != tc.want {
				t.Fatalf("Verdict = %s, want %s (delta %v)", got, tc.want, rep.Cells[0].Delta)
			}
		})
	}
}

func TestMissingCellsAreNamedNotCountedAsRegressions(t *testing.T) {
	rep, err := Compare(
		run("cur", "smoke", cell("t2", "p1", 3, 3)),
		run("base", "smoke", cell("t1", "p1", 3, 3)),
	)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if len(rep.Cells) != 2 {
		t.Fatalf("cells = %d, want 2", len(rep.Cells))
	}
	verdicts := map[string]Verdict{}
	for _, c := range rep.Cells {
		verdicts[c.TaskID] = c.Verdict
	}
	if verdicts["t1"] != NotRun || verdicts["t2"] != NoBaseline {
		t.Fatalf("verdicts = %v", verdicts)
	}
	if rep.Regressions != 0 || rep.ExitCode != 2 {
		t.Errorf("regressions = %d, exit = %d; uncovered cells must not exit clean", rep.Regressions, rep.ExitCode)
	}
}

func TestSuiteMismatchIsAnError(t *testing.T) {
	if _, err := Compare(run("cur", "other"), run("base", "smoke")); err == nil {
		t.Fatal("Compare accepted runs from different suites")
	}
}

func TestFloatRoundingCannotHideAWholeTrial(t *testing.T) {
	// 15/22 * 22 is 14.999999999999998 in float64: the old rule called this
	// exactly-one-trial drop clean. Integer arithmetic must catch it.
	rep, err := Compare(
		run("cur", "smoke", cell("t1", "p1", 14, 22)),
		run("base", "smoke", cell("t1", "p1", 15, 22)),
	)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if got := rep.Cells[0].Verdict; got != Regressed {
		t.Fatalf("Verdict = %s, want regressed", got)
	}
	if rep.ExitCode != 1 {
		t.Errorf("ExitCode = %d, want 1", rep.ExitCode)
	}
}

func TestUnaggregatedRunIsRejectedNotCalledClean(t *testing.T) {
	current := model.RunResult{Manifest: model.RunManifest{ID: "cur", Suite: "smoke", Status: model.RunCompleted}, Trials: []model.Trial{{TaskID: "t1", Profile: "p1", Outcome: model.Passed}}}
	baseline := run("base", "smoke", cell("t1", "p1", 3, 3))
	if _, err := Compare(current, baseline); err == nil {
		t.Fatal("Compare treated a run with trials but no cells as clean")
	}
}

func TestChangedTaskCommitIsIncomparable(t *testing.T) {
	current := run("cur", "smoke", cell("t1", "p1", 3, 3))
	current.Manifest.Tasks = []model.TaskRef{{ID: "t1", Commit: "bbbb", SpecHash: "spec"}}
	baseline := run("base", "smoke", cell("t1", "p1", 3, 3))
	baseline.Manifest.Tasks = []model.TaskRef{{ID: "t1", Commit: "aaaa", SpecHash: "spec"}}
	rep, err := Compare(current, baseline)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if got := rep.Cells[0].Verdict; got != Incomparable {
		t.Fatalf("Verdict = %s, want incomparable", got)
	}
	if rep.ExitCode != 2 {
		t.Errorf("ExitCode = %d, want 2", rep.ExitCode)
	}
}

func TestSameRunIsRejected(t *testing.T) {
	r := run("cur", "smoke", cell("t1", "p1", 3, 3))
	if _, err := Compare(r, r); err == nil {
		t.Fatal("Compare accepted the same run as its own baseline")
	}
}

func TestRenderNamesEveryVerdict(t *testing.T) {
	rep := Report{
		Suite:         "smoke",
		BaselineRunID: "base",
		CurrentRunID:  "cur",
		Warnings:      []string{"sandbox changed: none -> agentbox"},
		Cells: []Cell{
			{TaskID: "t1", Profile: "p1", Baseline: cell("t1", "p1", 3, 3), Current: cell("t1", "p1", 2, 3), HasBaseline: true, HasCurrent: true, Delta: -1, Verdict: Regressed},
			{TaskID: "t2", Profile: "p1", Baseline: cell("t2", "p1", 2, 2), Current: cell("t2", "p1", 2, 2), HasBaseline: true, HasCurrent: true, Delta: 0, Verdict: Insufficient},
			{TaskID: "t3", Profile: "p1", HasBaseline: false, HasCurrent: true, Current: cell("t3", "p1", 3, 3), Verdict: NoBaseline},
			{TaskID: "t4", Profile: "p1", Baseline: cell("t4", "p1", 3, 3), Current: cell("t4", "p1", 2, 3), HasBaseline: true, HasCurrent: true, Verdict: Incomparable},
		},
		Regressions:  1,
		Insufficient: 1,
		NoBaseline:   1,
		Incomparable: 1,
		ExitCode:     1,
	}
	out, err := Render(rep)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	for _, want := range []string{"baseline: base", "current:  cur", "warning:  sandbox changed", "regressed", "insufficient", "no-baseline", "incomparable", "4 cell(s): 1 regressed", "NOT_RUN"} {
		if !strings.Contains(out, want) {
			t.Errorf("Render output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "+0.0") {
		t.Errorf("Render printed a fake zero delta for an unjudged cell:\n%s", out)
	}
}

func TestWarningOnlyDriftStaysClean(t *testing.T) {
	cur := run("cur", "smoke", cell("t1", "p1", 3, 3))
	cur.Manifest.ConfigHash = "bbb"
	base := run("base", "smoke", cell("t1", "p1", 3, 3))
	base.Manifest.ConfigHash = "aaa"

	rep, err := Compare(cur, base)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if rep.Cells[0].Verdict != Clean || rep.ExitCode != 0 {
		t.Fatalf("verdict = %s, exit = %d; warning-only drift must not change the verdict", rep.Cells[0].Verdict, rep.ExitCode)
	}
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "config changed") {
		t.Fatalf("Warnings = %v", rep.Warnings)
	}
}

func TestSandboxNetDriftWarns(t *testing.T) {
	cur := run("cur", "smoke", cell("t1", "p1", 3, 3))
	cur.Manifest.Sandbox = model.SandboxAgentbox
	cur.Manifest.SandboxNet = model.SandboxNetProxy
	base := run("base", "smoke", cell("t1", "p1", 3, 3))
	base.Manifest.Sandbox = model.SandboxAgentbox
	// Baseline predates the field: under agentbox that meant off, so a
	// proxy run must warn, and the verdict must stay clean.
	rep, err := Compare(cur, base)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if rep.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0 (drift is a warning)\n%+v", rep.ExitCode, rep)
	}
	found := false
	for _, w := range rep.Warnings {
		if w == "sandbox net changed: off -> proxy" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Warnings = %v, want sandbox net drift", rep.Warnings)
	}

	// Same effective mode warns about nothing.
	base.Manifest.SandboxNet = model.SandboxNetProxy
	rep, err = Compare(cur, base)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if len(rep.Warnings) != 0 {
		t.Fatalf("Warnings = %v, want none", rep.Warnings)
	}
}

// A memory budget is a confinement fact of the same class as the network mode:
// growing it is drift worth warning about, never a reason to reclassify a cell.
func TestSandboxMemoryDriftWarns(t *testing.T) {
	cur := run("cur", "smoke", cell("t1", "p1", 3, 3))
	cur.Manifest.Sandbox = model.SandboxAgentbox
	cur.Manifest.SandboxNet = model.SandboxNetProxy
	cur.Manifest.SandboxMemoryBytes = 48 << 30
	base := run("base", "smoke", cell("t1", "p1", 3, 3))
	base.Manifest.Sandbox = model.SandboxAgentbox
	base.Manifest.SandboxNet = model.SandboxNetProxy
	// Baseline predates the field: no budget was passed, agentbox's own
	// default applied.
	rep, err := Compare(cur, base)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if rep.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0 (drift is a warning)\n%+v", rep.ExitCode, rep)
	}
	found := false
	for _, w := range rep.Warnings {
		if w == "sandbox memory changed: default -> 48GiB" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Warnings = %v, want sandbox memory drift", rep.Warnings)
	}

	base.Manifest.SandboxMemoryBytes = 48 << 30
	rep, err = Compare(cur, base)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	for _, w := range rep.Warnings {
		if strings.Contains(w, "sandbox memory") {
			t.Fatalf("Warnings = %v, want no memory drift when equal", rep.Warnings)
		}
	}
}
