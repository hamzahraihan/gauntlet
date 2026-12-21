---
name: gauntlet-task-spec
description: "Author or fix a Gauntlet task spec (suites/<suite>/<task>.yaml): fields, protected paths, budgets, and the red-before-green check. Use when adding an eval task or when gauntlet validate rejects a spec."
---

# Authoring a Gauntlet task spec

One YAML file per task at `suites/<suite>/<task>.yaml`. The `id` must equal the filename stem (`go-empty-input` in `go-empty-input.yaml`); a mismatch is rejected because run ids and reports refer to the task by id.

## Template

```yaml
schema: 1
id: go-empty-input
repo: https://github.com/hamzahraihan/gauntlet-fixtures   # URL or local path
commit: 0d85c7e16f0f912a2b5597ec2bad65ca998c2ff5          # full 40-char SHA
prompt: "Fix parser.Tokens: an empty string must return no tokens. Do not edit tests."
setup:                       # optional; runs before the agent
  command: "go mod download"
  timeout: 120s
success:
  command: "go test ./parser"
  timeout: 180s
protected:
  - "**/*_test.go"
budgets:
  wall_time: 8m              # required; enforced live
  max_cost_usd: 0.50         # optional
  max_tokens: 100000         # optional
tags: [go, bugfix]
```

## Field rules

| field | rule |
|---|---|
| `schema` | must be `1` |
| `id` | lowercase words joined by hyphens; equals the filename |
| `repo` | http(s) URL or local path |
| `commit` | full 40-character SHA; branch, tag and short SHA are rejected because they drift |
| `prompt` | required; the agent's whole brief - say what to change and what not to touch |
| `setup` | optional step; failure => `not_run`; its output is never counted in the agent's diff |
| `success` | required step; exit 0 is necessary, not sufficient |
| `timeout` | duration with units (`300s`, `15m`); bare numbers rejected; default 300s |
| `protected` | globs relative to the repo root |
| `allow_test_edits` | `true` disables tamper detection; rare and obvious in review |
| `budgets.wall_time` | required, positive; exceeding it kills the trial as `timeout` |
| `budgets.max_cost_usd`, `max_tokens` | optional, positive; checked after the trial only if the agent reported cost |
| `tags` | free-form, non-empty |

`protected` left out defaults to the union of common test conventions: `**/*_test.go`, `testdata/**`, `**/*.test.ts(x)`, `**/*.test.js(x)`, `**/*.spec.ts(x)`, `**/*.spec.js(x)`, `**/__tests__/**`. Over-protecting is recoverable; under-protecting silently lets an agent delete the thing that was supposed to fail.

A profile may tighten budgets, never widen them; `validate` rejects widened budgets. The spec lives outside the worktree, so an agent cannot edit its own success command.

## Workflow

1. Write the spec so the starting commit is **red**: the success command fails there.
2. `gauntlet validate <suite>` - schema and offline checks.
3. `gauntlet validate <suite> --deep` - provisions the checkout and rejects a task that already passes. Done when this exits 0.
4. `gauntlet run <suite> --task <id> --trials 1` - confirm an agent can go green.

## What makes a good task

- One clear defect, fixable without editing tests.
- Red for the right reason, and green only after a correct fix - not after deleting or weakening the check.
- Prompt, protected paths and success command agree: if the prompt says "do not edit tests", protect the tests.
