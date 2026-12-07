// Package compare turns two runs of the same suite into per-cell verdicts.
//
// A verdict is deliberately mechanical and conservative: both cells need at
// least three trials, and a cell counts as regressed only when it lost the
// equivalent of a whole trial of pass rate against the baseline. The Wilson
// interval is carried alongside so a single flip is visible as noise rather
// than being called significant.
package compare

import (
	"errors"
	"fmt"
	"sort"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

// MinTrials is the honesty floor from AGENTS.md: fewer trials on either side
// yields no regression verdict, only "insufficient".
const MinTrials = 3

type Verdict string

const (
	Clean        Verdict = "clean"
	Regressed    Verdict = "regressed"
	Improved     Verdict = "improved"
	Insufficient Verdict = "insufficient"
	NoBaseline   Verdict = "no-baseline"
	NotRun       Verdict = "not-run-in-this-run"
	Incomparable Verdict = "incomparable"
)

// Cell is one (task, profile) comparison.
type Cell struct {
	TaskID      string
	Profile     string
	Baseline    model.CellScore
	Current     model.CellScore
	HasBaseline bool
	HasCurrent  bool
	// ExpectedPass is the baseline pass rate scaled to the current cell's
	// trial count, for display only.
	ExpectedPass float64
	// Delta is the current passes minus ExpectedPass. The verdict uses exact
	// integer arithmetic, never this float.
	Delta   float64
	Verdict Verdict
}

type Report struct {
	Suite         string
	BaselineRunID string
	CurrentRunID  string
	Cells         []Cell
	Regressions   int
	Improved      int
	Insufficient  int
	NoBaseline    int
	NotRun        int
	Incomparable  int
	// Warnings explains why cells are incomparable or why the comparison is
	// weaker than it looks: provider, version, config, commit or spec drift.
	Warnings []string
	// ExitCode is 1 when anything regressed, else 2 when the comparison is not
	// authoritative: a cell could not be judged, had no baseline, or did not
	// run in this run. Only a fully covered comparison exits 0.
	ExitCode int
}

// Compare returns one verdict per cell in the union of both runs. Inputs must
// already be aggregated: a run whose trials exist but whose cells were never
// computed is rejected rather than silently reported as clean.
func Compare(current, baseline model.RunResult) (Report, error) {
	if current.Manifest.Suite == "" || baseline.Manifest.Suite == "" {
		return Report{}, errors.New("compare: both runs need a suite")
	}
	if current.Manifest.Suite != baseline.Manifest.Suite {
		return Report{}, fmt.Errorf("compare: suite mismatch: current %q, baseline %q",
			current.Manifest.Suite, baseline.Manifest.Suite)
	}
	if len(current.Cells) == 0 || len(baseline.Cells) == 0 {
		return Report{}, errors.New("compare: a run has no cells; aggregate its trials first")
	}
	if current.Manifest.ID != "" && current.Manifest.ID == baseline.Manifest.ID {
		return Report{}, errors.New("compare: current run is the baseline")
	}

	rep := Report{
		Suite:         current.Manifest.Suite,
		BaselineRunID: baseline.Manifest.ID,
		CurrentRunID:  current.Manifest.ID,
	}
	rep.Warnings = driftWarnings(current.Manifest, baseline.Manifest)
	drifted := driftedTasks(current.Manifest.Tasks, baseline.Manifest.Tasks)

	baseCells := index(baseline.Cells)
	curCells := index(current.Cells)
	keys := make([]string, 0, len(baseCells)+len(curCells))
	seen := map[string]bool{}
	for k := range curCells {
		seen[k] = true
		keys = append(keys, k)
	}
	for k := range baseCells {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	for _, k := range keys {
		cur, hasCur := curCells[k]
		base, hasBase := baseCells[k]
		cell := Cell{
			TaskID:      firstNonEmpty(cur.TaskID, base.TaskID, taskOf(k)),
			Profile:     firstNonEmpty(cur.Profile, base.Profile, profileOf(k)),
			Current:     cur,
			Baseline:    base,
			HasCurrent:  hasCur,
			HasBaseline: hasBase,
		}
		switch {
		case !hasBase:
			cell.Verdict = NoBaseline
			rep.NoBaseline++
		case !hasCur:
			cell.Verdict = NotRun
			rep.NotRun++
		case drifted[cell.TaskID]:
			// A different commit or spec is a different task, not a trend.
			cell.Verdict = Incomparable
			rep.Incomparable++
		default:
			cell.ExpectedPass = base.PassRate * float64(cur.Ran)
			cell.Delta = deltaTrials(base, cur)
			cell.Verdict = judge(cell)
			switch cell.Verdict {
			case Regressed:
				rep.Regressions++
			case Improved:
				rep.Improved++
			case Insufficient:
				rep.Insufficient++
			}
		}
		rep.Cells = append(rep.Cells, cell)
	}

	switch {
	case rep.Regressions > 0:
		rep.ExitCode = 1
	case rep.Insufficient > 0 || rep.Incomparable > 0 || rep.NoBaseline > 0 || rep.NotRun > 0:
		rep.ExitCode = 2
	default:
		rep.ExitCode = 0
	}
	return rep, nil
}

// deltaTrials is the whole-trial change in passes, computed with integers so a
// 15/22 -> 14/22 drop cannot hide behind float error. At equal N it is simply
// current passes minus baseline passes.
func deltaTrials(base, current model.CellScore) float64 {
	if base.Ran == 0 {
		return 0
	}
	numerator := int64(base.Ran)*int64(current.Passed) - int64(base.Passed)*int64(current.Ran)
	return float64(numerator) / float64(base.Ran)
}

func judge(c Cell) Verdict {
	if c.Baseline.Ran < MinTrials || c.Current.Ran < MinTrials {
		return Insufficient
	}
	numerator := int64(c.Baseline.Ran)*int64(c.Current.Passed) -
		int64(c.Baseline.Passed)*int64(c.Current.Ran)
	switch {
	case numerator <= -int64(c.Baseline.Ran):
		return Regressed
	case numerator >= int64(c.Baseline.Ran):
		return Improved
	default:
		return Clean
	}
}

// driftedTasks names tasks whose commit or spec changed between the runs. A
// cell on such a task cannot be compared: it is a different task.
func driftedTasks(current, baseline []model.TaskRef) map[string]bool {
	out := map[string]bool{}
	base := map[string]model.TaskRef{}
	for _, t := range baseline {
		base[t.ID] = t
	}
	for _, t := range current {
		b, ok := base[t.ID]
		if !ok {
			continue
		}
		if t.Commit != b.Commit || (t.SpecHash != "" && b.SpecHash != "" && t.SpecHash != b.SpecHash) {
			out[t.ID] = true
		}
	}
	return out
}

func driftWarnings(current, baseline model.RunManifest) []string {
	var out []string
	if current.Workspace != baseline.Workspace {
		out = append(out, fmt.Sprintf("workspace changed: %s -> %s", baseline.Workspace, current.Workspace))
	}
	if current.Sandbox != baseline.Sandbox {
		out = append(out, fmt.Sprintf("sandbox changed: %s -> %s", baseline.Sandbox, current.Sandbox))
	}
	if bn, cn := effectiveNet(baseline), effectiveNet(current); bn != cn {
		out = append(out, fmt.Sprintf("sandbox net changed: %s -> %s", bn, cn))
	}
	// A changed memory budget changes what the agent was allowed to do, so it
	// is drift of the same class as the network mode: warn, never reclassify
	// the cell. Empty and zero both mean "no budget recorded".
	if cur, base := current.SandboxMemoryBytes, baseline.SandboxMemoryBytes; cur != base {
		out = append(out, fmt.Sprintf("sandbox memory changed: %s -> %s", memoryLabel(base), memoryLabel(cur)))
	}
	if current.GauntletVersion != baseline.GauntletVersion {
		out = append(out, fmt.Sprintf("gauntlet version changed: %s -> %s", baseline.GauntletVersion, current.GauntletVersion))
	}
	if current.ConfigHash != baseline.ConfigHash {
		out = append(out, fmt.Sprintf("config changed: %s -> %s", shortHash(baseline.ConfigHash), shortHash(current.ConfigHash)))
	}
	curProfiles := map[string]string{}
	for _, p := range current.Profiles {
		curProfiles[p.Name] = p.Command
	}
	for _, p := range baseline.Profiles {
		if cmd, ok := curProfiles[p.Name]; ok && cmd != p.Command {
			out = append(out, fmt.Sprintf("profile %q command changed", p.Name))
		}
	}
	sort.Strings(out)
	return out
}

// effectiveNet names a run's network mode for drift warnings. Manifests
// written before the field existed are absent; under agentbox the agentbox
// default then applied, which is off. Under sandbox: none there is no mode.
func effectiveNet(m model.RunManifest) string {
	if m.SandboxNet != "" {
		return string(m.SandboxNet)
	}
	if m.Sandbox == model.SandboxAgentbox {
		return string(model.SandboxNetOff)
	}
	return "none"
}

// memoryLabel names a recorded budget, or "default" when the run passed none.
func memoryLabel(b int64) string {
	if b <= 0 {
		return "default"
	}
	return model.FormatBytes(b)
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func index(cells []model.CellScore) map[string]model.CellScore {
	out := make(map[string]model.CellScore, len(cells))
	for _, c := range cells {
		out[c.TaskID+"\x00"+c.Profile] = c
	}
	return out
}

func taskOf(key string) string {
	for i := 0; i < len(key); i++ {
		if key[i] == 0 {
			return key[:i]
		}
	}
	return key
}

func profileOf(key string) string {
	for i := 0; i < len(key); i++ {
		if key[i] == 0 {
			return key[i+1:]
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
