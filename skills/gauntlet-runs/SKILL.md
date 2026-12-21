---
name: gauntlet-runs
description: "Interpret Gauntlet run results and regression verdicts: report tables, pass rates with Wilson intervals, not_run, tampering, timeouts, degradation facts, and baseline/compare exits. Use when reading a Gauntlet report, run.json, or asking whether a run regressed."
---

# Interpreting Gauntlet runs

A run scores each **cell** (task x profile) over N trials. The table is evidence, not a scoreboard: read it with these rules.

## Outcomes

`passed`, `failed`, `timeout`, `budget_exceeded`, `tampered`, `not_run`.

- A trial passes only when the success command exits 0 AND no protected path changed since the starting commit.
- A protected-path change makes it `tampered`, and a tampered trial never passes: editing tests to go green scores zero, visibly.
- `not_run` means the trial never started (for example setup failed).
- `timeout` / `budget_exceeded` measure the agent against its budget, not the correctness of its fix.

## The table

Columns: TASK, PROFILE, PASS, RATE, 95% CI, N, NOT_RUN, AGENT time, then an outcomes line.

- RATE = passed / trials that ran. `not_run` is excluded from the rate but never hidden.
- The CI is a 95% Wilson interval. At N=3 it is wide (3/3 => [44%, 100%]): three trials cannot separate 3/3 from 2/3. Quote the interval and N, not the point rate.
- Fewer than three trials on a cell yields `insufficient trials`, not a confident verdict.
- Cost and tokens appear only when the agent reported them; unknown is `n/a`, never `0`, and is excluded from averages.

## Header facts

Every report carries, and `run.json` records:

- `workspace: antakarsa | git-worktree` - where the trial checkout came from.
- `sandbox: agentbox | none` - whether the agent ran confined. agentbox is Linux/WSL2 only, so native Windows runs are `sandbox: none`.
- `sandbox-net` / `sandbox-memory` when the run set them.
- `trace-export: ok | failed | disabled` - how the OTLP export ended.

Quote them beside results: 3/3 with `sandbox: none` is a weaker claim than 3/3 with `sandbox: agentbox`. `--require-sandbox` turns degradation into a hard failure. Safety violations are data shown beside the pass rate; they fail a trial only under `--strict`.

## Regression verdicts

- `gauntlet baseline set <run-id>` snapshots that run's cells as the suite baseline (history cannot be rewritten later by pruning trials).
- `gauntlet compare <run-id>` exits 0 only when every cell is covered and clean; 1 on a regression; 2 when input is invalid, evidence insufficient, a cell has no baseline, or a task's commit/spec changed so cells are not comparable.
- Call something a regression or improvement only on a compare verdict. Two runs with overlapping intervals are not distinguishable by eye.

## Where the data lives

- `run.json` under `.gauntlet/runs/<run-id>/` - manifest: tool versions, task commits, profiles, parallelism, OS, environment, degradation facts, `trace_export`.
- Trial artifacts (`agent.log`, `diff.patch`) in the trial's directory under `.gauntlet/runs/<run-id>/`.
- `.gauntlet/gauntlet.db` - SQLite store of runs, trials, scores, baselines.
- Viewers: `gauntlet report [run-id] [--json|--html]`, `gauntlet trace [run-id]`, `gauntlet dashboard`, `gauntlet results`.

## Before blaming the model

Read the trial's `agent.log`. A near-instant `failed` with no diff is usually provider quota ("Free usage limit reached"), not a wrong answer. A cluster of `timeout`s on one profile is provider throughput against the wall-clock budget. Say which it is.
