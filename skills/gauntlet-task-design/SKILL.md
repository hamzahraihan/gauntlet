---
name: gauntlet-task-design
description: "Design a Gauntlet eval task that discriminates: choose the repo commit, defect, prompt, protected paths, budgets and trial count. Use when creating a new task or when a task passes everything or nothing."
---

# Designing a Gauntlet task

A task is a measurement instrument. Before writing YAML (that is the gauntlet-task-spec skill), decide what the task measures and whether it can tell agents apart.

## Start from the question

Name the capability under test (a bugfix in unfamiliar code, an API migration, a spec from a doc). A task every agent passes and a task no agent passes measure the same thing: nothing. The useful band is where agents disagree.

## Choose repo and commit

- Small, self-contained repo with a fast, offline test command; prefer MIT-licensed public repos (they are shareable fixtures).
- Pin a full 40-character SHA. The starting commit must be green on its own tests and red on the success command: `gauntlet validate <suite> --deep` proves it by rejecting tasks that already pass.
- Avoid repos whose tests need network, a service, or a long build.

## Choose the defect

- One clear defect, fixable in source without editing tests.
- Prefer defects where the obvious fix is wrong (edge case, aliasing, off-by-one): shallow tasks separate models only by speed.
- Make it discoverable from the failing test, not from a comment that names the fix.

## Write the prompt

- State the goal and the constraints, not the solution: "an empty string must return no tokens", not "add a length check in Tokens".
- Match the success command: if the prompt says "do not edit tests", protect the tests.
- Mention what the agent cannot infer (which package, compatibility requirements), nothing it can read.

## Protect and budget

- `protected` covers everything that must not change for the pass to be meaningful; the language defaults (test files, testdata) are usually right.
- `allow_test_edits: true` only when the task legitimately needs test changes, and say why in review.
- `budgets.wall_time` must fit the slowest profile you care about, or timeout becomes the measurement (which is sometimes the point: say so); `max_cost_usd`/`max_tokens` are enforced only when the agent reports them.

## Calibrate

1. `gauntlet validate <suite> --deep` - red before an agent runs.
2. `gauntlet run <suite> --task <id> --trials 1` per profile - wiring check.
3. `gauntlet run <suite> --task <id> --trials 3` - a verdict needs N >= 3; fewer is `insufficient trials`.
4. Read with the gauntlet-runs skill: 3/3 for everyone means too easy; 0/3 with timeouts means check the budget before calling it too hard; inconsistent results mean a nondeterministic success command.

## Suite composition

Mix easy, medium and hard tasks; one task per capability; name each by its defect, not by the model that happened to fail it.
