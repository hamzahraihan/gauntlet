# 0004. A regression is a whole trial of pass rate, not a significance test

- Status: accepted
- Date: 2026-12-04

## Context

`gauntlet compare` answers "did this change make my agents worse?" Agents are
non-deterministic, so a cell can flip a trial by chance. The rules already say
never to call a single flip significant, always show N and a 95% Wilson
interval, and refuse a verdict below three trials. The remaining questions are
the mechanical threshold when the two runs have different trial counts, how much
of a baseline to freeze, and which differences make a comparison meaningless.

## Decision

One baseline per suite in SQLite. Setting a baseline stores the run id **and a
JSON snapshot of its aggregated cells**, so a later change to aggregation cannot
silently reinterpret an old baseline. `compare` judges each cell in the union of
the snapshot and the current run's cells.

For a cell present in both, with at least three trials on each side:

```
delta = (baseline.Ran*current.Passed - baseline.Passed*current.Ran) / baseline.Ran
```

This is integer arithmetic on `Passed`/`Ran`, never float `PassRate`.
`delta <= -1` is `regressed`, `delta >= +1` is `improved`, otherwise `clean`.
At equal N it reduces to `current.Passed - baseline.Passed`, the literal
"dropped by a whole trial" rule.

A cell is `incomparable` when its task's commit or spec hash differs between the
runs: that is a different task, not a trend. Cells missing from the baseline are
`no-baseline`, baseline cells absent from the current run are
`not-run-in-this-run`, and either side under three ran trials is `insufficient`.
None of those is a regression, but none of them is clean either.

Exit codes: 1 if anything regressed (outranks everything), else 2 if the
comparison is not fully covered — any insufficient, incomparable, no-baseline or
not-run-in-this-run cell — else 0. A new task with no baseline therefore fails
the gate until the baseline is refreshed; that is deliberate, because otherwise
CI could not distinguish "everything held" from "nothing was compared". Drift
that does not make a cell meaningless — workspace, sandbox, gauntlet version,
config hash, profile command — is printed as a warning, not counted. Invalid
input (unknown run, suite mismatch, missing baseline, a run that is not
completed, the current run being its own baseline) exits 2.

## Considered options

- **Compare raw pass rates with a fixed percentage threshold.** Simple, but a
  one-trial drop on a three-trial cell (33 points) and on a twenty-trial cell
  (5 points) would be treated as the same event.
- **Require non-overlapping Wilson intervals.** Sound for a single comparison,
  but far too conservative at v1's three-to-ten-trial cells: almost nothing
  would ever be flagged.
- **Reference the baseline's live rows instead of snapshotting cells.** Keeps
  one source of truth, but a baseline then depends on rows surviving and on
  aggregation staying bit-for-bit identical. The snapshot is cheap and freezes
  the meaning; `--baseline <run-id>` prefers that run's snapshot when it is the
  stored baseline, and otherwise recomputes from live rows and says so.

## Consequences

- Unequal trial counts are comparable: the baseline rate is scaled to the
  current run's N, so "one lost trial" means the same thing at N=3 and N=9.
- Float rounding bugs cannot hide a whole-trial drop; 15/22 → 14/22 is caught.
- A fully covered clean comparison exits 0 while still printing both intervals
  and not_run counts; insufficient, incomparable or uncovered cells exit 2 so CI
  cannot call them clean.
- `baseline set` refuses a run with no cells or with any cell under three ran
  trials: such a baseline would make every later comparison exit 2.
- The baselines table has a foreign key to runs with the default restrict
  behaviour. A future prune command must refuse to delete a baseline run or
  invalidate the baseline explicitly.
- Schema changes are still `CREATE TABLE IF NOT EXISTS` plus one guarded
  `ALTER TABLE`; a real migration version is a known gap.
