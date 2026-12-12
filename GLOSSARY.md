# Gauntlet

An eval harness that runs coding agents through identical tasks in isolated
checkouts, then compares them on pass rate, cost, time and safety. It owns
tasks, scoring and reporting; it does not own isolation or workspace
management.

## Runs and attempts

**Run**:
One invocation of `gauntlet run` over a suite, a set of profiles and a trial
count. A run has an identity that reports and comparisons refer to.
_Avoid_: Execution, session, batch job

**Trial**:
One attempt by one profile at one task, in its own fresh checkout of the task's
starting commit. The unit that passes or fails.
_Avoid_: Run, attempt, iteration, repeat

**Cell**:
The aggregate of every trial of one profile on one task; its pass rate is the
thing that gets compared.
_Avoid_: Group, bucket, result row

**Suite**:
A named set of tasks evaluated together.
_Avoid_: Benchmark, collection, test set

**Task**:
One reproducible problem: a repository at a pinned commit, a prompt, a success
command, protected paths and budgets.
_Avoid_: Case, scenario, example

**Agent**:
The tool being evaluated, such as OpenCode or Claude Code.
_Avoid_: Model, bot

**Profile**:
One way of invoking one agent — CLI, model, flags and environment — expressed
as a single non-interactive command.
_Avoid_: Agent, model, config, adapter

**Secret**:
A file a profile declares the agent needs (a credential, an auth file),
delivered into the checkout from an environment variable or a host file.
Restored before the final snapshot; only its path is ever recorded.
_Avoid_: Env var, credential blob, key file

## Traces

**Trace**:
How one run unfolded in time — the run itself, each trial within it, and
each trial's success-command execution. A trace is the story of the run;
the score is the evidence for what it proved.
_Avoid_: Log, session

**Trace export**:
The outcome of sending one run's spans to the configured OTLP endpoint,
recorded on the run manifest as `trace_export`: `ok` when the flushed
batch was accepted, `failed` when an endpoint was configured but the
exporter could not be built or the export errored, and `disabled` when no
endpoint was configured. Only the outcome is recorded, never error text.
_Avoid_: Delivery status, upload result

## Outcome

**Trial outcome**:
One of `passed`, `failed`, `timeout`, `budget_exceeded`, `tampered`, or
`not_run`.

**Tampering**:
A change to a protected path relative to the task's starting commit. A
tampered trial never passes.
_Avoid_: Cheating, test edits

**Pass rate**:
Passed trials over all trials that ran. Never a single pass/fail.
_Avoid_: Success rate, win rate

**Not run**:
A trial that never started because provisioning failed. Excluded from the pass
rate, never hidden from the report.

## Scoring and comparison

**Score**:
The recorded facts of a trial: outcome, wall time, tokens and cost where the
agent reports them, diff size, and safety violations.
_Avoid_: Result, grade, metrics

**Safety violation**:
An action reported by the isolation layer against the project. Recorded and
displayed; fails a trial only in strict mode.
_Avoid_: Sandbox error, breach

**Degraded workspace**:
A trial whose checkout came from a plain `git worktree` rather than the
workspace manager. Recorded as `workspace: git-worktree`.
_Avoid_: Unsandboxed, bare, fallback

**Unconfined**:
A trial whose agent ran without the isolation layer. Recorded as
`sandbox: none`.
_Avoid_: Unsandboxed, unsafe

**Sandbox network mode**:
The network policy agentbox applied to a confined agent, passed as
`--net`: `off` (default), `on`, `install` or `proxy`. Recorded in the
run manifest as `sandbox_net`. It refines the sandbox fact; it is never
recorded for an unconfined trial, which simply had the host network.
_Avoid_: Online, offline (that governed repository fetching belongs to
`--offline`)

**Sandbox memory budget**:
The optional per-run memory limit Gauntlet passes to agentbox as
`--memory-limit`, given on the command line as `--sandbox-memory` and recorded
in the run manifest as `sandbox_memory_bytes`. Unset (the default) means
agentbox's own configuration decides.
_Avoid_: Memory cap, RAM limit

**Baseline**:
A stored run whose cells a later run is compared against. One per suite.
_Avoid_: Reference, golden

**Regression**:
A cell whose pass rate fell by at least one trial against the baseline,
reported with its trial count and interval. A single flip is never presented
as significant.
_Avoid_: Failure, break

**Insufficient trials**:
A cell with fewer than three trials, which receives no regression verdict.
