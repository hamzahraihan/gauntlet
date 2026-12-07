# 0009: Credentials enter the checkout as declared secret files

- Status: accepted
- Date: 2026-12-07

## Context

A sandboxed agent starts with no credentials. agentbox clears the environment
and gives the process a sandbox-local `HOME`, so the host's auth files and
environment variables are invisible inside a Run (ADR 0006, agentbox ADR
0006). A profile's `env` is applied to the agent process, but agentbox replaces
that environment before the agent starts, so it does not cross the boundary
either.

The only channel Gauntlet controls is the checkout: it is bound into the
sandbox and writable. The working pattern was a task `setup` command that
copied a provider config into the worktree. It works, but it is undeclared
(gauntlet.yaml shows a shell snippet, not a secret), unredacted (nothing stops
the value from being echoed into `setup.log`), and never cleaned up. It also
relies on the setup snapshot to keep the file out of the agent's diff, which
only holds while the agent leaves the file alone: an agent that edits it would
put the secret, old and new, into the stored patch.

## Decision

A profile may declare `secrets`, each one a file in the checkout and a source:

```yaml
profiles:
  - name: opencode-sandbase
    agent: opencode
    command: ...
    secrets:
      - file: opencode.json
        from_env: OPENCODE_SANDBOX_JSON
      - file: .local/share/opencode/auth.json
        from_file: /home/you/.local/share/opencode/auth.json   # literal path, no ~ or $VAR expansion
```

- **Written by the runner, not by a shell.** After the checkout exists and
  before setup runs, so setup may consume them. Parent directories are created
  `0700` and the file is `0600`.
- **Outside the measured diff.** They are written before the post-setup
  snapshot, and restored again right after setup because setup may consume,
  move or rewrite them: the snapshot must match the final tree. After the agent
  exits, every secret is rewritten to its original body before the final
  snapshot, so an edit, truncation or deletion by the agent cannot turn into a
  patch entry carrying the credential. They are removed when the trial ends.
- **Never recorded.** The manifest keeps only the declared file paths
  (`secret_files` in the profile ref). Bodies are never logged, never in
  `run.json`, and never in an error message: a failure names the file and the
  environment variable or source path.
- **Validated early.** The path must be clean and relative, may not escape the
  checkout or live under `.git`, and may not repeat within a profile. Exactly
  one source is required. `from_env` must be a variable name.
- **A missing source is provisioning.** The trial is `not_run` with a reason,
  like a failed setup: the profile did not get to run.
- **Hardened where the agent can interfere.** Writes never follow a symlink:
  an existing file or parent directory is resolved and must stay inside the
  checkout, so a repository or an agent cannot redirect the credential
  elsewhere. After the trial, the stored artifacts (the patch and the step
  logs) are scrubbed of the secret bodies, because an agent can copy or print
  a value it was given even though its file is restored. Only bodies of at
  least 8 bytes are scrubbed: shorter values are left alone because redacting
  them would mangle ordinary text, and a real credential is longer anyway.
  Finally, a process
  that dies without unwinding (a signal, or a panic in another goroutine)
  removes the credential files still live in checkouts before exiting; a
  normal return and a panic in the trial's own goroutine already do.

## Considered options

- **Environment variables only.** They work on an unconfined run and vanish
  under the sandbox, so the same profile would behave differently depending on
  isolation. That is the opposite of what the degradation facts promise.
- **Inlining the value in the command template.** The rendered command is
  recorded in the step log and the trial manifest, and appears in the host's
  process list. A credential must not reach any of those.
- **agentbox's credential proxy.** It injects `[credentials.NAME]` into plain
  HTTP requests through the host-side proxy, but TLS is not intercepted, so an
  HTTPS model API only gets a hostname-filtered tunnel, no injected key
  (agentbox ADR 0018).
- **agentbox-mcp's bootstrap.** Copy the agent's profile and `opencode auth
  export` output into a private directory, then import them into the sandbox
  `HOME` before running. That is the sanctioned pattern for interactive
  agentbox use, but it is OpenCode-specific and needs the agent's own import
  commands. A declared file is agent-agnostic: any agent that reads a config
  file from the worktree works.

## Consequences

- The credential is on disk inside the worktree for the duration of the trial
  and the agent can read it: that is the point, and no sandbox can both hide a
  key from the agent and let the agent use it.
- An agent can still copy the value into its own output or diff. Gauntlet
  scrubs the stored patch and logs, but the scrub is best effort: a value the
  agent re-encodes or splits escapes it. Use scoped, short-lived keys.
- The mechanism is not a vault: `from_file` reads the host path at trial time
  and the host file is the source of truth. Rotation is the host's job.
- On Windows without a sandbox, the same declaration works; `env` remains
  available for ordinary (non-secret) settings.
