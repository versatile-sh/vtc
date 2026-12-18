# CI workflows to copy

GitHub Actions workflows that run a test suite across three jobs with vtc: one job plans, one job per shard runs exactly its part, and a last job checks that together they ran everything exactly once.

| File | Suite | Plan | Shard | Check |
|---|---|---|---|---|
| [`go-matrix.yml`](go-matrix.yml) | `go test`, a split step named `test` | `plan test --shards 3` | `test --shard i`, from 0 | `check`, then `times merge` |
| [`jest-matrix.yml`](jest-matrix.yml) | Jest | every job plans from the same times file | `jest run --shard i/3`, from 1 | `jest check`, then `jest times merge` |
| [`playwright-matrix.yml`](playwright-matrix.yml) | Playwright, a split step named `e2e` | `playwright plan e2e --shards 3` | `playwright test --shard i`, from 0 | `playwright check`, then `playwright times merge` |

To use one:

1. Copy it into `.github/workflows/` of your repository.
2. Set `VTC_REF` to a release tag or a commit of vtc. Every job runs the one binary the first job builds: a shard refuses a plan made by another build.
3. For Go and Playwright, add the split step to your `vtc.yml`, as in [`../go/vtc.yml`](../go/vtc.yml) and [`../playwright/vtc.yml`](../playwright/vtc.yml). Jest needs no configuration.
4. Change the shard count in two places: the plan (`--shards 3`, or `--shard i/3` for Jest) and the `matrix.shard` list.

The timing file is kept in the Actions cache between runs, so each plan is balanced by the times of the last run. The first run has none: Go and Jest spread the units by size and Playwright hands the split to its own `--shard`, and from the second run on the shards follow the recorded times.

Building vtc needs the Go version its own `go.mod` names; the workflows set `GOTOOLCHAIN=auto` for that build, so go fetches it (`setup-go` sets `local`). The Playwright workflow installs browsers on every shard job; drop `npx playwright install --with-deps` if your tests open no page.

These files are examples and are not run by this repository's CI. The workflow that is run, on the example suites, is [`../../.github/workflows/examples.yml`](../../.github/workflows/examples.yml).

## Local CI simulation with `act`

To run the Go 3-shard matrix locally in Linux containers (requiring Docker and [`act`](https://github.com/nektos/act)) using the `vtc` built from this checkout and collect the resulting shard records into `<dir>/.vtc/runs` for `vtc ui`:

```sh
mise run sim:ci -- /path/to/dir                  # push event, 3 shards
mise run sim:ci -- /path/to/dir --pr             # pull_request event (testdata/sim/ci/event-pr.json)
mise run sim:ci -- /path/to/dir --lost-shard 1   # fail shard 1 before upload so check fails and ui sees 2/3 shards
```

The simulation uses [`../../testdata/sim/ci/go-matrix.yml`](../../testdata/sim/ci/go-matrix.yml) rather than modifying `go-matrix.yml`: it mounts the cross-compiled `vtc` binary from the working tree instead of cloning `VTC_REF` from GitHub, pins `actions/upload-artifact` and `actions/download-artifact` at v4 for `act 0.2.99` artifact-server compatibility, and uploads each shard's `.vtc/runs` record so `tools/sim-ci.sh` can unpack them into `<dir>/.vtc/runs`.
