# CI workflows to copy

GitHub Actions workflows that run a test suite across three jobs with vtc: one job plans, one job per shard runs exactly its part, and a last job checks that together they ran everything exactly once.

| File | Suite | Plan | Shard | Check |
|---|---|---|---|---|
| [`go-matrix.yml`](go-matrix.yml) | `go test`, a split step named `test` | `plan test --shards 3` | `test --shard i`, from 0 | `check`, then `times merge` |
| [`jest-matrix.yml`](jest-matrix.yml) | Jest | every job plans from the same times file | `jest run --shard i/3`, from 1 | `jest check`, then `jest times merge` |
| [`playwright-matrix.yml`](playwright-matrix.yml) | Playwright, a split step named `e2e` | `playwright plan e2e --shards 3` | `playwright test --shard i`, from 0 | `playwright check`, then `playwright times merge` |
| [`cypress-matrix.yml`](cypress-matrix.yml) | Cypress, a split step named `e2e` | `spec plan e2e --shards 3` | `spec test --shard i`, from 0 | `spec check`, then `spec times merge` |
| [`spec-matrix.yml`](spec-matrix.yml) | pytest, or any runner split by `spec`, a step named `api-tests` | `spec plan api-tests --shards 3` | `spec test --shard i`, from 0 | `spec check`, then `spec times merge` |

To use one:

1. Copy it into `.github/workflows/` of your repository.
2. Set `VTC_REF` to a release tag or a commit of vtc. Every job runs the one binary the first job builds or takes from the cache: a shard refuses a plan made by another build.
3. For every suite but Jest, add the split step to your `vtc.yml`, as in [`../go/vtc.yml`](../go/vtc.yml), [`../playwright/vtc.yml`](../playwright/vtc.yml) and [`../cypress/vtc.yml`](../cypress/vtc.yml). Jest needs no configuration. [`docs/spec-runners.md`](../../docs/spec-runners.md) holds the step of seven runners for `spec-matrix.yml`; set its `TASK` to the name of the step, and install the runner in place of `pip install` on the shard jobs, and on the plan job too when `list` calls it.
4. Change the shard count in two places: the plan (`--shards 3`, or `--shard i/3` for Jest) and the `matrix.shard` list.

The records of a shard are uploaded under the name of the suite: `cypress-shard-0-attempt-1`, `test-results-shard-0-attempt-1` for a suite split by `spec`, `playwright-shard-0`, and `shard-0` for Go and Jest. So whoever reads the artifacts of a commit, a person or a tool, knows what each one holds. No vtc command reads these names. An artifact name is used once per workflow run, so one that is there already, as when a job runs again, is replaced (`overwrite: true`). The files for Cypress and `spec` name the binary and the plan after their suite too, `cypress-vtc` and `spec-plan` for example, so their artifacts do not clash with those of another file in one workflow. To put the Go and the Playwright file into one, rename the `vtc` and `plan` artifacts of one of them.

The vtc that a workflow builds is kept in the Actions cache under its `VTC_REF`, so the first run builds it and later runs take it from there. That took 1 s in place of 26 to 39 s on GitHub's machines. The cache never looks at the source again: name a tag or a commit, not a branch, whose cached build would stay at an old commit. When GitHub has dropped the cache, vtc is built as before.

The timing file is kept in the Actions cache between runs, so each plan is balanced by the times of the last run. The first run has none: Go, Jest and spec files are spread by size, specs that are names get the same weight each, and Playwright hands the split to its own `--shard`, and from the second run on the shards follow the recorded times.

"Re-run failed jobs" repeats only what is needed in the Cypress and `spec` files: from the second attempt on, a shard job downloads the artifacts of its earlier attempts, and `spec test --earlier` runs only the specs that did not pass in the last one. The new record holds the whole shard, so the check proves the suite as in a first attempt. The number of the attempt is in the name of these artifacts, so the screenshots and the videos of a failed attempt stay, until "Re-run all jobs", when GitHub deletes every artifact of the run. [Rerunning failed jobs](../../README.md#spec-rerun) says when a shard runs whole again.

A shard job of the Cypress and `spec` files that GitHub cancels, for example at its `timeout-minutes`, leaves what it ran: `exec` lets vtc get the signal, and `if: always()` uploads the record. With `fail-fast: true` and `--max-failures 1` on `spec test`, the first failed spec ends the whole run, and the check still lists what every shard ran and did not run: [Stopping early](../../README.md#spec-stop).

A machine with 4 processors can run two shards of a Cypress suite at once, so half the shard jobs do the same work. [Several shards on one machine](../../README.md#spec-workers) names the lines to change, and the suites that should not.

Building vtc needs the Go version its own `go.mod` names; the workflows set `GOTOOLCHAIN=auto` for that build, so go fetches it (`setup-go` sets `local`). The Playwright workflow installs browsers on every shard job; drop `npx playwright install --with-deps` if your tests open no page.

These files are examples and are not run by this repository's CI. The workflow that is run, on the example suites, is [`../../.github/workflows/examples.yml`](../../.github/workflows/examples.yml).
