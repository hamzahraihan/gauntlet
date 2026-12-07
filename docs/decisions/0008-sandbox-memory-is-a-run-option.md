# 0008: Sandbox memory is an explicit run option, unset by default

- Status: accepted
- Date: 2026-12-07

## Context

A sandboxed hosted trial was impossible with the defaults. agentbox budgets
`2 GiB` per Run by default and charges each process its `VmSize`, summed over
descendants, not its resident memory. A trivial `opencode` run reserves about
`18 GiB` of address space (measured on WSL2 with OpenCode 2.4.3), so every
trial died as `budget_exceeded` — in 240 ms on the released agentbox v0.2.0 —
with no diff. The only workaround was editing `memory_limit` in the machine's
agentbox config, which is invisible in the run manifest: a run could be
recorded as clean while the host config, not the run, had made it possible.

agentbox gained the missing piece in ADR 0021: `--memory-limit` now also
creates a per-Run cgroup (`memory.max`, `memory.swap.max=0`,
`memory.oom.group=1`) and reports an OOM kill as a `limit_hit` with exit
`123`. Where cgroup delegation is absent it falls back to the summed-`VmSize`
observer and says so on stderr. Either way the flag is the only per-run way to
state the budget.

## Decision

`gauntlet run --sandbox-memory SIZE` accepts a byte size (`48GiB`, `512MiB`,
`1500MB`, or plain bytes) and passes it to agentbox as `--memory-limit`:

- **Unset by default.** No flag is passed, agentbox's own default applies, and
  the manifest records no budget (`sandbox_memory_bytes` omitted). Gauntlet
  does not invent a number: the right value depends on the agent's runtime, and
  a commit-time constant would be wrong for the next agent.
- **Explicit zero is rejected.** agentbox reads `0` as unlimited. That is a
  real choice, but reaching it by typo or by an empty variable would remove a
  safety budget silently, so the CLI asks for the flag to be omitted instead of
  honouring `0`.
- **Recorded, shown, and compared.** The effective budget is stored in the
  manifest as `sandbox_memory_bytes` (exact bytes, displayed as `48GiB`) and
  appears in the report header after `sandbox-net`. `compare` warns
  `sandbox memory changed: default -> 48GiB` as drift, never as an
  incomparable cell — the same class as a changed network mode (ADR 0006).
- **Refused without agentbox.** A budget is rejected with exit 2 when the run
  falls back to `sandbox: none`, for the same reason a non-off network mode is:
  recording a limit nothing enforced is worse than recording none.

## Considered options

- **A default in `gauntlet.yaml`**: budgets there are task-scoped and a profile
  may only tighten them. Memory is a property of the machine and the sandbox
  provider, like the network mode, and belongs to the invocation.
- **Always pass a Gauntlet default (e.g. `48GiB`)**: removes the host-config
  step entirely, and one number would then be baked into every run ever
  compared. It also cannot be right in both worlds: against a cgroup
  `memory.max`, `48GiB` is no ceiling at all on an 8 or 16 GiB machine, while
  without cgroups it is precisely the value that clears bun's reservation. The
  operator knows which build and machine they have; Gauntlet does not.
- **An unlimited (`0`) default**: a sandbox that cannot be pushed out of memory
  is a weaker sandbox. The point of `--require-sandbox` is confinement, and a
  memory budget is part of it.
- **Passing agentbox's other limits too** (`--cpu-limit`, `--process-limit`,
  `--file-size-limit`, `--max-files-changed`): the same plumbing would carry
  them, but none blocked a real trial, and each needs its own default decision.
  Memory was the one that made the sandbox unusable.

## Consequences

- A hosted sandboxed trial now needs `--sandbox-net proxy --sandbox-memory
  SIZE` on this WSL2 machine, with `SIZE` above bun's reservation.
- The host agentbox config no longer needs a `memory_limit` edit, and a run
  that relied on one now says so in `run.json`. Verified on the released
  agentbox v0.2.0 with the config left at its defaults: the same cell scores
  `budget_exceeded` at 240 ms without the flag and passes 3/3 at `48GiB` with
  it.
- `sandbox_memory_bytes` is additive in the manifest: older runs decode as
  zero, which `compare` renders as `default`.
- **The flag means different things on different agentbox builds.** v0.2.0
  predates agentbox's cgroup cap (its ADR 0021), so `--memory-limit` there only
  sets the summed-`VmSize` observer and a per-process `RLIMIT_AS`: the number
  is a virtual-address-space budget, which is why `48GiB` reads absurdly large
  against an 8 GB machine and still holds only a reservation, not usage. On a
  build with cgroup delegation the same flag becomes `memory.max` against
  resident memory. Gauntlet passes one number and records it either way; it
  does not claim which enforcement path ran, because it cannot tell.
- Because that difference is invisible in a manifest, the budget is not a
  safety number to tune by feel. It is the ceiling that lets the agent's
  runtime start at all; `--strict`, protected paths and `--require-sandbox`
  still carry the safety story.
