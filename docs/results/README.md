# Recorded runs

The two runs quoted in the root README, copied from `.gauntlet/runs/` so the
numbers can be audited without rerunning anything. Each directory holds the run
manifest and the Markdown report:

- `run.json` — tool versions, OS, the full 40-character commit of every task,
  the exact profile commands, and the config hash.
- `report.md` — the report Gauntlet generated for the run.

| Run | Suite | Profiles | Trials | Outcomes |
| --- | --- | --- | --- | --- |
| `20261210T101828-e2a047` | fixtures | deepseek-100m, iceman | 3 | 24 passed |
| `20261210T133026-502d4a` | public | deepseek-100m, iceman | 3 | 10 passed, 8 timeout |

`index.html` renders both runs as one static page, using the same renderer
as `gauntlet results`. It comes from the local SQLite store (the rows these
snapshots were copied from), so regenerate it after recording runs:

```sh
go build -o gauntlet ./cmd/gauntlet
./gauntlet results 20261210T133026-502d4a 20261210T101828-e2a047 > docs/results/index.html
```

Explicit run ids are stitched in the order given; with no ids, `gauntlet
results` falls back to the newest runs in the store.

Trials, agent logs and checkouts are deliberately not committed: they are large
and live under `.gauntlet/`, which git ignores. The manifests are self-describing
— the profile commands recorded in them are the ones that actually ran, even
where the checked-in `gauntlet.yaml` has since moved to a model with live quota.

To reproduce:

```sh
go build -o gauntlet ./cmd/gauntlet
./gauntlet run fixtures --trials 3 --parallel 2
./gauntlet run public --trials 3 --parallel 2
```

Both runs were recorded on Windows 11 with Go 1.27.1 and git 2.49.0, using
`workspace: git-worktree` and `sandbox: none` because Antakarsa and agentbox
were not available on that machine.
