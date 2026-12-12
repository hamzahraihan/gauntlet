# Langfuse live verification + recorded export fact

Grill decisions (user, this session): (1) polish gap = live verification, not attr redesign or docs-only; (2) target = Langfuse Cloud via OTEL_* env the user sets at run time (no keys handled by workers); (3) export failures become a recorded fact on the run, house degradation pattern, not stderr-only and not a hard-fail flag; (4) ADR 0013 attribute shape frozen for verification, reopen only on Cloud evidence; (5) build branch = implement here.

Current facts (approved langfuse-scout, plan retro-langfuse): exporter is bare otlptracehttp.New(ctx) at internal/trace/trace.go:116-121, headers/timeouts delegated to SDK env, 10s shutdown timeout :126-130; export failures stderr-only at cmd/gauntlet/main.go:51-59, unrecorded; attr map dual-write langfuse.* per docs/decisions/0013-langfuse-span-attributes.md:19-39; README cloud setup README.md:191-201; attr tests internal/run/run_test.go:124-153 and internal/trace/langfuse_test.go.

Standing constraints (every node): free models only; write only inside your writes set in your worktree; never handle or request cloud keys/secrets; evidence bar (exact command, exit, output); do not commit or push (orchestrator commits branch on report); ADR 0013 file is protected this run.

Graph:

```guild-graph
nodes:
  - id: lf-scout
    role: scout
    tier: standard
    goal: "Design the recorded export fact with least invention, read-only: trace export lifecycle in internal/trace/trace.go (setup, shutdown, where errors surface); where the run manifest is built/written (internal/run, internal/store types) and how cmd/gauntlet/main.go:51-59 receives export errors today; which recorded-fact shape fits the house pattern (compare workspace/sandbox degradation facts on manifest/trials): field name, placement run-level vs trial-level, values for ok/failed/disabled, failure detail redaction per AGENTS untrusted-text rule; existing manifest/run tests this change ripples into; capture-server test design with stdlib httptest receiving OTLP/HTTP and asserting langfuse.* attrs and ingestion header handling, no new deps; exact Cloud verification procedure from README.md:191-201 (endpoint var, ingestion-version header, auth header form) as a user-run checklist. Recommend one concrete design with file:line evidence. Write nothing."
  - id: lf-record
    role: construct
    tier: standard
    maxAttempts: 2
    goal: "Implement the lf-scout design: record the trace export outcome as a fact on the run (ok/failed/not-configured or scout-recommended equivalent, detail sanitized), visible in run/report output paths the scout identified, following existing degradation-fact conventions. Tests: unit coverage for the fact in each state plus a local httptest capture-server test proving a real OTLP/HTTP payload arrives with langfuse.* attributes and the recorded fact flips correctly on receiver failure. Update README.md Langfuse section with the user-run Cloud verification checklist (exact OTEL_* env incl. endpoint and ingestion-version header, one small suite run, expected trace name '<suite> run <run-id>' in Cloud UI, expected manifest export fact) and update .gauntlet/HANDOFF.md in the worktree (seed from main tree copy if absent there) with grill decisions and the pending user-run Cloud step. No new dependencies. Do not touch docs/decisions (ADR 0013 frozen). Do not handle cloud keys."
    writes: ["internal/model/**", "internal/trace/**", "internal/run/**", "internal/store/**", "internal/reporter/**", "cmd/gauntlet/**", README.md, GLOSSARY.md, .gauntlet/HANDOFF.md]
    protected: ["docs/decisions/**", go.mod, go.sum]
    done: go test ./...
    dependsOn: [lf-scout]
```
