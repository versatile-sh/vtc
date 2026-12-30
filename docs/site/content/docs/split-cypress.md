---
title: "Split Cypress"
seoTitle: "Split Cypress specs across CI machines · vtc"
description: "Set split by cypress and vtc shares the spec files between shards by recorded time, one Cypress process each, and checks that all of them ran."
updated: "2026-12-29"
---

## Cypress

`split: {by: cypress}` is the same splitter with the parts filled in. `run` must be `npx cypress run` followed by the `args` option, exactly.

```yaml
- id: e2e
  run: npx cypress run --browser chrome
  split: {by: cypress, shards: 4, args: ["--browser", "chrome"]}
```

Each shard is one Cypress process, started through Cypress's Module API, so vtc records every attempt of a test, the tests that passed on a retry (reported as flaky), the browser, the error of each failure, and the screenshots and videos in folders of the shard's own. `files` defaults to `cypress/e2e/**/*.cy.{js,jsx,ts,tsx}`; set it when your `specPattern` is another one or for `--component`. After the run each shard compares `files` with the `specPattern` and `excludeSpecPattern` Cypress resolved, and fails when Cypress would have run a spec no shard was given. It reads both patterns as Cypress does: `*.skip.cy.js` names files at the top of the project only, and a folder in `excludeSpecPattern`, such as `**/wip`, leaves out every spec below it, except for a `specPattern` that starts in that folder. A pattern it cannot read the same way, such as one with `..` or `!(…)`, fails the shard with a `fix:` that names the unread part. A component run leaves out what the `specPattern` of `e2e` selects without telling, so when the two patterns overlap, name the end-to-end specs in the `excludeSpecPattern` of `component` too. `args` refuses the flags a shard sets itself or cannot honour (`--spec`, `--parallel`, `--record`, `--project`, `--auto-cancel-after-failures` and others), each with a `fix:`.

`vtc spec test` starts Cypress with a configuration file of its own, which has the name of yours, loads yours with your TypeScript and your `tsconfig.json`, changes no setting and adds handlers of `before:run`, `before:spec` and `after:spec` next to yours: they write the [progress file](/docs/spec-runners) and [stop early](/docs/spec-runners). `configFile` names your file, as without vtc, in `setupNodeEvents`, in your handlers and in a test that reads `Cypress.config('configFile')`. If Cypress does not start with the file of vtc, vtc says so in the log and starts it again with yours alone: that shard does not stop early, and keeps no spec when it is [cancelled](/docs/spec-runners).

## Across CI machines

Both splitters share one command family:

```sh
vtc spec plan e2e --shards 4                                              # one job: writes .vtc/spec-plan.json
vtc spec test --shard 0                                                   # one job per shard, from 0: writes .vtc/spec/0
vtc spec test --shard 0 --earlier .vtc/earlier                            # that job again: only what did not pass before
vtc spec check .vtc/spec-plan.json .vtc/spec --junit junit.xml --summary summary.md   # one job: the proof
vtc spec times merge .vtc/spec --out .vtc/spec-times.json                 # cache this file for the next plan
```

The specs that failed, or passed only on a retry, in their last recorded run go first in their shard, so a suite that is still broken says so early. The merged times carry the fact, and only the order inside a shard changes: which shard runs a spec, and so the balance, stays the same. `failure-first: false` in `vtc.yml`, or `--failure-first=false` on `vtc spec plan`, keeps path order.

A shard refuses a plan of another vtc build, of other options or of a tree with other specs. `check` passes only when every shard left one record of this plan, every planned spec ran exactly once, and nothing failed. A record folder holds `record.json`, `results.json` (`vtc.spec.results/1`: each spec with its tests, attempts, times and, for Cypress, media paths relative to the folder, the specs that were not run, and which ones [passed in an earlier attempt](/docs/spec-runners)), `junit.xml`, `times.json`, `log.txt` and, for Cypress, `results-files/`. `check` and `times merge` take the folder that holds the record folders, as here, or each of them. In CI, give them the folder that the records were downloaded into and not a pattern such as `.vtc/spec/shard-*`: when only one shard left a record, `actions/download-artifact` puts it into that folder itself, and the pattern finds nothing. Matrix workflows to copy: [`spec-matrix.yml`](https://github.com/versatile-sh/vtc/blob/main/examples/workflows/spec-matrix.yml) and [`cypress-matrix.yml`](https://github.com/versatile-sh/vtc/blob/main/examples/workflows/cypress-matrix.yml).
