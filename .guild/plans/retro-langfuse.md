# Retro tips + Langfuse grill grounding

Context: TUI shipped and pushed (main at f994ae6; a5dbaf1 feat TUI, f994ae6 fix hardening). User approved the presented plan: Phase A retro (two proposed AGENTS Working tips; candidates 3-4 no change), then Phase B grill-with-docs on Langfuse integration polish (roadmap item 1 in AGENTS.md). This graph covers Phase A implementation plus read-only grounding for Phase B; the Langfuse decisions themselves are the user's and happen after this graph finishes.

Standing constraints (every node): free models only; Windows system dirs read-only, write only inside C:\go-projects\gauntlet per your writes set; evidence bar (exact command, exit status, output) before claiming done; do not commit or push.

Graph:

```guild-graph
nodes:
  - id: retro-scout
    role: scout
    tier: standard
    goal: "Verify retro evidence in the current tree (main at f994ae6): AGENTS.md Working tips does not already contain (a) keeping the returned model from send() in TUI tests (discarding it drops gen/pendingNotice increments, which caused 3 test failures during S6) or (b) reviewing git diff --cached hunk-by-hunk when unrelated WIP is present (docs commit 5697d10 pulled pre-existing TUI doc hunks along); internal/tui/tui_test.go no longer discards the returned model that way; git show 5697d10 stat matches that account; .gauntlet/HANDOFF.md records only deferred review nits N1-N8 plus wording mismatches as remaining. Report file:line evidence for each claim. Write nothing."
  - id: langfuse-scout
    role: scout
    tier: standard
    goal: "Ground the Langfuse polish grill in current code and docs: locate ADR 0013 (docs/decisions) and summarize its langfuse.* attribute map exactly; find README Sending traces to Langfuse section (cloud base URL, ingestion-version header, OTEL_EXPORTER_OTLP_TRACES_ENDPOINT full-path var); find the OTLP export setup code (which file builds the exporter from OTEL_* env, headers, timeouts) and where export failures go today (silent, stderr, or recorded on the run/trial); find tests asserting the attribute map (internal/run/run_test.go) and the offline gauntlet trace path (ADR 0011). Then list the decision frontier for the user grill: (1) which gap polish targets, (2) live target cloud vs user-named self-hosted (this machine has no container runtime, so live verification needs a named target) vs local capture-server done-bar, (3) export-failure surfacing, (4) keep ADR 0013 span names/types or reopen, (5) build branch prototype/to-spec/implement-here. Report file:line evidence. Write nothing."
  - id: retro-tips
    role: construct
    tier: standard
    maxAttempts: 2
    goal: "Apply the approved retro outcome. In AGENTS.md Working tips, append two one-line tips in existing style near related tips: (a) in TUI tests keep the model returned by send() (m, cmd = send(...)); discarding it silently drops state increments such as trace/compare gen and pendingNotice. (b) before committing while unrelated WIP is present, review git diff --cached hunk-by-hunk; git add -p discipline (docs commit 5697d10 pulled pre-existing TUI doc hunks into a docs-only commit). Then update .gauntlet/HANDOFF.md: retro done with commit-state note, candidates 3 (HANDOFF/review loop keep) and 4 (slow full suite already covered by fast-loop tip) recorded as no-change, deferred N1-N8 unchanged. Touch no other files. Do not commit or push."
    writes: [AGENTS.md, .gauntlet/HANDOFF.md]
    protected: [README.md, GLOSSARY.md, "docs/**", "internal/**", "cmd/**", go.mod, go.sum]
    done: go test ./...
    dependsOn: [retro-scout]
```
