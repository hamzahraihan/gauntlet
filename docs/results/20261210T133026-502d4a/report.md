# Gauntlet report: 20261210T133026-502d4a

- run: 20261210T133026-502d4a
- suite: public
- status: completed
- workspace: git-worktree  sandbox: none
- trials: 3  parallel: 2
- started: 2026-12-10T13:30:26+07:00

## Cells

| TASK | PROFILE | PASS | RATE | 95% CI | N | NOT_RUN | AGENT | COST | DIFF | VIOL |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| gjson-invalid-utf8 | deepseek-100m | 0/3 | 0% | [0%, 56%] | 3 | 0 | 8m0.563s | n/a | 1 | 0 |
| gjson-invalid-utf8 | iceman | 3/3 | 100% | [44%, 100%] | 3 | 0 | 2m56.301s | n/a | 1 | 0 |
| runewidth-neutral-width | deepseek-100m | 1/3 | 33% | [6%, 79%] | 3 | 0 | 7m52.831s | n/a | 1 | 0 |
| runewidth-neutral-width | iceman | 3/3 | 100% | [44%, 100%] | 3 | 0 | 4m46.429s | n/a | 1 | 0 |
| uniseg-grapheme-zwj | deepseek-100m | 0/3 | 0% | [0%, 56%] | 3 | 0 | 8m0.712s | n/a | 1 | 0 |
| uniseg-grapheme-zwj | iceman | 3/3 | 100% | [44%, 100%] | 3 | 0 | 6m17.633s | n/a | 1 | 0 |

## Outcomes

| OUTCOME | COUNT |
| --- | --- |
| passed | 10 |
| failed | 0 |
| timeout | 8 |
| budget_exceeded | 0 |
| tampered | 0 |
| not_run | 0 |
| total | 18 |

Pass rate excludes `not_run` trials: a trial that never started because provisioning failed is counted above but not scored.
