# 0005: Tracing exports over OTLP, not into SQLite

- Status: accepted
- Date: 2026-12-04

## Context

v1 records every trial's outcome, duration, diff and violations in SQLite, and
also promises OpenTelemetry spans for the run, each trial and the success
command. The obvious question is where spans live. A local span table would
duplicate what `trials` and `detail_json` already hold, add a queue and a
pruning policy, and still not answer "show me this run as a trace" without a
viewer. The stated consumer is Langfuse over OTLP.

## Decision

Spans are exported over OTLP/HTTP when `OTEL_EXPORTER_OTLP_ENDPOINT` or
`OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is set. With neither set, the tracer
provider is a no-op and no network call is attempted, so tests and local runs
stay offline. SQLite remains the score store: runs, trials, baselines and the
per-trial step detail. v1 has no spans table and no local viewer.

## Considered options

- **SQLite span table.** Rejected for v1: duplicates trial detail, needs
  pruning, and a viewer before it is useful.
- **Always-on console exporter.** Rejected: noisy for a CLI whose normal output
  is a report table.
- **OTLP/gRPC.** Deferred; HTTP is enough for Langfuse and keeps the client
  smaller.

## Consequences

- Tracing is a deployment choice: CI or a laptop points the standard OTel
  environment variables at a collector to get traces.
- The offline guarantee holds: no endpoint, no exporter.
- If a local trace viewer becomes a requirement, spans must be persisted or the
  viewer must read OTLP; ADR 0005 has to be revisited.
