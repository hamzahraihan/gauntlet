# Merge retro-tips and lf-record branches

Context: two finished guild runs left unmerged branches. retro-langfuse run: retro-tips node on branch guild/retro-langfuse/retro-tips (AGENTS.md Working tips additions at :95,:97). langfuse-live run: lf-record node on branch guild/langfuse-live/lf-record (trace_export recorded fact across internal/model, internal/trace, internal/run, internal/store, internal/report, README, GLOSSARY). Main checkout is at f994ae6. User said go on after being offered merge/integration nodes. This graph merges both branches into one verified result branch; fast-forwarding main and pushing stay explicit user steps after review. .gauntlet/HANDOFF.md is gitignored and lives only in the main tree (worktree copies do not merge); porting it is a post-merge step, out of scope here.

Standing constraints (every node): free models only; evidence bar (exact command, exit, output); never force-push or reset main; if a merge conflict is non-trivial (same hunk touched by both branches), stop and report failed with the conflicted paths instead of guessing; ADR 0013 (docs/decisions) must not change.

Graph:

```guild-graph
nodes:
  - id: merge-scout
    role: scout
    tier: standard
    goal: "Recon before merging, read-only: confirm branches guild/retro-langfuse/retro-tips and guild/langfuse-live/lf-record exist and their tips; diffstat each against main (f994ae6) and list overlapping paths between the two branch diffs; check main tree status (expected only untracked .ak/ and .opencode/); check status of .guild/plans/retro-langfuse.md and .guild/plans/langfuse-live.md in the main tree (tracked or untracked); confirm neither branch changes docs/decisions or go.mod/go.sum. Recommend merge order. Report file/command evidence. Write nothing."
  - id: merge-integrate
    role: construct
    tier: standard
    maxAttempts: 2
    goal: "Git staging, committing and merging operations described in this goal are required and permitted for this node (including in the lf-record worktree named below); there is no read-only restriction on this node beyond the protected paths. Step 0: branch guild/langfuse-live/lf-record tip is still f994ae6 and its work is uncommitted in C:\\go-projects\\gauntlet\\.guild\\worktrees\\langfuse-live\\lf-record (14 files listed in merge-scout report at .guild/runs/merge-branches/nodes/merge-scout/report.md). In that worktree, stage exactly those 14 files by explicit path (never git add -A) and commit them onto guild/langfuse-live/lf-record with a clear conventional message; verify the branch tip moved and diffstat vs f994ae6 matches the scout list. Then merge guild/retro-langfuse/retro-tips and the updated guild/langfuse-live/lf-record into your integrate branch (based on main f994ae6) in scout order: retro-tips first, lf-record second. Also copy .guild/plans/retro-langfuse.md, .guild/plans/langfuse-live.md and .guild/plans/merge-branches.md from the main tree into your worktree .guild/plans/ and commit them on the integrate branch. If any conflict is non-trivial, abort that merge, leave the tree clean, and report failed listing conflicted paths and hunks. On clean merge verify by content: AGENTS.md Working tips carries both retro tips, internal/model has TraceExportKind and the trace_export field, README carries the Cloud verification checklist. Then run gofmt check on cmd/internal, go vet ./..., and go test ./... and report exact exit codes. Do not merge into main, do not push, do not touch docs/decisions."
    writes: ["internal/**", "cmd/**", "AGENTS.md", "README.md", "GLOSSARY.md", "go.mod", "go.sum", ".guild/**"]
    protected: ["docs/decisions/**"]
    done: go test ./...
    dependsOn: [merge-scout]
```
