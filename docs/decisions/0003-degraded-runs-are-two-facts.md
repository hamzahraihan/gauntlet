# Degraded runs are allowed by default and recorded as two facts

## Status

accepted

## Context

The workspace manager (Antakarsa) and the isolation layer (agentbox) fail
independently. agentbox is Linux-only (bubblewrap + Landlock), while the
development machine is Windows, so confinement exists only under WSL2 or CI.
Requiring both would block all development on the laptop; requiring neither
would let a report imply safety it never had.

## Decision

Both degradations are permitted by default, announced loudly on stderr, and
recorded as two independent facts on the run manifest and on every trial:

- `workspace: antakarsa | git-worktree`
- `sandbox: agentbox | none`

Both appear in the report header and in `run.json`. `--require-sandbox` turns
either degradation into a hard failure, for CI and WSL2 runs where safety is
expected.

## Considered options

- **Single `unsandboxed` flag**: loses the distinction between a real worktree
  with no confinement and a bare checkout with no confinement. Those are
  different risks and different bugs.
- **Hard-fail when either is missing**: honest, but blocks v1 development on
  the machine it is being written on.
- **Silent fallback**: the failure mode this project exists to avoid.

## Consequences

Every result carries enough context to be read honestly a month later, and
nobody can quote a pass rate without also seeing what isolation it was earned
under. agentbox's denial feed is known to be incomplete (its own ADR 0009), so
violations are displayed as data and fail a trial only under `--strict`.
