---
name: gauntlet-tracing
description: "Trace a Gauntlet run: spans, gauntlet trace, OTLP export and Langfuse setup. Use when a run needs observability, when traces are missing from Langfuse, or when reading a span tree."
---

# Tracing Gauntlet runs

Every run records OpenTelemetry spans for **run -> trial -> success-command**. Spans are always stored locally in SQLite with the run, so tracing works offline; they also export over OTLP/HTTP when an endpoint is configured. Agent-step and tool-call spans wait for a profile with a structured output mode (v1 limitation).

## View locally

```sh
gauntlet trace            # span tree of the latest run
gauntlet trace <run-id>
```

The TUI shows the same tree with `x` on a run report.

## Export to Langfuse (or any OTLP backend)

```sh
export OTEL_EXPORTER_OTLP_ENDPOINT=https://cloud.langfuse.com/api/public/otel
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Basic <base64 of pk-lf-...:sk-lf-...>,x-langfuse-ingestion-version=4"
gauntlet run <suite> ...
```

- `OTEL_EXPORTER_OTLP_ENDPOINT` is a base URL: the SDK appends `/v1/traces`. For Langfuse's full path, set `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=https://cloud.langfuse.com/api/public/otel/v1/traces` instead.
- Langfuse auth is the public/secret key pair base64-encoded, plus `x-langfuse-ingestion-version=4`.
- `OTEL_SDK_DISABLED=true` turns tracing off entirely.
- The outcome is recorded as `trace_export: ok | failed | disabled` on `run.json` and in the report header: check it before hunting for missing traces.

## What appears in Langfuse

One trace named `<suite> run <run-id>`: suite and run id are filterable on every span, task and profile appear on trial and success-command spans, outcome on trial spans, and failed trials are marked at error level.

Only summaries are exported: names, outcomes, counts, and token/cost totals when the agent reported them. Never prompt text, diff text or command strings, and host paths in trial reasons are redacted. Keep it that way when adding attributes (ADR 0011 for local tracing, ADR 0013 for the Langfuse attribute map).

## Troubleshooting

| symptom | check |
|---|---|
| no spans in Langfuse | `trace_export` in the report header; endpoint path (`/v1/traces` vs full path); headers and key encoding |
| `trace_export: failed` | endpoint reachable over the network; verify with a working OTLP collector |
| `trace_export: disabled` | `OTEL_SDK_DISABLED` is set |
| no local tree | run id wrong; `gauntlet runs` lists them |
