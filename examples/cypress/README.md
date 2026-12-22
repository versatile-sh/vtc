# Cypress example

A Cypress project of five spec files whose tests only wait a known time. They visit no page, so no server is needed. It shows how vtc shards a Cypress suite on one machine or across CI jobs, what balance to expect, and the proof that every spec ran exactly once.

Install the dependencies with `npm ci` first; it also downloads the Cypress binary.

## The suite

| File | Test time |
|---|---|
| `cypress/e2e/checkout.cy.js` | 6 s |
| `cypress/e2e/search.cy.js` | 5 s |
| `cypress/e2e/login.cy.js` | 4 s |
| `cypress/e2e/profile.cy.js` | 2 s |
| `cypress/e2e/cart.cy.js` | 1 s |
| **Total** | **18 s** |

## The expected distribution over 3 shards

The ideal is the total over the shards: 18 s / 3 = **6 s** per shard. A spec file is never cut.

| Shard | Specs | Test time |
|---|---|---|
| 1 | `checkout` (6 s) | 6 s |
| 2 | `search` (5 s), `cart` (1 s) | 6 s |
| 3 | `login` (4 s), `profile` (2 s) | 6 s |

The first plan has no recorded time and spreads the specs by file size; the plans after it follow the times. Each shard also starts Cypress and a browser, which costs several seconds on every shard, so three shards on one machine finish well after 6 s, and on a small machine they may take longer than one plain run.

## Commands

From this folder, with the `vtc.yml` that is here (`split: {by: cypress, shards: 3}`):

```sh
vtc run --serial --label reference   # the reference: every spec in one Cypress run; records every spec time
vtc plan                             # the 3 shards and their estimates
vtc run --concurrency 3              # the 3 shards at once on this machine
vtc compare                          # SAME: the same tests with the same results
```

Across the jobs of a CI matrix:

```sh
vtc spec plan e2e --shards 3                                # .vtc/spec-plan.json
vtc spec test --shard 0                                     # on job 0; jobs 1 and 2 run --shard 1 and --shard 2
vtc spec test --shard 0 --earlier .vtc/earlier              # job 0 again: only the specs that did not pass before
vtc spec check .vtc/spec-plan.json .vtc/spec/*              # every planned spec ran exactly once
vtc spec times merge .vtc/spec/* --out .vtc/spec-times.json
```

A ready-to-copy matrix workflow is in [`../workflows/cypress-matrix.yml`](../workflows/cypress-matrix.yml).

## In CI

The [`examples` workflow](../../.github/workflows/examples.yml) runs plain `npx cypress run`, the three shards on one machine with `compare`, and the three shards as a matrix with `check`. Its job summary is a table of wall time (Relógio), CPU time and peak memory for the three.
