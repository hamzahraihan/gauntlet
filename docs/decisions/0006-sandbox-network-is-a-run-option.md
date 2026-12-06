# 0006: Sandbox network is an explicit run option, off by default

- Status: accepted
- Date: 2026-12-06

## Context

agentbox runs the agent with no network unless `--net` is passed, so the
verified WSL2 probe could only run `true`/`echo` commands: a hosted model
inside the sandbox cannot reach its API. The fix had to open a network path
without weakening the default, and without ever recording a restriction
that did not actually apply — a run recorded as `sandbox-net: proxy` whose
agent in fact had the host network would be a worse lie than no sandbox at
all.

## Decision

`gauntlet run --sandbox-net MODE` accepts agentbox's four modes — `off`,
`on`, `install`, `proxy` — and is off by default. The mode is a property of
the run's sandbox provider, like the workspace and sandbox kinds: the
runner carries it (`AgentboxWithNet`), argv always passes `--net`
explicitly (off included, so the recorded mode is the mode that ran even
if agentbox's default changes), and the effective mode is recorded in the
run manifest as `sandbox_net` and shown in the report header when present.

Two guards keep the record honest:

- Any non-off mode without agentbox is rejected with exit 2 before the
  run starts. Unset and off keep the existing degraded behaviour on
  Windows, where the agent runs unconfined and the report already says so.
- An empty or unrecognised mode fails closed to off in the runner; the
  CLI validates first, so a typo is a clean exit 2, not a silently
  offline trial.

`compare` treats a changed mode as drift to warn about (`sandbox net
changed: off -> proxy`), in the same class as a changed sandbox — a
warning, not an incomparable cell (ADR 0004). Manifests predating the
field decode as empty; under agentbox that meant agentbox's default, so
comparison normalises empty-under-agentbox to off, and under
`sandbox: none` there is no mode.

`--offline` is unchanged: it governs only whether Gauntlet fetches
repositories, never the agent's network.

## Considered options

- **Per-profile config in `gauntlet.yaml`**: a profile is how an agent is
  invoked, and a hosted profile arguably needs its network mode wherever
  it runs. But the sandbox provider is selected per run today, opening
  the network weakens confinement, and that weakening should be an
  explicit act of the operator starting this run — not a standing
  property of a committed profile that every later invocation inherits
  unseen. It would also need per-trial runner plumbing for one fact. If
  a single suite ever needs a local profile (off) and a hosted profile
  (proxy) side by side, this decision should be revisited.
- **Always pass `proxy`**: safest for hosted models, and the WSL probe's
  agentbox config already carries a proxy allow list. But the allow list
  is per-machine agentbox configuration Gauntlet does not own, and local
  or install-only workloads would gain a network path they never asked
  for. Proxy stays one explicit choice among four.
- **Boolean `--sandbox-net` / `--no-sandbox-net`**: simpler, but `on` is
  not the mode hosted trials want — `proxy` is — and `install` is a real
  fourth behaviour. Passing agentbox's enum through costs one validation
  branch.

## Consequences

- Hosted-model trials inside agentbox are now possible in WSL2
  (`--sandbox-net proxy` or `on`), subject to things Gauntlet does not
  control: Go/Node in WSL, and for proxy the allow list in the machine's
  agentbox config.
- Every sandboxed argv gains an explicit `--net off` by default.
  Behaviour is unchanged; the argv tests pin the new shape.
- A run that needs the network must say so in its invocation, and anyone
  quoting its results can see the mode in `run.json` and the report
  header beside `sandbox: agentbox`.
- ADR 0003's two facts stay two facts. The network mode refines the
  sandbox fact; it does not become a third degradation axis, and `none`
  (unconfined, host network) is never rewritten as a mode.
