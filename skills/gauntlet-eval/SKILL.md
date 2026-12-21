---
name: gauntlet-eval
description: "Run an eval with Gauntlet and return the report. Use when asked to evaluate or benchmark AI coding agents or models, run a suite, or give an eval report."
---

# Running an eval with Gauntlet

Gauntlet runs one coding task across several agent profiles, each in an isolated git worktree, and scores the results. An eval is one loop: **validate -> run -> report**, plus **compare** when the question is "better or worse than before?".

You need a Gauntlet project: `gauntlet.yaml` in the working directory (or `--config PATH`), task specs under `suites/<suite>/*.yaml`, profiles in `gauntlet.yaml`. No project yet? `gauntlet init` creates `gauntlet.yaml` and `suites/`.

## 1. Validate

```sh
gauntlet validate [suite]          # fast, offline: schema, ids, commits, budgets
gauntlet validate [suite] --deep   # provisions each task; rejects tasks that already pass
```

Done when validate exits 0. `--deep` needs a checkout and the task toolchain but is the only proof a task is red before an agent runs; use it after touching a task, its repo, or its success command. Exit codes: 0 valid, 1 problems, 2 unreadable config/suites. Fix rejected specs with the gauntlet-task-spec skill.

## 2. Run

```sh
gauntlet run <suite> [--trials N] [--parallel N] [--task a,b] [--profiles p1,p2] [--offline]
```

- Defaults come from `gauntlet.yaml` (documented defaults: 3 trials, parallelism 2).
- `--offline` never fetches repositories (the cache under `.gauntlet/cache/` is reused).
- `--strict` fails trials that report safety violations; otherwise violations are data shown beside the pass rate.
- `--require-sandbox` hard-fails unless antakarsa and agentbox are both in use. `--sandbox-net off|on|install|proxy` and `--sandbox-memory SIZE` configure the sandbox (net off by default).
- Exit codes: 0 run completed (even with failed trials), 1 harness failure or interrupted, 2 invalid input. Exit 0 does not mean everything passed.

Done when the command returns and a run id exists (also listed by `gauntlet runs`). Trials invoke real agents and take minutes: prove the wiring with `--task <one> --trials 1` before a full matrix.

To compare agents, `gauntlet.yaml` needs one profile per agent/model: a one-shot command template using `{{prompt_file}}` and `{{workdir}}`. Gauntlet treats process exit as completion.

## 3. Report

```sh
gauntlet report                    # latest run
gauntlet report <run-id>            # one run
gauntlet report <run-id> --json     # machine-readable
gauntlet report <run-id> --html     # browsable
```

Done when you have the table (TASK, PROFILE, PASS, RATE, 95% CI, N, NOT_RUN, AGENT) and the outcomes line. Read them with the gauntlet-runs skill: quote the interval and N, never a bare percentage, and keep `not_run` visible. `gauntlet trace [run-id]` shows the span tree; `gauntlet dashboard` browses runs at http://127.0.0.1:8080.

## 4. Compare (when it matters)

```sh
gauntlet baseline set <run-id>      # snapshot this run's cells as the suite baseline
gauntlet compare <run-id>           # verdict for a newer run
gauntlet compare <run-id> --baseline <run-id>
```

Exit codes: 0 fully covered and clean, 1 regression, 2 invalid input, insufficient evidence, an uncovered cell, or a task whose commit/spec changed. Quote the verdict, not an eyeballed rate difference.

## From an agent (MCP)

With `gauntlet serve-mcp` registered in the client, the same commands are MCP tools: `validate`, `run`, `report`, `trace`, `compare`. `run` blocks until the whole run finishes and returns the table; arguments mirror the flags (suite required; profiles/tasks comma-separated). The server speaks MCP revisions up to `2025-11-25`; `2026-07-28` is not implemented (ADR 0010).

```json
{
  "mcp": {
    "gauntlet": { "type": "local", "command": ["gauntlet", "serve-mcp"] }
  }
}
```

Use an absolute path for the binary when `gauntlet` is not on PATH.

## Report back

- State suite, run id, profiles, trials per cell, and any header facts (`workspace:`, `sandbox:`).
- Say what the evidence supports: N=3 gives a [44%, 100%] interval for 3/3, so "A beats B" needs a compare verdict.
- A near-instant `failed` with no diff is usually provider quota, not a model verdict: read the trial's `agent.log` under `.gauntlet/runs/<run-id>/` before blaming the model.
