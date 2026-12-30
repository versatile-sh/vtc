---
title: "How it works"
seoTitle: "How vtc splits tests and checks that none was lost · vtc"
description: "vtc runs the steps of vtc.yml side by side, cuts long test steps into parts of equal time, and checks that each test ran exactly once."
updated: "2026-12-29"
---

A serial test step finishes when its slowest package does, and a hand-made split across CI machines drifts: nobody notices when a package is dropped from every shard or counted twice. vtc owns that problem. It runs the commands of a gate as steps that run together when they can, cuts a long test step into shards of about the same recorded time, for `go test` and for Playwright, checks after the run that every package and test ran exactly once, and keeps every run on disk with the status, wall time, CPU time, peak memory and log of each step.

A faster path is only worth having if it fails and passes exactly where the full path does. So vtc never asks you to take a faster run on its word: `vtc compare` prints `SAME` or `DIFF` for every step against a serial reference run of the same tree, and a selection by imports narrows a run only after it has agreed with the full run often enough.

| For | You get | Start with |
|---|---|---|
| **A team with a slow Go test step** | Shards balanced by recorded time, on one machine or [across a CI matrix](/docs/ci-matrix), and a check that no package or test was dropped or run twice | [Split steps](/docs/split-go) |
| **A team with a Playwright suite in CI** | One plan, one shard per machine, merged times and JUnit, and a check that every test ran exactly once | [Split steps](/docs/split-go) |
| **A team that wants to run only what a change reaches** | Selection by Go imports, earned in shadow runs before it narrows anything | [Selection and trust](/docs/select-and-trust) |
| **A team with a Jest suite** | `vtc jest run` shards a Jest suite by recorded time across workers on one machine or as a CI shard, merges JUnit and checks that every test file ran exactly once | [Split steps](/docs/split-go) |
| **A team with Cypress, or any runner that writes JUnit: pytest, RSpec, Gradle, Maven, .NET, cargo nextest** | `split: {by: cypress}` or `split: {by: spec}`, from configuration alone: shards by recorded time and a check that every spec ran exactly once | [Any runner that writes JUnit](/docs/spec-runners) |

It does not build, lint or test anything itself: a step is a shell command run with `sh -c`, and the splitters and selectors understand test runners. Caching results and scheduling a whole repository are the work of a task runner such as the separate [shinsoku](https://shinsoku.versatile.sh); vtc does not depend on it or call it.

1. **Steps.** The configuration is checked when it loads: unknown keys, duplicate ids, unknown `needs` and cycles stop everything with the file and the fix. Steps run in waves by their `needs`, two holders of one `lock` never run together, and each step gets its own empty `TMPDIR`. A step can run in its own git worktree (`isolate: worktree`). With `--cpus` or `--mem`, a step also waits until the cores and memory it used before fit the budget.
2. **Shards.** A split test step is planned when its needs have passed: packages are packed by the times of earlier runs into shards that finish together. With `--affected` or `--filter` the step and its packages are narrowed first. A Playwright step is planned the same way, from the listing of its tests.
3. **Check.** When the shards end, vtc lists the packages and tests again and fails the step, as `<id>#check`, if a unit ran in no shard or in two.
4. **Records.** Every run writes `.vtc/runs/<run>/` with `report.json` and one log per step, and the unit times that the next plan uses.
5. **Compare.** `vtc compare` sets the parallel run against the serial reference: same tree, same commands, same status and exit code per step, and for a split step the same tests with the same results. `SAME` or `DIFF`, exit 1 on any `DIFF`.
