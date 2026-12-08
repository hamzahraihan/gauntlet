# 0010: The MCP server is written in Go

- Status: accepted
- Date: 2026-12-08

## Context

AGENTS.md planned the MCP server in TypeScript with the official MCP SDK,
"later". Since then the CLI grew complete in Go and ships as one static
binary; a TypeScript server would add a second toolchain and a Node runtime to
a machine that deliberately keeps builds light. The protocol surface actually
needed is small: the stdio transport is newline-delimited JSON-RPC 2.0, and a
server that only exposes tools implements `initialize`, `tools/list`,
`tools/call` and `ping`. Dispatching those tools through the same CLI entry
point a human uses also means the server cannot drift from the commands.

The 2026-07-28 revision replaced the initialize handshake with per-request
`_meta` version negotiation and a `server/discover` RPC. Clients that speak
the older handshake revisions remain interoperable by the specification's own
backward-compatibility path.

## Decision

`gauntlet serve-mcp` is implemented in Go, in `internal/mcp`:

- **stdio transport**, speaking the handshake-based revisions `2024-11-05`
  through `2025-11-25`. The client's version is echoed when supported, and the
  newest supported version is the fallback.
- **Three tools** — `validate`, `run`, `report` — mapped one-to-one onto CLI
  arguments and dispatched through the CLI's own entry point with captured
  output. `stdout` carries only protocol messages; everything a command prints
  becomes the tool result text, and a non-zero exit sets `isError`.
- **No new dependency.** The protocol code is a few hundred lines on the
  standard library.

## Considered options

- **TypeScript with the official SDK**: the best protocol coverage, but a
  second toolchain, an npm dependency tree, and either duplicated Gauntlet
  logic or a subprocess wrapper around the Go binary anyway.
- **Shelling out to the `gauntlet` binary from a thin server**: keeps the
  server language-independent, but requires the binary on `PATH` and round-
  trips output through text. In-process dispatch keeps exit codes and output
  exact, and works from a single binary.

## Consequences

- One binary serves the CLI and the MCP server; no Node runtime is needed.
- The 2026-07-28 revision (per-request `_meta` version negotiation,
  `server/discover`) is not implemented. A client that requires it must fall
  back to a handshake revision; revisit when a client we care about drops the
  handshake.
- Tool calls are handled serially, and `run` can block the loop for minutes.
  That is acceptable for one local client; concurrency can be added later if a
  real client needs it.
- The MCP surface is exactly the CLI, so new commands become new tools with a
  schema and a test each.
