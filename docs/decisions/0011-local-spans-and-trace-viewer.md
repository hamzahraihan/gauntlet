# 0011: Spans are stored locally and rendered by `gauntlet trace`

- Status: accepted
- Date: 2026-12-09

## Context

ADR 0005 chose OTLP-only tracing and explicitly deferred a local span table and
viewer: "if a local trace viewer becomes a requirement, spans must be persisted
or the viewer must read OTLP; ADR 0005 has to be revisited." The first roadmap
item after v1 is exactly that. Without an endpoint, spans were discarded, so
seeing a trace required a collector and a network round trip.

## Decision

Gauntlet always installs a local in-memory span processor, and the CLI
persists each run's spans to SQLite (a `spans` table keyed by run id and span
id) when the run finishes. `gauntlet trace [run-id]` loads them (the latest run
by default) and prints the span tree with durations, status and attributes.
OTLP/HTTP export is unchanged from ADR 0005: enabled only when
`OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is set.
`OTEL_SDK_DISABLED=true` disables tracing entirely.

## Considered options

- **Keep OTLP-only (ADR 0005).** Rejected: answering "show me this run as a
  trace" locally would need a collector and a network round trip.
- **Always-on console exporter.** Rejected again: noisy for a CLI whose normal
  output is a report table.
- **Store spans only when no endpoint is configured.** Rejected: it makes
  storage depend on deployment, and a Langfuse user still benefits from local
  history.
- **A separate trace file per run instead of SQLite.** Rejected: the database
  is already the per-run store and joins spans to runs for free.

## Consequences

- Traces work offline; every run keeps its span tree next to its scores.
- The database grows with runs. Spans are small and are pruned with their run;
  a separate retention policy is not needed yet.
- Spans exist only for runs executed by this CLI; `report` does not
  regenerate them.
- ADR 0005's no-table/no-viewer decision is superseded; its OTLP decision
  stands.
