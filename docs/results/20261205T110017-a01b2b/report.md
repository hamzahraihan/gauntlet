# Gauntlet report: 20261205T110017-a01b2b

- run: 20261205T110017-a01b2b
- suite: public
- status: completed
- workspace: git-worktree  sandbox: none
- trials: 3  parallel: 2
- started: 2026-12-05T11:00:17+07:00

## Cells

| TASK | PROFILE | PASS | RATE | 95% CI | N | NOT_RUN | AGENT | COST | DIFF | VIOL |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| gjson-invalid-utf8 | deepseek-100m | 0/3 | 0% | [0%, 56%] | 3 | 0 | 8m0.438s | n/a | 1 | 0 |
| runewidth-neutral-width | deepseek-100m | 1/3 | 33% | [6%, 79%] | 3 | 0 | 7m42.813s | n/a | 1 | 0 |
| uniseg-grapheme-zwj | deepseek-100m | 2/3 | 67% | [21%, 94%] | 3 | 0 | 6m51.022s | n/a | 1 | 0 |

## Outcomes

| OUTCOME | COUNT |
| --- | --- |
| passed | 3 |
| failed | 0 |
| timeout | 6 |
| budget_exceeded | 0 |
| tampered | 0 |
| not_run | 0 |
| total | 9 |

Pass rate excludes `not_run` trials: a trial that never started because provisioning failed is counted above but not scored.
