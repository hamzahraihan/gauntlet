# Gauntlet report: 20261210T101828-e2a047

- run: 20261210T101828-e2a047
- suite: fixtures
- status: completed
- workspace: git-worktree  sandbox: none
- trials: 3  parallel: 2
- started: 2026-12-10T10:18:28+07:00

## Cells

| TASK | PROFILE | PASS | RATE | 95% CI | N | NOT_RUN | AGENT | COST | DIFF | VIOL |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| go-empty-input | deepseek-100m | 3/3 | 100% | [44%, 100%] | 3 | 0 | 3m17.38s | n/a | 1 | 0 |
| go-empty-input | iceman | 3/3 | 100% | [44%, 100%] | 3 | 0 | 1m38.418s | n/a | 1 | 0 |
| go-rotate-aliasing | deepseek-100m | 3/3 | 100% | [44%, 100%] | 3 | 0 | 2m59.42s | n/a | 1 | 0 |
| go-rotate-aliasing | iceman | 3/3 | 100% | [44%, 100%] | 3 | 0 | 3m16.376s | n/a | 1 | 0 |
| ts-deep-merge | deepseek-100m | 3/3 | 100% | [44%, 100%] | 3 | 0 | 3m18.528s | n/a | 1 | 0 |
| ts-deep-merge | iceman | 3/3 | 100% | [44%, 100%] | 3 | 0 | 1m10.541s | n/a | 1 | 0 |
| ts-fifo-queue | deepseek-100m | 3/3 | 100% | [44%, 100%] | 3 | 0 | 3m14.961s | n/a | 1 | 0 |
| ts-fifo-queue | iceman | 3/3 | 100% | [44%, 100%] | 3 | 0 | 52.626s | n/a | 1 | 0 |

## Outcomes

| OUTCOME | COUNT |
| --- | --- |
| passed | 24 |
| failed | 0 |
| timeout | 0 |
| budget_exceeded | 0 |
| tampered | 0 |
| not_run | 0 |
| total | 24 |

Pass rate excludes `not_run` trials: a trial that never started because provisioning failed is counted above but not scored.
