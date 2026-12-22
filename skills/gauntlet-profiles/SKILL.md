---
name: gauntlet-profiles
description: "Write or fix Gauntlet agent profiles in gauntlet.yaml: command templates with {{prompt_file}} and {{workdir}}, env, secrets, per-profile budgets, and fair model comparison. Use when adding an agent or model to compare, or when a run says a profile executable is missing."
---

# Authoring Gauntlet profiles

A profile is one non-interactive way to invoke an agent: a command template plus optional env, secrets and budgets. Gauntlet spawns it once per trial and treats process exit as completion. One profile per agent/model combination; a run compares every profile against the same tasks.

## Shape (gauntlet.yaml)

```yaml
schema: 1
defaults:
  trials: 3
  parallel: 2
profiles:
  - name: opencode-iceman        # lowercase slug, unique
    agent: opencode             # label for the agent family, recorded in the manifest
    command: 'opencode run --standalone --archived --agent build --model provider/model --auto --file "{{prompt_file}}" "Complete the task in the attached file."'
    env:
      - KEY=VALUE
    secrets:                    # credential files delivered into the checkout
      - file: .config/auth.json # clean relative path, forward slashes, not under .git
        from_env: AUTH_JSON     # or from_file: /path/on/host
    budgets:                    # may tighten the task's budgets, never widen them
      wall_time: 10m
      max_cost_usd: 1.00
      max_tokens: 200000
```

What validation enforces: at least one profile; unique lowercase-slug names; `agent` and `command` required; the command must contain `{{prompt_file}}` (`{{workdir}}` is the other known placeholder, and any other placeholder is rejected); `env` entries are `KEY=VALUE`; each secret declares exactly one of `from_env` or `from_file`; durations carry units (`300s`, `10m`).

`gauntlet validate` also checks that the first token of each command is an executable on this machine (PATH or a path). Config loading itself stays lenient, so a profile for another machine still loads.

Profiles can also live in the global config at `<home>/.gauntlet/gauntlet.yaml` (on Windows, `C:\Users\<you>\.gauntlet\gauntlet.yaml`). It is the base layer: the project's `gauntlet.yaml` overrides it, and profiles merge by name with the project winning. An explicit `--config PATH` bypasses the global layer entirely.

## Comparing agents fairly

- Pin the agent, not just the model. The shipped OpenCode profiles use `--agent build`: a user-level agent plugin can give its own agents a different model and fall back mid-session, silently invalidating the comparison.
- `--standalone` gives each trial a private server so parallel trials do not contend in one shared background service; `--archived` keeps scripted sessions out of the session list.
- Hold task, trials and budgets constant; vary one thing at a time.
- Free-tier quota is per provider and disappears without warning. A near-instant `failed` with `Error: Free usage limit reached` in `agent.log` is quota, not a model verdict. Keep more than one profile with live quota.
- Sandbox network and memory are run-level flags (`--sandbox-net`, `--sandbox-memory`), not profile fields. Inside agentbox the environment is scrubbed, so credentials belong in `secrets`: delivered 0600 before setup, restored before the final snapshot, deleted afterwards, with only paths recorded.

## Workflow

1. Add or edit the profile.
2. `gauntlet validate` - config and executable checks. Done when it exits 0.
3. `gauntlet run <suite> --profiles <name> --task <one> --trials 1` - prove the profile completes a trial.
4. Scale to `--trials 3` with several profiles, then read the report with the gauntlet-runs skill.
