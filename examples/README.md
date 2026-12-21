# Examples

Small projects whose tests only wait a known time, so the balance vtc reaches and the proof it gives can be checked by hand. Each example has a table of its tests and their durations, the distribution to expect over its shards with the arithmetic, and the commands to copy.

| Example | Runner | Shows |
|---|---|---|
| [`go/`](go/) | `go test` | 5 packages, 18 s of tests, cut into 3 shards of 6 s; a slow `TestMain` kept whole; `compare` against the serial run |
| [`jest/`](jest/) | Jest | 5 files, 18 s of tests, 3 shards on one machine or a CI matrix; test names with special characters |
| [`playwright/`](playwright/) | Playwright | 5 specs, 18 s of tests, 3 shards; a serial group kept whole; no browser needed |
| [`cypress/`](cypress/) | Cypress | 5 specs, 18 s of waits, 3 shards; whole spec files; attempts, screenshots and videos per shard |
| [`monorepo/`](monorepo/) | Jest and Playwright | 2 apps and a shared package; every app at once; only the apps a change reaches |
| [`workflows/`](workflows/) | GitHub Actions | Ready-to-copy matrix workflows for Go, Jest, Playwright, Cypress and any runner that writes JUnit |

The [`examples` workflow](../.github/workflows/examples.yml) runs every example on each pull request that touches the CLI or the examples, and on demand. For each one it runs the plain runner, vtc on one machine and vtc across a matrix of jobs; it fails unless `compare` says SAME (Go, Playwright, Cypress and the monorepo), `check` passes, and the shards report the same test results as the plain run (for Cypress, `compare` proves this). Its job summary holds a table of wall time (Relógio), CPU time and peak memory per example.
