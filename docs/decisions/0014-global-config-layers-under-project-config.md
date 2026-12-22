# 0014: Layer a global config under the project config

- Status: accepted
- Date: 2026-12-22

## Context

Every project carries its own `gauntlet.yaml`, but profiles (agent command,
model, flags) are largely the same across projects, so each new file repeated
them and the copies drifted. There was no way to keep one set of profiles for
every project while still allowing a project to override it.

## Decision

Gauntlet reads `<home>/.gauntlet/gauntlet.yaml` (on Windows,
`C:\Users\<you>\.gauntlet\gauntlet.yaml`) as a base layer under the project
`gauntlet.yaml`. The effective config is the global file first, then the
project file:

- Project values override global ones.
- Profiles merge by name: a project profile replaces the global profile with
  the same name, and global profiles with no project counterpart remain.
- `--config PATH` loads one explicit file and bypasses the global layer
  entirely.

Suites (`suites/`) and run state (`.gauntlet/`) stay per project: the global
file holds configuration only.

## Considered options

- Keep one full config per project (status quo): repeats profiles and lets
  them drift apart.
- Use a single global config only: loses per-project overrides.
- Merge every list, not just profiles: order and intent become ambiguous;
  profiles are the only list with a natural key.

## Consequences

- The effective config is global + project; the run manifest's `config_hash`
  covers both files, so a change in either one shows up as a changed config.
- Relative paths in a global profile resolve against the working directory,
  not the home directory, so a global profile behaves like one written in the
  project.
- A broken global file fails every project until it is fixed; `--config` is
  the escape hatch.
