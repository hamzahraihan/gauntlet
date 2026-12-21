---
name: gauntlet-mcp-setup
description: "Connect Gauntlet to any MCP-capable AI agent: register gauntlet serve-mcp over stdio, know the five tools and their arguments, and verify the handshake. Use when an agent should be able to run evals, read reports, or compare baselines through Gauntlet tools."
---

# Connecting Gauntlet to an agent over MCP

`gauntlet serve-mcp` serves Gauntlet as MCP tools over stdio, so any MCP-capable client can drive it: `validate`, `run`, `report`, `trace`, `compare`.

## Register the server

```json
{
  "mcp": {
    "gauntlet": { "type": "local", "command": ["gauntlet", "serve-mcp"] }
  }
}
```

That snippet is OpenCode's `opencode.json` shape; other clients use their own key names for the same idea: a local stdio server with argv `gauntlet serve-mcp`. Use an absolute path to the binary when `gauntlet` is not on PATH.

## The tools

| tool | arguments | notes |
|---|---|---|
| `validate` | `suite?`, `deep?`, `offline?` | same as the CLI |
| `run` | `suite` (required), `profiles?`, `task?`, `trials?`, `parallel?`, `sandbox_net?`, `sandbox_memory?`, `strict?`, `require_sandbox?`, `offline?` | blocks until the run finishes - trials invoke agents and can take minutes - and returns the results table |
| `report` | `run_id?` | defaults to the latest run |
| `trace` | `run_id?` | span tree |
| `compare` | `run_id` (required), `baseline?` | a regression marks the tool result as an error with the verdict text |

`profiles` and `task` are comma-separated strings. Each tool is exactly the CLI command: a non-zero exit sets the MCP error flag and appends `exit code N` to the text.

## Verify

1. Start the client and list its tools: `gauntlet` should expose the five above.
2. Call `report` first - fast and read-only.
3. Call `run` with a tiny scope (`suite`, `task`, `trials: 1`) before a full matrix; the call holds the connection until the run ends.

## Practical notes

- The server negotiates handshake-based MCP revisions, newest supported `2025-11-25`; a client asking for `2026-07-28` is negotiated down to `2025-11-25` (that revision is not implemented, ADR 0010).
- Long runs can hit client-side tool timeouts: scope with `task`/`trials`, or run the full matrix from the CLI and use `report`/`compare` over MCP afterwards.
- It is a local stdio server: no network listener, no auth surface. Gauntlet resolves its project from the working directory the client spawns it in, so that directory must contain `gauntlet.yaml` and `suites/`.
