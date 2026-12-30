---
title: "Proof model"
seoTitle: "What SAME proves about a faster test run · vtc"
description: "vtc compare prints SAME for a step only when both runs saw the same files, ran the same command and got the same result for every test."
updated: "2026-12-29"
---

`vtc compare` prints `SAME` for a step only when all of this holds:

- **The same tree.** Both runs saw the same head commit, the same tree hash (every tracked and untracked file that git does not ignore, `.vtc` excluded) and the same dirty flag. Otherwise the `run` row is a `DIFF`, unless you pass `--allow-different-tree`, which says so in the output.
- **The same command and outcome.** The step ran the same command list with the same status and exit code. A split step counts as passed when the unsplit step passed and every shard passed, or failed when at least one shard failed.
- **The same tests.** For a split step, the `go test -json` streams of both runs hold the same tests and subtests, each with the same result, each run the same number of times; a package has the same result on both sides.

A step that was cancelled, timed out or skipped because the run stopped proves nothing and is a `DIFF`.

What `SAME` does not prove:

- **Ignored files.** The tree hash does not see files git ignores. A step that reads one can differ between two runs of the "same" tree.
- **The network and the clock.** A test that depends on either can pass in one run and fail in the other; `compare` reports the difference and cannot say which run was right. `vtc shadow` reruns a disagreement once on both sides and marks one that does not come back as flaky.
- **Other trees.** `SAME` is evidence for the tree both runs saw. It says nothing about the next commit.

The full procedure is in [Proving a parallel gate](/docs/proof).

A parallel check is only worth having if it fails and passes exactly where the serial one does.

1. Make every split step run its tests rather than replay them: its `flags` and `run` hold `-count=1` for the proof. Without it, go test may replay a package's result from its cache on either side, and an agreement on a replay proves nothing about the split; `vtc compare` names each package replayed that way. On a clean tree, run the reference: `vtc run --serial --label reference`.
2. Run the parallel gate on the same tree: `vtc run`.
3. `vtc compare` (or `vtc compare <reference> <parallel>`) must print `SAME` for every step and exit 0. It compares the command list, the status and the exit code of each step. It first checks the runs themselves: a run that did not finish, a cancelled run, another gate, another head commit, another tree hash, another dirty flag, a tree that could not be hashed, a tree that changed while a run ran (`the tree changed during run <name>`, for either run), runs outside git, or another `inputs` hash (go version, `go env`, the `go.work` `GOWORK` names in the project root, the env of a step) is a `DIFF` on a `run` row, because SAME needs proof that both runs saw the same files and toolchain. `--allow-different-tree` accepts another or an unknown tree and prints a `note` that says so. What the proof covers: every tracked file and every untracked file that is not ignored, in the whole repository and its nested repositories, except `.vtc`, whatever the index marks unchanged; every ignored `.go`, `go.mod`, `go.sum`, `go.work` and `go.work.sum` file outside an ignored folder, so a step's own `dir:` `go.work` counts through the tree whether or not it is ignored; the content of symlink targets outside the repository; the toolchain and environment in `inputs`. What it does not cover: other ignored files (build output, `node_modules`, a `.env`) and any file under an ignored folder, other variables of the process environment, collision-crafted SHA-1 files (object ids are computed without collision detection), files outside the repository reached other than through a tracked symlink, the network and the clock. A step that generates files the repository does not ignore changes the tree of the next run, so ignore generated output (or remove it between runs), and keep ignored inputs the same between the two runs yourself. Time limits are outside the claim: a step that timed out is not comparable, so it is a `DIFF`, never `SAME`, and compare prints a note that says so; a parallel run may pass where the serial one timed out only because it is faster, or time out where the serial one passed because its shards spend one budget and, with fewer jobs than go test runs packages at once, run one after another. go test's own default limit of 10 minutes per package binary is outside the claim too: a cut package whose tests together take longer fails in the serial run and may pass cut, and compare shows that as a test `DIFF`. Tests that modify the module tree while they run (write, edit or remove a file the tree covers, a generated `_test.go` included) are outside the claim: shards compile packages at different moments, so they can see another version of the tree than the serial run did. Each run hashes the tree again when its steps end (re-reading only the files whose size, times, inode or mode changed, or that were modified within 2 seconds of the first hash) and records it as `end_tree`, or as `unhashable: <reason>` when it cannot be hashed; compare prints `DIFF` on the `run` row with `could not be hashed when its steps ended` for the latter, and when it differs from the start, compare prints `DIFF` on the `run` row with `the tree changed during run <name>`, in both cases whatever `--allow-different-tree` says. A step that generates ignored Go files one by one (`*.pb.go`, `*_mock.go`) therefore marks the first run on a tree without them this way: generate them once before the reference run, or write them into an ignored folder. A step that was cancelled or skipped because the run stopped proves nothing and is a `DIFF`; one skipped because a need failed on both sides is `SAME`.
4. Break one step on purpose (an environment variable a step tests, or an edited file), run both again and check that `vtc compare` reports the same failure on both sides, and that comparing a passing run with the broken one prints `DIFF` for that step.
5. A `DIFF` on a passing tree means two steps interfere: add a `lock` for the resource they share, or a `needs` for the order they rely on, and repeat.

`vtc report` on both runs shows the total wall time against the sum of step walls: the ratio is how much parallelism the gate got.

## Proving a split step

A split step is one row of `vtc compare`, whatever the number of shards on each side, and it is `SAME` only when all hold:

- **The command.** The unsplit command the shards stand for is the serial one: a split run with `-race` dropped is a `DIFF`.

- **The outcome.** The unsplit step passed and every shard passed, or the unsplit step failed and at least one shard failed. One skipped on both sides is also `SAME`.
- **The tests.** Read from the `-json` streams kept in both run folders, the same tests and subtests ran, each with the same result (`pass`, `fail`, `skip`). A test that ran on one side only is a `DIFF` that names it (`only in <run>: example.com/m/pkg.TestX`); a test that ran a different number of times on the two sides, as a doubled shard would, is a `DIFF` (`ran a different number of times`); a test that passed on one side and failed on the other is a `DIFF` (`result differs`). A missing stream of a part that ran is a `DIFF`, never a pass.
- **The packages.** Each package has the same result on both sides, aggregated over the shards that ran it: `pass`, `fail` (a failing `TestMain` or `init` included), `build-failed` or `no-tests`; a package reported on one side only is a `DIFF`.

```text
SAME  vet
SAME  test  (passed, 1 part vs 3 parts, 6 tests agree)
SAME  done
SAME: 3 steps agree between 20261207T202901Z-nogit-serial-reference and 20261207T202903Z-nogit-parallel
```

This is the proof that splitting dropped and doubled nothing on the tree it ran on, for every package that ran on both sides. A package go test replayed from its cache is named on the row (`2 packages replayed from go's test cache in <run> (…): for them this agreement is a replay of an earlier run, not a run, so prove with -count=1`): for it the agreement only repeats an earlier result. `vtc verify` makes the same promise before anything runs: it lists every package and every top-level test again and checks that each falls in exactly one shard (for example that `-run '^(TestFoo)$'` does not also catch `TestFooBar`). Run `vtc verify` in the pre-push hook, and the serial reference with `vtc compare` whenever the shards change shape: after a big move of times, a new package, or a change of `target`.
