# Go example

A Go module of five packages whose tests only wait a known time, so every number below can be checked by hand. Nothing here is a real workload: the point is to see how vtc cuts a test step into shards, what balance to expect, and the proof that the cut run is the serial run.

## The suite

| Package | Shape | Tests | Test time |
|---|---|---|---|
| `catalog` | short tests | 10 top-level tests of 20 to 100 ms | 0.6 s |
| `rates` | many tiny tests | 1 test with 100 subtests of 4 ms | 0.4 s |
| `billing` | medium tests | 4 tests of 1 s | 4 s |
| `ledger` | long tests | 3 tests: `TestPost` 2 s, `TestReconcile` 2 s, `TestClose` 5 s | 9 s |
| `accounts` | slow `TestMain` | `TestMain` waits 2 s, then 2 tests of 1 s | 4 s |
| **Total** | | 20 top-level tests, 120 results with the subtests | **18 s** |

These are the durations the CI workflow runs. They stay in seconds so the whole example uses a few minutes of runner time; scale every wait by the same factor to see bigger numbers, and the arithmetic below scales with it.

## The expected distribution over 3 shards

The ideal is the total over the shards: 18 s / 3 = **6 s** per shard. No shard can finish sooner than the slowest unit it must run whole.

- **Whole packages** (the default, `tests: false`): `ledger` alone takes 9 s, so the slowest shard is at least **9 s**, half again the ideal. The best split is `ledger` | `billing` + `catalog` + `rates` (5 s) | `accounts` (4 s).
- **Cut by test** (this example sets `tests: true`): `ledger` is cut by top-level test, and every shard reaches the ideal. `accounts` is never cut, because it has a `TestMain`.

| Shard | Units | Test time |
|---|---|---|
| 1 | `billing` (4 s), `ledger.TestPost` (2 s) | 6 s |
| 2 | `accounts` (`TestMain` 2 s + 2 s), `ledger.TestReconcile` (2 s) | 6 s |
| 3 | `ledger.TestClose` (5 s), `catalog` (0.6 s), `rates` (0.4 s) | 6 s |

Slowest shard: 6 s, equal to the ideal. vtc's own estimate is a little higher: every package a shard runs also pays its link and start, 0.3 s until vtc has learned the real cost from earlier shards, so the shard of three packages above is estimated at about 6.9 s. With those costs another layout can tie or win, and vtc picks the one whose slowest shard it predicts lightest; `vtc plan` prints the shards it chose.

Plain `go test ./...` is not 18 s either: it runs up to one package per CPU at once, so on a 4-CPU runner its wall time is about the slowest package, `ledger`, 9 s, plus the build. Three shards beat it because `ledger` is cut; with whole packages they would not.

## Commands

From this folder, with the `vtc.yml` that is here (`split: {by: gotest, shards: 3, tests: true}`):

```sh
vtc run --serial --label reference   # the reference: go test -count=1 ./..., unsplit; records every package and test time
vtc plan                             # the 3 shards on this machine, their estimates and the spread
vtc run --all --concurrency 3        # the 3 shards at once on this machine
vtc compare                          # SAME: the split run ran the same tests with the same results
```

Across the jobs of a CI matrix, one job plans, three jobs run one shard each, and a last job checks:

```sh
vtc plan test --shards 3                             # .vtc/plan.json, from the times recorded above
vtc test --shard 0                                   # on job 0; jobs 1 and 2 run --shard 1 and --shard 2
vtc check .vtc/plan.json .vtc/shards/*     # every package and test ran exactly once, every shard passed
vtc times merge .vtc/times.json .vtc/shards/*   # one timing file for the next plan
```

`compare` proves the one-machine split against the serial run. The matrix has no run record to compare, so `check` proves it ran the plan exactly once, and the `examples` workflow also checks, test by test, that the three shard jobs reported the same results as `go test`. A ready-to-copy matrix workflow is in [`../workflows/go-matrix.yml`](../workflows/go-matrix.yml).

## Faults on demand

With no variable set, the tests behave as above. The scenario engine (`internal/sim`) sets these to make the `catalog` tests fail in a known way, without editing a file:

| Variable | Effect |
|---|---|
| `VTC_EXAMPLE_FAULT=<kind>[:<Test>]` | The named `catalog` test (default `TestTea`) gets the fault; several are separated by commas. Kinds: `fail`; `flaky`, which fails one call in `VTC_EXAMPLE_FLAKE_RATE` (default 3) by `VTC_EXAMPLE_SEED`; `timeout`, which waits an hour, so the step's `-timeout` stops it; `panic`; `huge`, which logs about 300 KB and fails; `nonutf8`, which logs bytes that are not UTF-8 and fails |
| `VTC_EXAMPLE_STATE=<dir>` | Where `flaky` counts the calls of each test, so a fixed seed gives the same passes and failures run after run; without it the clock decides |
| `GOFLAGS=-tags=vtc_example_broken` | `catalog` stops compiling (`catalog/broken_test.go`): a build failure with no test events |

## In CI

The [`examples` workflow](../../.github/workflows/examples.yml) runs this module on every pull request that touches the CLI or the examples: plain `go test ./...`, the three shards on one machine with `compare`, and the three shards as a matrix with `check`. Its job summary is a table of wall time (Relógio), CPU time and peak memory for the three.
