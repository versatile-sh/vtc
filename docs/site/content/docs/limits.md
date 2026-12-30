---
title: "What is proven, and the limits"
seoTitle: "What vtc has proven so far, and its limits · vtc"
description: "vtc is new. This page lists what its tests and benchmarks have proven, what nobody has tried yet, what is not wired, and how it differs."
updated: "2026-12-29"
---

vtc is new. This is what is proven and what is not.

| Proven | Not proven |
|---|---|
| Three reviews tried to break the parity between the serial and the parallel run. Their findings are fixed. | No large real project has run it in parallel yet. |
| The race-enabled test suite of this repository passes: unit tests of every package, and command tests that run real shell steps. | One benchmark against plain `go test` is published: on the generated realistic corpus (200 packages, tests that wait and tests that compute), one commit changed, a fresh build cache (changed-cold), `vtc run --affected` took 27.9 s against 65.1 s for `go test ./...` (5 repetitions, the same job, a 4 CPU GitHub Actions runner, [run 48407015619](https://github.com/versatile-labs/orchestrator-bench/actions/runs/48407015619)). With the build cache restored from the parent commit (changed-warm) it did not win: 3.74 s against 3.66 s, and 392 MB of peak memory against 364 MB. The benchmark ran no other repository or Go version, so this README states no other speed for Go. |
| End-to-end runs of the quick start, `--filter`, `--affected` and `shadow` against a two-package Go module with real `go test`. | A selection has not earned trust on a real commit history. |
| The Playwright flow passes an end-to-end test with real chromium in CI (the `ci` workflow, in `.github/workflows/ci.yml`). | The Playwright shards have not run in a real project's CI matrix. |
| Jest shards on a real suite (93 files, 775 tests): the plan is 7% faster than Jest's own `--shard` at 2 shards and 4% at 4. At 8 shards it is 18% slower with the same maximum work, which the measurement attributes to noise and process warm-up; no speed claim is made over Jest's split. | `vtc jest run` and `check` run it; no `split` option does yet. |
| | Linux runs the tests a change reaches on every pull request and push to `main`. The whole suite, the race tests and macOS and Windows run on a full run: a manual dispatch, or a pull request labelled `full` (or `race`, `portability` for one of them); a push to `main` also runs the race tests; a `v*` tag runs the race tests and macOS and Windows. A pull request that changes Go code of a package with OS-specific paths, processes or files (`app`, `exec`, `prebuilt`, `resultcache`, `tmpslot`, `gitrepo`, `fingerprint`, the `go test` splitter), an OS-tagged file, `go.mod` or the workflow runs macOS and Windows without a label. On Windows `--ui=tui` is not available and falls back to the stream. |

Each feature has one state:

| State | Features |
|---|---|
| **In `main` today** | Parallel steps with `needs`, `locks` and a per-step `TMPDIR`, stable across runs for `go test`; run records; split `go test` steps with the completeness check and the parity proof (`compare`, `verify`), packed by recorded time or into exactly `shards` shards with a learned per-package overhead; `shadow` and the selectors with their trust ledger; `--affected` and `--filter`; a trusted `go test` step running only what changed since its last pass, with `--all` and `affected: false`; CPU and memory budgets from the machine, `budget:` or `--cpus` and `--mem`; `plan`; `ls`; `init --from mise`; `isolate: worktree`; split Playwright steps and `playwright plan`, `test`, `check` and `times merge` for a CI matrix; steps split by `spec` or `cypress` and `spec plan`, `test`, `check` and `times merge`; [CI sharding](/docs/ci-matrix) of split `go test` steps across machines (`plan --shards`, `test --shard`, `times merge`, `check` with merged JUnit, summary and coverage, `--flaky`); `inputs` for a result-caching task runner, with `--plan` and `--shard` for one CI shard; `jest run`, `check` and `times merge` for a Jest suite on one machine or a CI matrix; the flaky recheck, timing, JUnit, coverage and partition libraries |
| **Not wired** | Jest as a `split` option |

"Not wired" is not available in `main`: [Being wired](/docs/limits) describes it, and its names may change.

## Being wired

Not available in `main` yet. The names of commands, options and variables below may change before they land.

| Feature | State | What it does |
|---|---|---|
| **Jest** | Commands merged, step option not wired | `split: {by: jest}` shards a Jest suite like a Go one: files come from `jest --listTests --json`, times from the `--json` report or jest-junit into the same store (p75 of the last five), a file with no time costs its size, and exactly the asked number of shards are packed by `internal/split/partition` with a per-file overhead. A shard runs its files through `--runTestsByPath`; a check proves every listed file ran exactly once and names a file added after planning; JUnit XML and Istanbul `coverage-final.json` merge, and a Markdown summary is written. The `internal/split/jest` package does all of it and `vtc jest` drives it; the step option is not wired. Cutting a slow file by test (`--testNamePattern` groups) is opt in, keeps names that JavaScript folds together in one group, runs a file whole (and says so in the plan notes) when a name pattern would pass 24 KiB, and adds one module load per extra process to the coverage counts of the modules it requires. |

Documented features only. No speed is compared, because none is measured ([Status](/docs/limits)). The columns state what plain `go test` and a hand-written CI matrix do: check them against the setup you use.

| | vtc | plain `go test` | A hand-written CI matrix |
|---|---|---|---|
| Unit of work | A step of the configuration; for `go test`, a Go package or a shard of packages or tests | A Go package | One job per hand-picked package group |
| Parallelism | Steps and shards, `--concurrency` (default half the CPUs), within a CPU and memory budget taken from the machine by default | Packages, `-p` | One machine per job |
| Balance | Shards cut by the recorded time of every package and test, so they finish together | none | Group sizes picked by hand, stale as the suite grows |
| Nothing dropped or doubled | A completeness check after every split, and `vtc verify` before | none | none |
| Only what a change reaches | `--affected`, by Go package imports, trusted only after shadow runs agree | no such option | Path filters written by hand |
| Record of a run | `.vtc/runs/<run>/report.json`: status, wall time, CPU time, peak memory and log of each step | the `-json` stream of one invocation | The CI log of each job |
| Proof against the serial run | `vtc compare`: `SAME` or `DIFF` per step, test by test | no such command | no such command |
