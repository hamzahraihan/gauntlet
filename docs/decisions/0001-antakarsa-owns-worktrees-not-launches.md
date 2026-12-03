# Antakarsa owns worktrees, Gauntlet owns launches

## Status

accepted

## Context

Gauntlet must reuse Antakarsa for workspace management rather than reimplement
it, and Antakarsa's `create-task` already takes a prompt and an `--agent` and
starts the agent itself. Taking that path would have made Antakarsa the launcher.

## Decision

Gauntlet calls Antakarsa only for the worktree lifecycle — `create-task`,
`list-tasks`, `wait`, `get-diff`, `kill-task`, all with `--json` — and reads
`worktree_path` from the result. Gauntlet then spawns the profile command
itself inside that worktree.

## Considered options

- **Delegate launch to Antakarsa**: fewer moving parts, but Antakarsa's
  `--agent` names an agent, not a model, flags and environment. Gauntlet's
  entire comparison axis is profiles, so model variants would need new
  Antakarsa config for every profile. Rejected.
- **Bypass Antakarsa in v1**: fastest to build, but duplicates worktree
  management that the ecosystem rules forbid duplicating.

## Consequences

If Antakarsa has no worktree-only mode, that is a small upstream patch, not a
Gauntlet fork. Gauntlet is responsible for killing the agent process it
started; Antakarsa is responsible for removing the worktree.
