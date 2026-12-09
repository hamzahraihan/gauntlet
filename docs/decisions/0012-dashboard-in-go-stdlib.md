# 0012: The dashboard is a Go stdlib HTTP server, not a React app

- Status: accepted
- Date: 2026-12-09

## Context

AGENTS.md planned the dashboard as "later: optional small React app". The
roadmap has reached that item. The project's constraints are a modest laptop
(16GB RAM, HDD, WSL2), light builds and no heavy toolchains, and the data is
already rendered by `internal/report` (terminal table, Markdown, JSON, HTML and
the multi-run results page).

## Decision

Serve the dashboard from a new `internal/dashboard` package built only on
`net/http`:

```
gauntlet dashboard [--addr HOST:PORT] [--suite NAME] [--limit N]
```

It is read-only and exposes:

- `GET /` - the results page for the newest runs
- `GET /run/{id}` - one run's report
- `GET /api/runs` - the same runs as JSON

It reuses the report renderers, so the web view and the terminal output cannot
drift apart.

## Considered options

- A React SPA (the original AGENTS.md sketch): rejected for now. It adds an npm
  toolchain, a build step and a second language for a read-only view of data
  the Go binary can already render.
- Static files only (`gauntlet results`): kept as a complement, since it is
  useful for publishing, but it cannot browse a live store.
- A separate TypeScript service: rejected for the same reasons as the SPA.

## Consequences

- No new dependencies; the dashboard ships in the same static binary.
- The UI is plain HTML and CSS from the report templates: enough to browse
  runs, not an interactive analytics app.
- `/api/runs` is the seam if a richer UI is ever wanted: a React app can be
  added later without changing the backend.
