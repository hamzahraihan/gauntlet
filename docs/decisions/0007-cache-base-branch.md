# 0007: Park the source cache on a local branch, not a detached HEAD

- Status: accepted
- Date: 2026-12-06

## Context

Gauntlet parks each repository cache at the task's full commit and creates a
fresh worktree from it for every trial. The cache was previously left in
detached HEAD. Antakarsa, however, derives a new task worktree's base from
`git rev-parse --abbrev-ref HEAD` and rejects a detached repository with
`repository is in detached HEAD; set a base branch` (verified on both the
handoff-era and current Antakarsa builds). The opt-in integration test passed
because it uses a throwaway repo on a normal branch, so it did not catch this.
In a real run every trial became `not_run` before the agent started, while
the manifest still correctly recorded `workspace: antakarsa`.

## Decision

`source.Resolver` now parks each cache on a dedicated local branch
`gauntlet-base` whose tip is exactly the task commit, using
`git checkout --force -B gauntlet-base <commit>`. This preserves the
invariant that a cache is never ahead of or behind the task commit — the
worktree-HEAD check and the plain-git fallback work unchanged — while giving
Antakarsa a base branch it accepts. The branch name is fixed because each
cache directory already names one repository and one commit; `-B` resets it
on reuse, and `--force` clears leftovers from interrupted preparation.

A workspace provider may create trial branches from `gauntlet-base`; it must
never commit to the cache itself.

## Considered options

- Add a `--base-branch` flag upstream in Antakarsa. Not available in either
  build we tested, and waiting on another repository would block the v1
  integration.
- Downgrade Antakarsa to a version that tolerated detached HEAD. Both builds
  we tested reject it, so there was no such version to pin.
- Attach the cache inside the Antakarsa provider only. That would mutate
  shared state during a run and race across parallel trials, and would hide
  the same failure from any future provider with the same requirement.

## Consequences

Source tests now assert the cache branch as well as its HEAD. No task spec,
manifest field or score changes: workspace kind remains `antakarsa`, and
`not_run` trials stay visible when provisioning fails for other reasons.
