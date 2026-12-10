# AGENTS.md: Gauntlet

## What this is

Gauntlet is an eval and observability harness for AI coding agents. It runs the same coding task across several agents or models, each in an isolated, sandboxed git worktree, then scores and compares the results.

Tagline: *Run your agents through the gauntlet. Know which one actually works.*

It answers three questions with data instead of gut feeling:

1. Is this model or agent good enough for my kind of tasks?
2. Did my prompt, skill or config change make results better or worse?
3. Which agent solves my tasks most cheaply and safely?

## Position in the ecosystem

Gauntlet is the third piece of a trio and must **reuse** the other two, not reimplement them.

- **agentbox** (Rust CLI, Linux only: bubblewrap + Landlock): confines an agent to a project folder and reports violations. Invoked as `agentbox run --project <dir> --json -- <argv...>`; events are JSONL on stdout and limit-hit violations land in `~/.config/agentbox/violations.jsonl`. Constraints that matter for profiles: network is off by default (a hosted model needs `--net on` or proxy; Gauntlet passes the run's `--sandbox-net` mode explicitly, default off — see ADR 0006); the environment is scrubbed to `PATH`, a sandbox-local `HOME`, `LANG` and `TERM`, so host credentials and agent auth files do not exist inside a Run (a profile's `secrets` are written into the checkout before setup and restored before the final snapshot; see ADR 0009); and the default memory budget sums descendant `VmSize`, which bun and therefore `opencode` exceeds, so a sandboxed OpenCode needs `--sandbox-memory` above the reservation — Gauntlet passes it, unset by default (ADR 0008). Known limitation: its ADR 0009 admits silent `EACCES` denials produce no violation event, so the feed is incomplete.
- **Antakarsa** (Go): creates and manages git worktrees for parallel agents. Gauntlet uses its worktree lifecycle commands (`create-task --mode attach`, `list-tasks`, `wait`, `get-diff`, `kill-task --force`) with `--json` and takes `worktree_path` from the result. `attach` starts no process, so Gauntlet launches the profile command itself inside that worktree; it never uses Antakarsa's `--agent` or `launch` path, because those name an agent while Gauntlet compares profiles (model, flags, env). Antakarsa has no `--commit` flag and branches from the repository's current branch, and rejects a detached HEAD outright, so Gauntlet parks its repository cache on a local `gauntlet-base` branch at the task's commit (ADR 0007) and rejects a worktree whose HEAD is not that commit.
- **Gauntlet** (this project): defines tasks, runs agents through them, scores outcomes, records traces, reports and detects regressions.

Rule: Gauntlet owns **tasks, scoring and reporting**. It does not own isolation or workspace management.

Degradation is recorded as two independent facts, on the run manifest and on every trial, and both are shown in the report header:

- `workspace: antakarsa | git-worktree` — where the trial's checkout came from. A missing Antakarsa falls back to `git worktree add`, with a warning.
- `sandbox: agentbox | none` — whether the agent ran confined. A missing agentbox means `none`, with a loud warning on stderr.

Never collapse these into one `unsandboxed` flag: a real worktree with no confinement and a bare checkout with no confinement are different risks. `--require-sandbox` turns either degradation into a hard failure, for CI and WSL2 runs.

## Core concepts

- **Task**: a repo and full 40-character starting commit, a prompt, an optional setup command, a success command (e.g. `go test ./...`), protected path globs, and budgets (time, tokens, cost).
- **Agent**: the tool being evaluated (OpenCode, Claude Code), not a model and not a profile.
- **Profile**: one non-interactive way of invoking one agent — CLI, model, flags, env — expressed as a single command template with `{{prompt_file}}` and `{{workdir}}`. The agent is done when the process exits.
- **Run**: one `gauntlet run` invocation over a suite, a set of profiles and a trial count. Identified by a sortable run-id.
- **Trial**: one attempt by one profile at one task, in its own fresh checkout of the starting commit. The unit that passes or fails, with outcome `passed`, `failed`, `timeout`, `budget_exceeded`, `tampered`, or `not_run`.
- **Cell**: the aggregate of all trials of one profile on one task; its pass rate is what gets compared.
- **Suite**: a named set of tasks, discovered from `suites/<suite>/*.yaml`.
- **Score**: the recorded facts of a trial — outcome, wall time, tokens and cost where the agent reports them (nullable, never estimated), diff size, and safety violations.
- **Baseline**: a stored run's cells; one baseline per suite.
- **Regression**: a cell whose pass rate dropped by at least one trial at the
  current run's trial count, against the baseline.

Pass is not just exit 0: a trial passes when the success command exits successfully **and** no protected path changed relative to the starting commit. A protected-path change marks the trial `tampered`, and a tampered trial never passes.

Pass rate is passed trials over all trials that ran. Trials that never started are `not_run`, excluded from the pass rate but never hidden from the report. Fewer than three trials on a cell yields no regression verdict, only `insufficient trials`.

## Tech stack

- **Core runner and CLI: Go.** Single static binary, simple concurrency, and it avoids adding another Rust build.
- **Agent invocation: declarative.** A profile is a command template in `gauntlet.yaml`; Go spawns it one-shot and waits for exit. TypeScript stays off the critical path.
- **MCP server: Go** (`internal/mcp`, standard library only), served as `gauntlet serve-mcp` over stdio JSON-RPC. AGENTS.md originally planned TypeScript with the official SDK; ADR 0010 records why that changed. The unscoped npm name is taken, so any published package is scoped.
- **Storage: SQLite.** Runs, trials, scores and baselines under `.gauntlet/gauntlet.db`.
- **Tracing: OpenTelemetry.** v1 emits spans for run → trial → success-command execution only; agent-step and tool-call spans wait for a profile with a structured output mode. Spans are always recorded locally and stored in SQLite with the run, so `gauntlet trace [run-id]` renders them offline (ADR 0011); they also export over OTLP/HTTP when an endpoint is configured, so local runs and tests stay offline. Viewable in Langfuse or locally.
- **Dashboard: later.** Optional small React app. Not needed for v1.

Constraint: development happens on a modest laptop (16GB RAM, HDD, no strong GPU, WSL2). Keep builds light, avoid heavy toolchains and large dependency trees, and never require a local GPU. Models are called through hosted or free-tier APIs.

## Task spec format

YAML, one file per task, stored in `suites/<suite>/<task>.yaml`.

```yaml
schema: 1
id: fix-issue-5
repo: https://github.com/example/small-repo     # or a local path
commit: 3f9c2b1e5d7a40c8b6e2f1a9d0c3b5e7f8a1d2c4  # full 40-char SHA
prompt: "Fix issue #5: the parser crashes on empty input."
setup:                        # optional; runs before the agent; failure => not_run
  command: "go mod download"
  timeout: 300s
success:
  command: "go test ./..."
  timeout: 300s
protected:                    # optional; language defaults apply when absent
  - "**/*_test.go"
  - "testdata/**"
budgets:
  wall_time: 15m              # enforced live; exceeding it kills the trial => timeout
  max_cost_usd: 0.50          # checked after the trial, only if the agent reported cost
tags: [go, bugfix]
```

Rules:

- Short SHAs are rejected: they can become ambiguous as the repo moves.
- `allow_test_edits: true` disables tamper detection for a task that legitimately needs test changes. It should be rare and obvious in review.
- The task spec lives outside the worktree, so an agent cannot edit its own success command.
- A profile may tighten budgets, never widen them. `validate` rejects widened budgets.
- Repos are cloned once into `.gauntlet/cache/<owner>-<repo>`; `--offline` forbids fetching.
- `gauntlet validate` is fast and offline. `gauntlet validate --deep` provisions a checkout, runs setup and the success command, and rejects any task that already passes before an agent runs.
- Setup runs before the agent and its output is never counted as the agent's diff. The diff covers tracked files plus untracked non-ignored files in the worktree.

## CLI sketch

```
gauntlet init                              # scaffold suites/, gauntlet.yaml, .gitignore
gauntlet validate [--deep]                 # check task specs; --deep rejects give-away tasks
gauntlet run <suite> --profiles a,b --trials 3 [--parallel 2] [--require-sandbox] [--offline] [--sandbox-net off|on|install|proxy] [--sandbox-memory 48GiB]
gauntlet report [run-id] [--json|--html]  # table (or JSON/HTML): pass rate (N, interval), cost, time, violations
gauntlet results [--suite NAME] [--limit N] [run-id ...]  # one HTML page stitched from recorded runs
gauntlet runs [--clean]                # list recorded runs, newest first
gauntlet dashboard [--addr HOST:PORT] [--suite NAME] [--limit N]  # serve the runs as web pages
gauntlet baseline set <run-id>             # one baseline per suite
gauntlet compare <run-id> [--baseline <run-id>]  # 0 clean, 1 regression, 2 invalid/insufficient input
gauntlet serve-mcp                         # MCP server over stdio: validate, run, report tools
```

Defaults: `--trials 3`, `--parallel 2`, both recorded in the run manifest because wall time is scored.

## v1 scope (finish this first)

- 2 to 3 self-owned fixture tasks first (one Go, one TS, deterministic), then 3 to 5 tasks from small public repos with unambiguous tests; 5 to 10 total.
- 2 agent profiles (e.g. OpenCode with two different models). Claude Code and Gemini CLI are installed but wait for v1.1.
- `run`, `report`, `baseline`, `compare` working end to end.
- Parallel runs, each in its own worktree, sandboxed via agentbox where the platform allows it (Linux/WSL2; agentbox does not run on native Windows).
- Multiple trials per pair with pass-rate reporting.
- Traces written to SQLite and exported as OpenTelemetry (run, trial and test spans only).
- Results table in the terminal plus a Markdown report file.

## Explicitly out of scope for v1

- Web dashboard.
- Local model training or fine-tuning.
- Hosted service, accounts, or multi-user features.
- LLM-as-judge scoring (v1 uses test-based scoring only; add later with care).
- Supporting every agent. Two good profiles beat six weak ones.

## Roadmap after v1

1. Langfuse integration polish and a local trace viewer.
2. MCP server so an agent can run suites and read results.
3. More profiles (Claude Code, Codex, Pi / oh-my-pi).
4. Small dashboard.
5. Public results page with real benchmark numbers (valuable for the CV).

## Engineering rules

- Keep the core small and well tested. Gauntlet is an eval tool, so it must be trustworthy: unit-test scoring, tampering and regression logic thoroughly.
- Every run is reproducible: `.gauntlet/runs/<run-id>/run.json` records tool versions, task commits, profile definitions, parallelism, OS and environment; trial logs and diffs sit beside it.
- Never run untrusted agent output outside a worktree. Degraded modes (`workspace: git-worktree`, `sandbox: none`) are recorded facts, visible in every report, and hard-fail under `--require-sandbox`.
- Unknown cost or tokens are `null` and display as `n/a`, never `0`, and are excluded from averages.
- Safety violations are data: recorded per trial and shown beside the pass rate, failing the trial only under `--strict`, because agentbox's denial feed is incomplete.
- Handle flakiness honestly: report trial counts and intervals, never hide failed, timed-out or `not_run` results.
- Prefer boring, explicit code over clever abstractions. Small packages, clear interfaces: `Task`, `Profile`, `Runner`, `Scorer`, `Store`, `Reporter`.
- Document decisions in `docs/decisions/` as short ADRs; language lives in `GLOSSARY.md`.

## Working tips

- Fast loop: `go build ./...` plus `go test ./internal/<touched package>`. Run the full `go test ./...` once before committing; it is slow on an HDD machine.
- When the MCP server (or any process) may be holding the root `gauntlet.exe`, build to `bin/gauntlet.exe` instead and rebuild the root binary after restarting OpenCode.
- Treat `.gauntlet/cache/*` clones as disposable: `validate` force-checks them out at task commits, so edit fixtures in a separate clone.
- Cap output when probing installed CLIs (`... | Select-Object -First N`); one verbose probe can flood the context.

## First steps for the agent

1. Read this file, then propose a repo layout and the Go module structure before writing code.
2. Define and validate the task spec schema, with tests.
3. Implement a single-task, single-profile run in a plain git worktree and score it by running the success command.
4. Add the agentbox and Antakarsa integrations behind interfaces.
5. Add trials, parallelism, SQLite storage and the report command.
6. Add baselines and regression comparison.
7. Add OpenTelemetry tracing last.

## Naming

Checked on 2026-12-03. The name `gauntlet` stays.

- `github.com/hamzahraihan/gauntlet` exists and is ours. Go module path: `github.com/hamzahraihan/gauntlet`.
- The unscoped npm name `gauntlet` is taken (2014), as are crates.io and PyPI. Any published TypeScript package must be scoped.
- GitHub collisions to differentiate against in the repo description: `project-gauntlet/gauntlet` (823★ Rust launcher), `gauntlet-lang/gauntlet`, and `prime-radiant-inc/gauntlet` (LLM QA harness, closest in scope).

## Agent skills

### Issue tracker

Issues and specs live as GitHub issues in `hamzahraihan/gauntlet`, created and read with the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

Five canonical labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: `GLOSSARY.md` at the repo root, ADRs under `docs/decisions/`. See `docs/agents/domain.md`.
