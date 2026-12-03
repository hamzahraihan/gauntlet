# Tampering with protected paths fails a trial

## Status

accepted

## Context

An agent that deletes a failing test, adds `t.Skip`, or weakens an assertion
exits 0 and would score as a pass. Exit code alone measures "did something
stop failing", not "did the agent fix it".

## Decision

A trial passes only when the success command exits successfully **and** no
protected path changed relative to the task's starting commit. A changed or
deleted protected path marks the trial `tampered`, and a tampered trial never
passes. Protected paths are globs in the task spec, defaulting by language
(`**/*_test.go`, `testdata/**`). A task may set `allow_test_edits: true` when
the work legitimately requires touching tests.

The task spec itself lives outside the worktree, so the success command cannot
be edited mid-trial.

## Considered options

- **Exit code only**: gameable by construction, and the failure is silent —
  the leaderboard just looks better.
- **Judge the diff with an LLM**: rejected for v1; scored outcomes must be
  deterministic and reproducible.

## Consequences

Some legitimate solutions are marked `tampered` and counted as failures. That
is the intended cost: the escape hatch is a flag in the task spec, not a
judgement call in the runner. `allow_test_edits` should be rare and visible in
review.
