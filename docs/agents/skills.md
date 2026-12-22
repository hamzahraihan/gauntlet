# Gauntlet agent skills

Reusable skills that teach a coding agent to drive Gauntlet. The canonical copies live in [`skills/`](../skills/) in this repo; install one by copying its directory into a client's skills folder.

## Catalog

| skill | use when |
|---|---|
| `gauntlet-eval` | running an eval end to end: validate -> run -> report -> compare, from the CLI or through `gauntlet serve-mcp` |
| `gauntlet-task-spec` | authoring or fixing `suites/<suite>/<task>.yaml` |
| `gauntlet-task-design` | designing a task that discriminates: repo, commit, defect, prompt, protected paths, budgets |
| `gauntlet-runs` | interpreting a report table, `run.json`, or a baseline/compare verdict |
| `gauntlet-profiles` | adding or fixing profiles in `gauntlet.yaml`, or comparing agents fairly |
| `gauntlet-tracing` | spans, `gauntlet trace`, OTLP export and Langfuse setup |
| `gauntlet-mcp-setup` | connecting Gauntlet to an MCP-capable agent as tools |

## Install

Copy `skills/<name>/` into:

- `~/.config/opencode/skills/<name>/` to use it in every project, or
- `.opencode/skills/<name>/` inside one project to scope it there.

Clients discover skills at session start, so restart the session after adding or changing one.

## Format

A skill is a directory with a `SKILL.md`: YAML frontmatter naming it (`name`) and saying when to load it (`description`), then the instructions.

## Writing one

Front-load the description with the words an agent's task will contain; keep the body to steps with completion criteria plus reference consulted on demand. The `writing-for-agents` skill documents the method.
