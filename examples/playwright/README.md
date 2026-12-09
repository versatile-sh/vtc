# Playwright example

A Playwright project of five spec files whose tests only wait a known time. They use `@playwright/test` but never open a page, so no browser is installed or started. It shows how vtc shards a Playwright suite on one machine or across CI jobs, what balance to expect, and the proof that the split run is the serial run.

The command is still installed as `shinsoku` (the rename to `vtc` is a later change). Install the dependencies with `npm ci` first.

## The suite

| File | Shape | Tests | Test time |
|---|---|---|---|
| `tests/quick.spec.ts` | short tests | 10 tests of 20 to 100 ms | 0.6 s |
| `tests/many.spec.ts` | many tiny tests | 100 tests of 4 ms | 0.4 s |
| `tests/medium.spec.ts` | medium tests | 4 tests of 1 s | 4 s |
| `tests/long.spec.ts` | long tests, special titles | 3 tests: 2 s, 2 s, 5 s | 9 s |
| `tests/setup.spec.ts` | serial group, slow setup | `beforeAll` waits 2 s, then 2 serial tests of 1 s | 4 s |
| **Total** | | 119 tests | **18 s** |

`playwright.config.ts` sets `workers: 1`, so a plain run takes the sum of the times and the arithmetic stays simple; a suite with more workers splits the same way. `tests/setup.spec.ts` is a serial group (`test.describe.configure({ mode: 'serial' })`), which vtc always keeps on one shard. The titles of `tests/long.spec.ts` carry quotes, brackets, regular expression characters, braces, a backslash and accented letters; the only character a title must not hold is `›`, which separates the parts of a test id.

These are the durations the CI workflow runs. They stay in seconds so the whole example uses a few minutes of runner time; scale every wait by the same factor to see bigger numbers.

## The expected distribution over 3 shards

The ideal is the total over the shards: 18 s / 3 = **6 s** per shard. vtc keeps a file whole unless it is heavier than an even share (`level: auto`): only `tests/long.spec.ts` (9 s > 6 s) is cut.

| Shard | Units | Test time |
|---|---|---|
| 1 | `medium.spec.ts` (4 s), long "posts …" (2 s) | 6 s |
| 2 | `setup.spec.ts` (serial group, 4 s), long "reconciles …" (2 s) | 6 s |
| 3 | long "closes the book …" (5 s), `quick.spec.ts` (0.6 s), `many.spec.ts` (0.4 s) | 6 s |

Slowest shard: 6 s, equal to the ideal; with whole files it would be the 9 s of the long file. vtc's estimate adds 0.5 s for each file a shard runs and 5 s for each shard's start, the same for every shard, so the layout it prints can differ while its slowest shard stays the same.

## Commands

From this folder, with the `shinsoku.yml` that is here (`split: {by: playwright, shards: 3}`):

```sh
shinsoku run --serial --label reference   # the reference: npx playwright test, unsplit; records every test time
shinsoku plan                             # the 3 shards and their estimates
shinsoku run --concurrency 3              # the 3 shards at once on this machine
shinsoku compare                          # SAME: the same tests with the same results
```

Across the jobs of a CI matrix:

```sh
shinsoku playwright plan e2e --shards 3                                    # .shinsoku/playwright-plan.json
shinsoku playwright test --shard 0                                         # on job 0; jobs 1 and 2 run --shard 1 and --shard 2
shinsoku playwright check .shinsoku/playwright-plan.json .shinsoku/playwright/*   # every listed test ran exactly once
shinsoku playwright times merge .shinsoku/playwright/* --out .shinsoku/playwright-times.json
```

A ready-to-copy matrix workflow is in [`../workflows/playwright-matrix.yml`](../workflows/playwright-matrix.yml).

## In CI

The [`examples` workflow](../../.github/workflows/examples.yml) runs plain `npx playwright test`, the three shards on one machine with `compare`, and the three shards as a matrix with `check` and a test-by-test match against the plain run. Its job summary is a table of wall time (Relógio), CPU time and peak memory for the three.
