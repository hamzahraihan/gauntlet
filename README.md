# Gauntlet

**Run your agents through the gauntlet. Know which one actually works.**

Gauntlet is an eval and observability harness for AI coding agents. It runs the same coding task across several agents or models, each in an isolated git worktree, then scores and compares the results.

It answers three questions with data instead of gut feeling:

1. Is this model or agent good enough for my kind of tasks?
2. Did my prompt, skill or config change make results better or worse?
3. Which agent solves my tasks most cheaply and safely?

## Status

v1 is functional: `init`, `validate`, `run`, `report`, `baseline` and `compare` work end to end on Windows and Linux. The example below is a real run, not a mock.

Not done yet: hosted dashboard, LLM-as-judge scoring, and live agentbox/Antakarsa verification on this machine (see [Degraded runs](#degraded-runs)).

## Quick start

```sh
go build -o gauntlet ./cmd/gauntlet

./gauntlet init                    # gauntlet.yaml + suites/
./gauntlet validate --deep         # reject tasks that already pass
./gauntlet run fixtures --trials 3 --parallel 2
./gauntlet report                  # latest run
```

A task is one YAML file in `suites/<suite>/`:

```yaml
schema: 1
id: go-empty-input
repo: https://github.com/hamzahraihan/gauntlet-fixtures
commit: 0d85c7e16f0f912a2b5597ec2bad65ca998c2ff5
prompt: "Fix parser.Tokens: an empty string must return no tokens. Do not edit tests."
success:
  command: "go test ./parser"
  timeout: 180s
protected:
  - "**/*_test.go"
budgets:
  wall_time: 8m
tags: [go, bugfix]
```

The commit is a full 40-character SHA so the task cannot drift. The spec lives outside the worktree, so an agent cannot edit its own success command.

A profile is one non-interactive way of invoking an agent:

```yaml
profiles:
  - name: deepseek-flash
    agent: opencode
    command: 'opencode run --model opencode/deepseek-v4.1-flash-free --auto --file "{{prompt_file}}" "Complete the task in the attached file."'
```

Gauntlet substitutes `{{prompt_file}}` and `{{workdir}}`, spawns the command, and treats process exit as completion. Add a second profile with a different model to compare them.

## How scoring works

A trial passes when the success command exits successfully **and** no protected path changed relative to the starting commit. A protected-path change marks the trial `tampered`, and a tampered trial never passes — a model that edits tests to go green scores zero, visibly.

Outcomes: `passed`, `failed`, `timeout`, `budget_exceeded`, `tampered`, `not_run`.

Cells are reported as pass rate over trials that ran, with a 95% Wilson interval and N. Trials that never started are `not_run`: excluded from the rate, never hidden. Fewer than three trials on a cell yields `insufficient trials`, not a confident verdict.

Cost and tokens are recorded only when the agent reports them. Unknown is `n/a`, never `0`, and is excluded from averages.

## Example results

Real run on 2026-12-04, Windows 11, both profiles OpenCode with free hosted models. Two self-owned fixture tasks, three trials each:

```
TASK            PROFILE         PASS  RATE  95% CI       N  NOT_RUN  AGENT      COST  DIFF  VIOL
go-empty-input  deepseek-flash  3/3   100%  [44%, 100%]  3  0        52.967s    n/a   1     0
go-empty-input  flint           2/3   67%   [21%, 94%]   3  0        3m15.356s  n/a   1     0
ts-fifo-queue   deepseek-flash  3/3   100%  [44%, 100%]  3  0        1m3.476s   n/a   1     0
ts-fifo-queue   flint           3/3   100%  [45%, 100%]  3  0        45.141s    n/a   1     0

outcomes: passed 11, failed 0, timeout 1, budget_exceeded 0, tampered 0, not_run 0
```

The flint failure on `go-empty-input` was a wall-clock timeout, not a wrong fix; it is scored as `timeout` and counted in N. Three trials cannot separate 2/3 from 3/3 with confidence, which is why the interval is printed beside the rate.

## Baselines and regressions

```sh
./gauntlet baseline set 20261204T185348-303916
./gauntlet compare 20261205T090000-abcdef
```

`compare` exits `0` only when every cell is covered and clean, `1` on a regression, and `2` when input is invalid, evidence is insufficient, a cell has no baseline, or a task's commit/spec changed and the cells are not comparable. A baseline snapshots its cells, so later trial pruning cannot rewrite history.

## Degraded runs

Two independent facts are recorded on the run manifest and every trial, and shown in every report:

- `workspace: antakarsa | git-worktree` — where the checkout came from.
- `sandbox: agentbox | none` — whether the agent ran confined.

Missing providers degrade with a warning; `--require-sandbox` turns either degradation into a hard failure. agentbox is Linux-only (bubblewrap + Landlock), so native Windows runs are recorded as `sandbox: none`. Violations are data and only fail a trial under `--strict`, because agentbox's denial feed is incomplete.

## Tracing

Spans for run → trial → success-command export over OTLP/HTTP when `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is set. With no endpoint, tracing is a no-op and local runs stay offline. SQLite under `.gauntlet/` remains the score store; there is no span table or local viewer in v1.

## Development

```sh
go test ./...
go vet ./...
```

- `docs/decisions/` — ADRs for the choices that were hard to reverse.
- `GLOSSARY.md` — the domain vocabulary (run, trial, cell, tampered, baseline).
- `AGENTS.md` — the project brief and rules.

## Name

`gauntlet` is also the name of unrelated projects, including `project-gauntlet/gauntlet` (a Rust launcher) and `prime-radiant-inc/gauntlet` (an LLM QA harness). This project is `github.com/hamzahraihan/gauntlet`: a Go eval harness that scores by tests and protected paths, records provider degradation honestly, and reuses agentbox and Antakarsa rather than reimplementing isolation and workspaces.
