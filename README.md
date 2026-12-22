# Gauntlet

**Run your agents through the gauntlet. Know which one actually works.**

Gauntlet is an eval and observability harness for AI coding agents. It runs the same coding task across several agents or models, each in an isolated git worktree, then scores and compares the results.

It answers three questions with data instead of gut feeling:

1. Is this model or agent good enough for my kind of tasks?
2. Did my prompt, skill or config change make results better or worse?
3. Which agent solves my tasks most cheaply and safely?

## Status

v1 is functional: `init`, `validate`, `run`, `report`, `baseline`, `compare` and `tui` work end to end on Windows. The agentbox runner was verified in WSL2 with a no-network probe, and can now pass an explicit network mode to hosted-model trials inside the sandbox (see [Degraded runs](#degraded-runs)). Antakarsa integration is verified against 0.1.0 (contract 1.10.0); this machine does not install the binary, so runs fall back to plain git worktrees unless `antakarsa` is on `PATH`. The example below is a real run, not a mock. An MCP server (`gauntlet serve-mcp`) and agent skills under `skills/` let an AI agent drive Gauntlet from inside its own session.

Not done yet: hosted dashboard, LLM-as-judge scoring, and full hosted-model trials inside the sandbox.

## Quick start

```sh
go build -o gauntlet ./cmd/gauntlet

./gauntlet init                    # gauntlet.yaml + suites/
./gauntlet validate --deep         # reject tasks that already pass
./gauntlet run fixtures --trials 3 --parallel 2
./gauntlet run fixtures --task ts-deep-merge --trials 3   # one task only
./gauntlet run public   --trials 3 --parallel 2
./gauntlet report                  # latest run
./gauntlet runs                    # every recorded run, newest first (--clean retires interrupted ones)
./gauntlet trace                   # span tree of the latest run
./gauntlet results > results.html   # every recorded run as one page
./gauntlet dashboard               # browse runs at http://127.0.0.1:8080
./gauntlet tui                     # terminal viewer + run launcher (needs a TTY)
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
  - name: deepseek-100m
    agent: opencode
    command: 'opencode run --standalone --archived --agent build --model 100millionseek/deepseek-v4.1-flash-free --auto --file "{{prompt_file}}" "Complete the task in the attached file."'
```

Gauntlet substitutes `{{prompt_file}}` and `{{workdir}}`, spawns the command, and treats process exit as completion. Add a second profile with a different model to compare them. The shipped `gauntlet.yaml` also defines an `omp` profile (oh-my-pi) alongside the two OpenCode profiles.

The three OpenCode flags matter for a fair comparison. `--agent build` pins the stock agent: a user-level agent plugin can give its own agents a different model and fall back to another model mid-session, which would silently invalidate a model comparison. `--standalone` gives each trial a private server so parallel trials cannot contend in one shared background service, and `--archived` keeps scripted sessions out of the session list.

Free-tier quota is per provider and can disappear. When a model's allowance runs out, OpenCode exits almost immediately with `Error: Free usage limit reached`; Gauntlet scores that process as `failed`, because the agent did not complete the task. Read the trial's `agent.log` before blaming the model, and keep more than one profile with live quota in `gauntlet.yaml`.

## Configuration

Gauntlet reads `<home>/.gauntlet/gauntlet.yaml` (on Windows, `C:\Users\<you>\.gauntlet\gauntlet.yaml`) as a global base layer under the project's `gauntlet.yaml`. Project values override global ones, and profiles merge by name: a project profile replaces the global profile with the same name, while global profiles the project does not redefine stay available. That keeps one set of profiles for every project without losing per-project overrides. `--config PATH` loads one explicit file and bypasses the global layer entirely. Suites (`suites/`) and run state (`.gauntlet/`) always stay with the project. See [ADR 0014](docs/decisions/0014-global-config-layers-under-project-config.md).

## Terminal UI

`gauntlet tui [--config PATH]` opens a full-screen terminal interface for the same recorded runs the other commands show, and can launch new ones:

- **Runs** list (newest first, newest 20 shown — a notice says when more exist or some are unreadable): `enter` opens a run, `r` jumps to the launcher.
- **Run report**: `t` trials, `x` trace tree, `c` compare against the suite baseline, `B` set this run as the baseline, `esc` back.
- **Trial detail**: outcome, tamper/protection facts, safety violations, tokens and cost (`n/a` when the agent reported none), step results, and the tail of the agent log and diff. Read the log before blaming the model (see above).
- **Launcher** (`r` from the runs list): pick a suite, tasks and profiles, set trials per cell and parallelism with `←`/`→`, optionally `--offline`/`--strict` equivalents, then run. `↑`/`↓` (or `j`/`k`) move, `space`/`enter` selects and launches from `[ Run ]`. Progress streams in per finished trial; `ctrl+c`/`q` cancels the run instead of quitting; a saved (incomplete) run opens for inspection, otherwise you return to the launcher.

Launching from the TUI goes through the same `run` path as the CLI, so scoring and the worktree/sandbox degradation facts (`workspace:`, `sandbox:` in the manifest and report) are the same; the launcher offers `--offline`/`--strict` equivalents but has no `--require-sandbox`, `--sandbox-net` or `--sandbox-memory` (sandbox network is hardcoded off). Provider warnings that would corrupt the screen are suppressed and recorded as facts instead. The footer on every screen lists that screen's main keys. Launching requires a loadable config and suites; without them the viewer still opens and launching is unavailable.

## How scoring works

A trial passes when the success command exits successfully **and** no protected path changed relative to the starting commit. A protected-path change marks the trial `tampered`, and a tampered trial never passes — a model that edits tests to go green scores zero, visibly.

Outcomes: `passed`, `failed`, `timeout`, `budget_exceeded`, `tampered`, `not_run`.

Cells are reported as pass rate over trials that ran, with a 95% Wilson interval and N. Trials that never started are `not_run`: excluded from the rate, never hidden. Fewer than three trials on a cell yields `insufficient trials`, not a confident verdict.

Cost and tokens are recorded only when the agent reports them. Unknown is `n/a`, never `0`, and is excluded from averages.

## Example results

The same recorded runs as a browsable page: <https://hamzahraihan.github.io/gauntlet/results/>

### Fixtures

Real run on 2026-12-10, Windows 11, both profiles OpenCode with free hosted models. Four self-owned fixture tasks, three trials each:

```
TASK               PROFILE        PASS  RATE  95% CI       N  NOT_RUN  AGENT
go-empty-input     deepseek-100m  3/3   100%  [44%, 100%]  3  0        3m17.38s
go-empty-input     iceman         3/3   100%  [44%, 100%]  3  0        1m38.418s
go-rotate-aliasing deepseek-100m  3/3   100%  [44%, 100%]  3  0        2m59.42s
go-rotate-aliasing iceman         3/3   100%  [44%, 100%]  3  0        3m16.376s
ts-deep-merge      deepseek-100m  3/3   100%  [44%, 100%]  3  0        3m18.528s
ts-deep-merge      iceman         3/3   100%  [44%, 100%]  3  0        1m10.541s
ts-fifo-queue      deepseek-100m  3/3   100%  [44%, 100%]  3  0        3m14.961s
ts-fifo-queue      iceman         3/3   100%  [44%, 100%]  3  0        52.626s

outcomes: passed 24, failed 0, timeout 0, budget_exceeded 0, tampered 0, not_run 0
```

Both profiles solved all four fixtures in every trial, so this run does not separate them; it establishes that the harness and profiles work end to end. Three trials cannot separate 3/3 from 2/3 with confidence, which is why the interval is printed beside the rate. An earlier run without the pinned agent produced timeouts after the local agent plugin switched models mid-session; those numbers were discarded rather than published.

### Public tasks

Three tasks from small MIT-licensed repositories — `rivo/uniseg`, `mattn/go-runewidth` and `tidwall/gjson` — each pinned to a full SHA that is red before the agent runs and green after a source-only fix. `validate --deep` rejects them if they are not red. Run on 2026-12-10 with both current profiles:

```
TASK                     PROFILE        PASS  RATE  95% CI      N  NOT_RUN  AGENT
gjson-invalid-utf8       deepseek-100m  0/3   0%    [0%, 56%]   3  0        8m0.563s
gjson-invalid-utf8       iceman         3/3   100%  [44%, 100%]  3  0        2m56.301s
runewidth-neutral-width  deepseek-100m  1/3   33%   [6%, 79%]   3  0        7m52.831s
runewidth-neutral-width  iceman         3/3   100%  [44%, 100%]  3  0        4m46.429s
uniseg-grapheme-zwj      deepseek-100m  0/3   0%    [0%, 56%]   3  0        8m0.712s
uniseg-grapheme-zwj      iceman         3/3   100%  [44%, 100%]  3  0        6m17.633s

outcomes: passed 10, failed 0, timeout 8, budget_exceeded 0, tampered 0, not_run 0
```

Eight of the eighteen trials hit the eight-minute wall-clock budget, and every one of them is a `deepseek-100m` trial (mean agent times sit at the cap); `iceman` passed 9/9 on the same tasks. Gauntlet does not award a pass until the agent exits and the success command runs, which is why those trials are scored `timeout` and counted in N: they measure provider throughput against the budget, not wrong fixes. A slower provider makes budget pressure visible instead of hiding it.

Manifests and generated reports for both runs are in [`docs/results/`](docs/results/).

## Baselines and regressions

```sh
./gauntlet baseline set 20261210T101828-e2a047
./gauntlet compare 20261210T133026-502d4a
```

`compare` exits `0` only when every cell is covered and clean, `1` on a regression, and `2` when input is invalid, evidence is insufficient, a cell has no baseline, or a task's commit/spec changed and the cells are not comparable. A baseline snapshots its cells, so later trial pruning cannot rewrite history.

## Degraded runs

Two independent facts are recorded on the run manifest and every trial, and shown in every report:

- `workspace: antakarsa | git-worktree` — where the checkout came from.
- `sandbox: agentbox | none` — whether the agent ran confined.

Missing providers degrade with a warning; `--require-sandbox` turns either degradation into a hard failure. agentbox is Linux-only (bubblewrap + Landlock), so native Windows runs are recorded as `sandbox: none`. Violations are data and only fail a trial under `--strict`, because agentbox's denial feed is incomplete.

The agentbox runner was verified in WSL2 (Ubuntu 24.04, agentbox 0.1.0). A probe run recorded `workspace: git-worktree`, `sandbox: agentbox`; the command executed inside the sandbox and the trial passed on exit 0. A second probe tried to write outside the project: nothing reached the host, and agentbox emitted no violation event for the attempt — the incomplete-feed caveat is real, not theoretical.

The full stack has since run end to end. With Antakarsa on `PATH`, a real Windows run records `workspace: antakarsa` and provisions each trial through `create-task --mode attach`; Gauntlet parks its repository cache on a local `gauntlet-base` branch at the task commit because Antakarsa rejects a detached base (ADR 0007). In WSL2 — with Antakarsa, agentbox and the task's toolchain (Go, say) installed — a hosted OpenCode model passed three sandboxed trials of one Go task under `--require-sandbox --sandbox-net proxy --sandbox-memory 48GiB`, manifest `workspace: antakarsa  sandbox: agentbox  sandbox-net: proxy  sandbox-memory: 48GiB`, zero violations.

Two operational facts about agentbox shape that run:

- **No credentials survive into the sandbox.** agentbox clears the environment and gives the process a sandbox-local `HOME`, so an agent's usual config or auth file on the host is invisible. Declare what the agent needs as profile `secrets` (ADR 0009): each one is a file path in the checkout plus `from_env` or `from_file`. Gauntlet writes it `0600` before setup, restores it before the final snapshot so an agent edit cannot leak it into the patch, deletes it afterwards, and records only the paths in the manifest. Writes never follow a symlink, the stored patch and step logs are scrubbed of the secret bodies, and an interrupted or panicking process removes live secret files before exiting. The agent can still read the value while it runs, so use scoped keys; the mechanism is a delivery channel, not a vault.
- **The default memory budget counts virtual size.** agentbox budgets 2 GiB by default and sums descendant `VmSize`; bun, and therefore `opencode`, reserves about 18 GiB for a trivial run and dies as `budget_exceeded` in well under a second. `--sandbox-memory 48GiB` clears it (ADR 0008). Verified both ways on this machine: with the host config left untouched, the same one-trial run scores `budget_exceeded` with one violation and no diff, and adding the flag turns the cell into a 3/3 pass.

With `--net proxy`, agentbox also requires a non-empty proxy allow list and at least one `[credentials.NAME]` entry, or its config load fails. That entry is a validation gate for the host-side proxy: HTTPS `CONNECT` tunnels are filtered by host and not intercepted, so its value is never injected into the agent's traffic and can be a placeholder.

Network and memory inside the sandbox are explicit run options (ADRs 0006 and 0008): `--sandbox-net off|on|install|proxy`, off by default, passed to agentbox as `--net` on every sandboxed trial; and `--sandbox-memory SIZE`, unset by default, passed as `--memory-limit`. Both are recorded in the manifest as `sandbox_net` and `sandbox_memory_bytes` and shown beside `sandbox: agentbox` in every report. A hosted model in WSL2 runs with, for example, `gauntlet run fixtures --sandbox-net proxy --sandbox-memory 48GiB` — proxy only reaches hosts in the machine's agentbox proxy allow list, which Gauntlet does not manage. Asking for a non-off mode or a budget where agentbox is unavailable is rejected (exit 2) rather than silently running the agent on the host network with no limit; plain off/unset keeps the usual degraded Windows behaviour. `--offline` is separate: it governs repository fetching by Gauntlet, not the agent's network.

## MCP server

`gauntlet serve-mcp` serves the same CLI over the Model Context Protocol on stdio: `validate`, `run`, `report`, `trace` and `compare` as tools, so an agent can drive Gauntlet directly. It speaks the handshake-based protocol revisions up to `2025-11-25`; the `2026-07-28` revision is not implemented yet (ADR 0010).

Register it in an MCP client, for example in `opencode.json`:

```json
{
  "mcp": {
    "gauntlet": {
      "type": "local",
      "command": ["gauntlet", "serve-mcp"]
    }
  }
}
```

Use an absolute path to the binary when `gauntlet` is not on `PATH`.

## Agent skills

`skills/` packages agent-facing skills that teach a coding agent to drive Gauntlet: run an eval and read the report, author and design task specs, write agent profiles, interpret runs and regressions, trace a run, and connect over MCP. Catalog and format notes: `docs/agents/skills.md`.

Install one by copying its folder into your agent's skills directory, for example `~/.config/opencode/skills/` for every project or `.opencode/skills/` for a single project, then restart the session.

## Tracing

Spans for run → trial → success-command are recorded locally on every run and stored in SQLite with the run, so `gauntlet trace [run-id]` renders a run's span tree offline (ADR 0011). They also export over OTLP/HTTP when `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is set. `OTEL_SDK_DISABLED=true` turns tracing off entirely. SQLite under `.gauntlet/` remains the score store.

### Sending traces to Langfuse

Gauntlet's spans carry `langfuse.*` attributes alongside the `gauntlet.*` ones (ADR 0013), so an exported run appears in Langfuse as one trace named `<suite> run <run-id>`, with suite and run id filterable on every span, task and profile on trial and success-command spans, outcome on trial spans, and failed trials marked at error level. Only summaries are exported — names, outcomes, counts, and token/cost totals when the agent reported them; never prompt text, diff text or command strings, and host paths in trial reasons are redacted. Point the standard OTLP environment variables at your Langfuse instance (`OTEL_EXPORTER_OTLP_ENDPOINT` is a base URL — the SDK appends `/v1/traces`; use the full `/api/public/otel/v1/traces` path with `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`):

```sh
export OTEL_EXPORTER_OTLP_ENDPOINT=https://cloud.langfuse.com/api/public/otel
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Basic <base64 of pk-lf-...:sk-lf-...>,x-langfuse-ingestion-version=4"
gauntlet run <suite> ...
```

For a self-hosted instance, use its base URL instead (for example `http://localhost:3000/api/public/otel`). The `x-langfuse-ingestion-version=4` header opts into real-time ingestion instead of Langfuse's delayed batch path. If your instance's OTEL documentation shows a different authorization form (for example `Authorization: Bearer <sk-lf-...>` with a `langfuse-project-id` header), use that — Gauntlet only forwards the headers.

Each run records how its export ended as a fact on the run manifest (`trace_export` in `run.json`, shown as `trace-export: …` in the report header): `ok` when the configured endpoint accepted the flushed batch, `failed` when an endpoint was configured but building or using the exporter failed, and `disabled` when no endpoint was configured (including `OTEL_SDK_DISABLED=true`). Only the outcome is recorded — exporter error text stays on stderr, because SDK errors can embed the endpoint URL.

#### Verifying against Langfuse Cloud (user-run checklist)

Live Cloud verification needs your own Langfuse project keys, so run it yourself:

1. Point the standard OTLP environment at Langfuse Cloud, with `OTEL_SDK_DISABLED` unset (or not `true`):

   ```sh
   export OTEL_EXPORTER_OTLP_ENDPOINT=https://cloud.langfuse.com/api/public/otel
   export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Basic <base64 of pk-lf-...:sk-lf-...>,x-langfuse-ingestion-version=4"
   ```

   `OTEL_EXPORTER_OTLP_ENDPOINT` is a base URL — the SDK appends `/v1/traces`. Equivalently, set the full path with `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=https://cloud.langfuse.com/api/public/otel/v1/traces` instead. Keep the keys in your shell environment only; never paste them into a profile, a task spec, or a committed file.

2. Run one small suite (one trial is enough to prove the path):

   ```sh
   gauntlet run <suite> --trials 1
   ```

3. In the Langfuse Cloud UI, expect one trace named `<suite> run <run-id>` (the run id is the one in the report header and `run.json`), with the trial and success-command spans under it. The `x-langfuse-ingestion-version=4` header opts into real-time ingestion, so it should appear promptly rather than via the delayed batch path.

4. Expect the recorded fact to agree: `"trace_export": "ok"` in `.gauntlet/runs/<run-id>/run.json` and `trace-export: ok` in the report header. If it says `failed`, check the endpoint and authorization header first and read the `tracing …` message on stderr (no error detail is stored in the manifest, by design). If it says `disabled`, the endpoint env vars were not set in the shell that launched the run, or `OTEL_SDK_DISABLED=true`.

## Development

```sh
go test ./...
go vet ./...
```

CI (`.github/workflows/ci.yml`) runs the same checks on Ubuntu and Windows for every push and pull request.

- `docs/decisions/` — ADRs for the choices that were hard to reverse.
- `GLOSSARY.md` — the domain vocabulary (run, trial, cell, tampered, baseline).
- `AGENTS.md` — the project brief and rules.

## Name

`gauntlet` is also the name of unrelated projects, including `project-gauntlet/gauntlet` (a Rust launcher), `gauntlet-lang/gauntlet`, and `prime-radiant-inc/gauntlet` (an LLM QA harness, closest in scope) — differentiate against these in the repo description. This project is `github.com/hamzahraihan/gauntlet`: a Go eval harness that scores by tests and protected paths, records provider degradation honestly, and reuses agentbox and Antakarsa rather than reimplementing isolation and workspaces.

The unscoped npm name `gauntlet` is taken (2014), as are the crates.io and PyPI names; any published TypeScript package must be scoped.
