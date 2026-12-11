# 0013: Spans dual-write Langfuse attributes

- Status: accepted
- Date: 2026-12-11

## Context

ADR 0005 and ADR 0011 made runs exportable over OTLP/HTTP, with Langfuse as
the stated consumer. Exporting worked mechanically, but the spans carried
only `gauntlet.*` attributes. Langfuse v4 queries observations, not traces:
unmapped attributes land in a non-filterable catch-all, trace-level fields
set only on the root span are invisible on its children, every run was named
"run", and a trial's outcome was not visible as an observation level. A
Langfuse user could see that something ran without being able to filter by
suite, task, profile or outcome.

## Decision

Each span site dual-writes `langfuse.*` attributes alongside the existing
`gauntlet.*` ones; the local span store and `gauntlet trace` are unchanged.
The mapping, set on every span it applies to:

- `langfuse.trace.name` on the root span: `<suite> run <run-id>`.
- `langfuse.trace.metadata.{suite,run_id}` on all three spans,
  `{task,profile}` on trial and success-command spans, and `{outcome}` on
  trial spans only (the success-command span ends before the outcome is
  decided, and the root span has no single task).
- `langfuse.version` from the service version, on all three spans.
- `langfuse.observation.metadata.{diff_files,violations}` on trial spans and
  `{exit_code,timed_out}` on success-command spans.
- `langfuse.observation.level` on trial spans, derived from the outcome:
  `passed` → `DEFAULT`, `not_run` and undecided (a harness error before any
  outcome) → `WARNING`, `failed`/`timeout`/`budget_exceeded`/`tampered` →
  `ERROR`; the trial reason, when present, is the status message.
- `langfuse.observation.input`/`output` as small JSON summaries only: root
  input is `{suite, tasks}`, trial input is `{task, profile}`, trial output
  is `{outcome, reason, diff_files, violations}`.
- `langfuse.observation.usage_details`/`cost_details` on trial spans only,
  and only when the trial recorded tokens or cost.

Deliberately not set:

- **Observation type.** Every span stays Langfuse's default `span`. A trial
  is not a generation, the success command is not an evaluator producing
  scores, and there is no agent span to type. Typing waits for a profile
  with structured agent output (the ADR 0011 condition).
- **Model name.** No structured model field exists; profiles are command
  templates, and scraping `--model` out of one would fabricate facts.
- **Unknown numbers.** Usage and cost are omitted when unreported — never
  `0` — matching the score rule that unknown tokens and cost are `null`.
- **Raw text.** No prompt text, diff text, command strings or host paths are
  exported. Trial reasons embed log paths and raw errors, so absolute host
  paths in a reason are redacted to `<path>` before export. An exported
  trace may leave the machine; summaries cannot leak what the task or the
  agent contained.

## Considered options

- **Replace `gauntlet.*` with `langfuse.*` (or `gen_ai.*`) names.** Rejected:
  the local viewer and any existing consumers use `gauntlet.*`, and the
  attribute set must stay useful for non-Langfuse OTLP backends. Dual-writing
  costs a few attribute writes per span.
- **Typed spans now (`agent` trial, `evaluator` success-command).** Rejected:
  the types would assert semantics that are not true — no agent step boundary
  is observed, and success-command runs a test command; it does not emit
  scores.
- **Export full inputs and outputs for Langfuse evaluators.** Rejected for
  now: the export endpoint may be a hosted service, and prompt/diff text is
  exactly what must not leave the machine by default.
- **Verify-only, no enrichment.** Rejected: traces would remain
  indistinguishable ("run") and unfilterable, which is the roadmap item's
  whole point.

## Consequences

- In Langfuse, one run is one named trace whose trial spans can be filtered
  by suite, run, task, profile and outcome, and failed trials stand out by
  level.
- The `langfuse.*` names are now a compatibility surface: renaming them
  breaks saved filters and views, so they should be treated like the
  `gauntlet.*` names.
- Local traces grow by the same attributes; nothing about the local viewer
  or the offline guarantee changes.
- When a structured-output profile arrives, agent/generation spans and
  model/usage attributes get their own decision; this ADR does not preclude
  them.
