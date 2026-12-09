# Jest example

A Jest project of five test files whose tests only wait a known time, so every number below can be checked by hand. It shows how `shinsoku jest` shards a suite on one machine or across CI jobs, what balance to expect, and how the shards are proven to run what plain `npx jest` runs.

The command is still installed as `shinsoku` (the rename to `vtc` is a later change). Install the dependencies with `npm ci` first.

## The suite

| File | Shape | Tests | Test time |
|---|---|---|---|
| `tests/quick.test.js` | short tests | 10 tests of 20 to 100 ms | 0.6 s |
| `tests/many.test.js` | many tiny tests | 100 tests of 4 ms | 0.4 s |
| `tests/medium.test.js` | medium tests | 4 tests of 1 s | 4 s |
| `tests/long.test.js` | long tests, special names | 3 tests: 2 s, 2 s, 5 s | 9 s |
| `tests/setup.test.js` | slow setup | `beforeAll` waits 2 s, then 2 tests of 1 s | 4 s |
| **Total** | | 119 tests | **18 s** |

The three tests of `tests/long.test.js` have names with quotes, brackets, regular expression characters (`.*?|^$`), braces, a backslash, a slash and accented letters. When a file is cut by test, each part is selected by a test name pattern, so these names exercise how vtc escapes and matches them.

These are the durations the CI workflow runs. They stay in seconds so the whole example uses a few minutes of runner time; scale every wait by the same factor to see bigger numbers.

## The expected distribution over 3 shards

The ideal is the total over the shards: 18 s / 3 = **6 s** per shard.

- **Whole files** (`--level file`, the default): `tests/long.test.js` alone takes 9 s, so the slowest shard is at least **9 s**.
- **Cut by test** (`--level test`, used below): the long file is cut by test and every shard can reach the ideal.

| Shard | Units | Test time |
|---|---|---|
| 1 | `medium.test.js` (4 s), long "posts …" (2 s) | 6 s |
| 2 | `setup.test.js` (2 s `beforeAll` + 2 s), long "reconciles …" (2 s) | 6 s |
| 3 | long "closes the book …" (5 s), `quick.test.js` (0.6 s), `many.test.js` (0.4 s) | 6 s |

Slowest shard: 6 s, equal to the ideal. vtc adds a cost for each Jest process and file, so its printed estimate is a little higher and it may choose another layout with the same slowest shard. A file cut in two pieces runs its `beforeAll` in both, which is why keeping `setup.test.js` whole is the cheaper choice.

Plain `npx jest` runs files in parallel on all CPUs but one, a file per worker, so on a 4-CPU runner its wall time is about the slowest file, 9 s.

## Commands

```sh
shinsoku jest run --workers 1 --level test             # one shard: records the time of every test in .shinsoku/jest-times.json
shinsoku jest run --workers 3 --level test             # 3 shards at once on this machine, then the exactly-once check
```

Across the jobs of a CI matrix every job plans from the same listing and the same times file, so the plans are identical, and a last job checks:

```sh
shinsoku jest run --shard 1/3 --level test --times jest-times.json   # on job 1; jobs 2 and 3 run --shard 2/3 and 3/3
shinsoku jest check .shinsoku/jest/*                                  # every planned file ran exactly once, no Jest process failed
shinsoku jest times merge .shinsoku/jest/* --out .shinsoku/jest-times.json   # the times for the next plan
```

Jest has no `shinsoku compare` yet (it is not a `split` option), so the proof is in two parts: `jest check` proves every planned file ran exactly once, and the `examples` workflow checks test by test that the shards reported the same results as `npx jest`. A ready-to-copy matrix workflow is in [`../workflows/jest-matrix.yml`](../workflows/jest-matrix.yml).

## In CI

The [`examples` workflow](../../.github/workflows/examples.yml) runs plain `npx jest`, the three shards on one machine and the three shards as a matrix, and writes a job summary table of wall time (Relógio), CPU time and peak memory for the three.
