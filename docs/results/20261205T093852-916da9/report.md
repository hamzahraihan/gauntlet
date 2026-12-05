# Gauntlet report: 20261205T093852-916da9

- run: 20261205T093852-916da9
- suite: fixtures
- status: completed
- workspace: git-worktree  sandbox: none
- trials: 3  parallel: 2
- started: 2026-12-05T09:38:52+07:00

## Cells

| TASK | PROFILE | PASS | RATE | 95% CI | N | NOT_RUN | AGENT | COST | DIFF | VIOL |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| go-empty-input | deepseek-flash | 3/3 | 100% | [44%, 100%] | 3 | 0 | 1m3.512s | n/a | 1 | 0 |
| go-empty-input | flint | 3/3 | 100% | [44%, 100%] | 3 | 0 | 1m42.976s | n/a | 1 | 0 |
| ts-fifo-queue | deepseek-flash | 3/3 | 100% | [44%, 100%] | 3 | 0 | 59.104s | n/a | 1 | 0 |
| ts-fifo-queue | flint | 3/3 | 100% | [44%, 100%] | 3 | 0 | 1m0.668s | n/a | 1 | 0 |

## Outcomes

| OUTCOME | COUNT |
| --- | --- |
| passed | 12 |
| failed | 0 |
| timeout | 0 |
| budget_exceeded | 0 |
| tampered | 0 |
| not_run | 0 |
| total | 12 |

Pass rate excludes `not_run` trials: a trial that never started because provisioning failed is counted above but not scored.
