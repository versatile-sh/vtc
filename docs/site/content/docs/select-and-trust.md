---
title: "Select and trust"
seoTitle: "Run only the tests a change can reach · vtc"
description: "vtc runs only the tests that a change can reach, and runs everything when it cannot prove which ones those are. The flag --all runs them all."
updated: "2026-12-29"
---

## Changed by default, `--all` for everything

A run executes only the tests a change can reach, and when vtc cannot prove that it runs everything and prints `scope    all: <why>`. Jest is the exception: `vtc jest run` narrows only with `--affected`.

| Stack | Default | Everything | What picks the tests |
|---|---|---|---|
| Go (`vtc run`) | a trusted `go test` step runs what changed since its last pass | `--all` (also `--force`, `--serial`) | the vxc selection, [Since the last pass](/docs/select-and-trust) |
| Jest (`vtc jest run`) | every file; `--affected` runs the files the change since the default branch reaches | the default, or `--all` | vtc's import graph |
| Playwright (`vtc playwright plan`) | on a step with `select: playwright`, what the change reaches | `--all` | vtc's import graph and the coverage map |
| Vitest (`vtc vitest run`) | the files `vitest list --changed` names | `--all` | the runner's own listing |

Every one of them but Jest runs everything, and says why, when there is no base revision (no repository, no default branch, a shallow clone that does not reach the merge base), on a push to the default branch or a scheduled run in CI (`GITHUB_EVENT_NAME` `push` on the `GITHUB_REF` of the default branch, or `schedule`; on GitLab `CI_PIPELINE_SOURCE=schedule`, or `CI_COMMIT_BRANCH` equal to `CI_DEFAULT_BRANCH`), and when the change is one the selector cannot map: a lockfile, a package manifest, a runner config or tsconfig, a CI workflow, a setup file, a fixture folder, a deleted or renamed file, or a file that is no script. A checkout without a branch (a detached `HEAD`, as many CI systems make) at a commit the default branch holds, its tip or an older one, with nothing changed, also runs everything, in all of them and under `--affected` of `vtc jest run`, `vtc run` and `vtc plan`, unless you name a base. So does, in CI (`CI` set, or one of the variables above), the default branch itself with nothing changed; on your own machine it runs nothing, except under `vtc jest run --affected`. A new branch without a change runs nothing. The per-stack rules are in the Jest, Playwright, Vitest and Selection sections below. Naming a base yourself behaves differently per command:

| Command | Base flags | With `--all` | When it cannot narrow |
|---|---|---|---|
| `vtc run` | `--affected` (default branch), `--since <rev>`, `--base <rev>` (needs `--affected`) | refused | narrows only the steps whose selection is trusted; every other step runs whole, with the reason; no merge base (a shallow clone or unrelated histories, `gitrepo.Changes`) makes every step affected |
| `vtc jest run` | `--affected`, `--since <rev>`, `--base <rev>` | refused | refused when the run cannot be narrowed at all (`--workers`, `--level test`, a configured `testSequencer`); a change it cannot map, or no merge base, still runs every file, with the reason |
| `vtc playwright plan` | `--since <rev>` | refused | plans every test, with the reason, when it is unsure; it works on a step with no `select` |
| `vtc vitest run` | `--base <rev>`, instead of the default branch | refused | runs everything, with the reason, on every case listed above; the base does not turn the widening off |

## Task graphs

There is no separate task-graph selector. A gate whose steps list `needs` and `inputs` already skips the steps a change does not reach (`vtc run --affected`, [Selection](/docs/select-and-trust)), and the stack selector then narrows inside each test step. `inputs` stays opt-in: the git-base selection narrows only steps whose selection is trusted, and trust lives in a ledger in the checkout, so a fresh CI clone narrows nothing until the shared ledger ([#357](https://github.com/versatile-sh/vtc/issues/357)) lands.

## Vitest

`vtc vitest run [--all] [--base <rev>] [-- <vitest flags>]` runs only the test files that the runner's own `vitest list --changed <merge base> --filesOnly --json=<file>` names for the change since the default branch, then `vitest run <those files>`; an empty listing prints `NOTHING AFFECTED` and exits 0, and a failing selected test exits 1. `--all` runs everything. It runs everything, and prints `scope    all: <why>`, when it cannot prove a narrower set: no base revision, a push to the default branch or a scheduled run in CI (the variables listed under Jest), a changed lockfile, `package.json`, `vitest`/`vite` config, tsconfig, `.env` file or CI workflow, a changed file in a `setupFiles` or `globalSetup` path read from any `vitest.config.*` or `vite.config.*` of the project (or a config that names them by an expression), a changed file under a `__fixtures__`, `fixtures` or `testdata` folder (the module graph does not see files read through fs), a changed file that is not a script or that was deleted or renamed, a listing that exits non-zero or is not JSON, and a listing that names a file outside the project. Vitest's own module graph decides what a test imports; vtc adds the rules above because that graph does not see them. The runner's output is printed when it ends, not live.

A change to one package does not need the whole check. `vtc run --affected` runs only the steps, and the packages of a split step, that the files changed since the merge base of `--base` (default: the default branch) and `HEAD` can reach. A faster path is only valid if it fails and passes exactly where the full path does, so `vtc` never takes a selection on its word: each step's selection runs in shadow next to the full run, is counted, and narrows a real run only after it has agreed often enough in a row.

```yaml
version: 1
gates:
  check:
    always: [go.work, "tools/**"]
    trust: {agreements: 30}
    steps:
      - id: docs
        run: mise run docs
        inputs: ["docs/**", "!docs/drafts/**"]
      - id: test
        run: go test -race -count=1 ./...
        inputs: ["**/*.go", "**/testdata/**", "go.mod", "go.sum"]
        select: gotest
        split: {by: gotest, target: 2m, flags: "-race -count=1"}
```

## What a change reaches

The changed files are those between the merge base of `--base` and `HEAD`, plus staged, unstaged and untracked files (a rename counts as its old and its new path; files under `.vtc/` never count). Each step is then decided in this order, and the rule that decided is written into the report:

1. **Every step.** A changed file that matches `always` reaches every step. `vtc.yml`, the mise files (`mise.toml`, `.mise.toml`, `mise.*.toml`, `.config/mise/…`), `.tool-versions`, `Makefile`, `justfile` and `Taskfile.yml` are always in the list; yours adds to it. When the changed files cannot be known (no merge base, as in a shallow clone), every step is affected too.
2. **No rule.** A step with no `inputs` and no `select` is always affected.
3. **`inputs`.** Globs relative to the project root: `*` and `?` inside a folder, `**` across folders, a trailing `/` for a whole folder, `!` to exclude. The last pattern that matches a file decides. `*.md` matches only at the root; write `**/*.md` for any folder. A step whose inputs match no changed file is `unaffected`. Inputs must cover what the step reads, including what its `needs` produce.
4. **`select`.** A selector gets the changed files (only those matching `inputs` when the step has them) and answers "all", the units the change reaches, or none. On a split step by the same splitter, the shards are planned again over those units only: the frozen list holds only those units, never the step's whole pattern, and the completeness check judges the shards against them, so a unit the selection left out that runs anyway fails the step as `<id>#check`, as a reached unit that ran in no shard does.

A step that a running step `needs` always runs. Unknown or unmappable changes always widen, never narrow.

## The gotest selector

`select: gotest` is answered by the vxc selection (`github.com/versatile-sh/vxc/test`, run in process as `vxtest -dry-run -format json` at the package level) and records the engine and its module version in the reason, for example `vxc/test v0.4.1-...`. vtc stays the source of what changed: the changed files, trust and shadow, plans and shards. vxc decides which packages a change reaches, and covers a `require`-only `go.mod` bump, cgo and assembly files, a test that runs a built binary, a file a test opens by a literal path and a deleted embedded file.

## Why the default selects more

A test may read a `.go` file by path and assert on its content; `go list` sees only imports, so a change to that file skips the test, a false negative. vxc records those reads and selects the test. On the echo corpus this means 43 packages where `go list` selects 34 (15.6 s against 11.3 s of selected wall), with no false negative from vxc. `tools/selection-fn` (workflow `selection-fn`) proves both by mutation against full runs, including a `readpath` case where `go list` misses the test and vxc selects it. Soundness comes before speed.

vtc answers "all" whenever vxc cannot prove a narrower answer: vxc fails, falls back, warns, selects every package (`go.mod` beyond a `require` bump, `go.work`, an orphan Go file), or did not see a changed file; under strict mode (`run` since the last pass), any changed file that is not a `.go` file. vxc runs under the step's `env` and the process `GOFLAGS`, as the step does. A panic inside vxc runs every package, with the panic in the reason. vxc declines, and `go list` answers with `; go list answered, vxc declined: <why>` added to the reason, only for a step with `isolate`, a run with no git base and no changed file; `go list` can miss a test that reads a changed file by path, so a step that isolates keeps that risk. `packages` and `flags` default to those of a `gotest` split on the same step; `flags` reach vxc after `--`.

`select: {by: gotest, engine: golist}` keeps the previous engine, which lists the step's packages from the main module's own files (file names, `//go:build` and `// +build` lines, package clauses and imports, under the build flags of `flags` and `GOFLAGS`, where the last `-tags` wins as in go) and, for anything it cannot read exactly, with `go list -deps -test -json`. It falls back to `go list` for a workspace, a local replace, vendoring, cgo, assembly or other non-Go sources, embedded files, an experiment or architecture-level build tag, a build flag other than `-tags`, `-race`, `-msan`, `-asan` and `-mod`, cgo on for a cross target, and any import that go would reject. It returns every listed package that a changed package reaches, through its imports or its tests' imports, and answers "all" for `go.mod`, `go.sum`, `go.work`, `vendor/`, a file in no package, a file outside the project and any `go list` error. A change to a package's own test file reaches that package only; a change to its other files, `testdata` included, reaches the packages that import it too. On a step that is not split, `flags` may hold only the build flags that reach `go list` (`-tags`, `-race`, `-msan`, `-asan`, `-mod`, `-modfile`, `-overlay`), written literally. On a split step the split's flag check runs first, before any listing, for `run`, `--filter`, `plan`, `shadow` and `ls --packages`.

Trust is per engine: the ledger names a selection `gotest/vxc <version>` only when vxc answered it (the version is that of go.mod, also when the build information lacks it), and no selector when `go list` answered, so the switch to vxc, a switch back to `golist`, or a new vxc version starts a new streak and shadow earns it again.

## Test level

With `VTC_SELECT_TESTS=vxc` set (off by default; the package level above is on), on a step split by `gotest`, with no `env`, no `isolate` and no `GOFLAGS` in the environment, a narrowed selection against a git base is cut further by the vxc test selection (`github.com/versatile-sh/vxc/test`, run in process as `vxtest -dry-run -format json -granularity test`). Each reached package then runs only the tests whose call graph reaches a changed declaration, through an anchored `-run` per package. A package with no reached test still compiles (`-run '^$'`). A package vxc needs whole runs every test, as does every package when a non-Go file changes. When vxc selects every package (a `go.mod` or orphan file), the step runs in full. When vxc fails, falls back, skips test level (for example, a step flag `-run`), or did not see a changed file, the package-level selection above holds. The engine and its version are written into the rule of the step. `run --since last-pass` keeps its own test-level cut.

## Running only what a change reaches

```sh
vtc plan --affected          # each step's decision and its rule; what forced every step
vtc run --affected          # only trusted selections narrow; every other step runs in full and says why
```

```text
since main: 1 file changed from merge base eb0fa2e91f17
affected   vet  inputs: "**/*.go" matched c/c.go
narrowed   test  gotest: 1 of 3 packages reached
unaffected docs  inputs: no changed file matches
```

A step that does not run is recorded with the status `unaffected` and the rule as its reason. It is never counted as passed: `vtc report` lists it apart (`UNAFFECTED docs: inputs: no changed file matches`), the summary counts it apart (`PASSED in 2.1s (3 ran, 1 unaffected)`), and `vtc compare` against a full run shows it as a `DIFF`. A run where nothing is affected exits 0 with `NOTHING AFFECTED` and the run status `unaffected`, not `passed`. A step that ran and failed fails the run as always. `--affected` refuses `--serial`, which stays the full reference; `--filter` is applied first, then the selection.

## Since the last pass (the default)

```sh
vtc run          # a trusted go test task runs what changed since its last pass; every other task runs whole
vtc run --all    # every package of every task
```

```text
since last pass: 1 file changed
affected   vet  not a go test task split and selected by gotest, so it runs whole
narrowed   test  gotest: 2 of 4 packages reached
unaffected test  example.com/m example.com/m/c
```

Without `--affected`, `--filter`, `--serial`, `--all` or `--force`, each `go test` step that has `select: gotest`, a `gotest` split and no `isolate`, and whose selection is trusted ([Trust](/docs/select-and-trust)), is measured from its own last pass instead of a git revision. When such a step passes in full, or narrowed this way, on a run whose tree did not change while it ran, vtc writes `.vtc/passed/<gate>/<task>.json`: a digest of the content of every file the run's tree hash read (tracked, untracked and ignored Go files), the mode, size and modification time of every other file git ignores, ignored folders included, and a key of the step's definition, the variables it inherits, `go version` and the `go env` that changes a build. A failed, cancelled or unaffected step keeps its earlier record, so a failure runs again until it passes. The next run compares the tree with that record, file by file:

- A changed, added or deleted file goes to the `gotest` selector in strict mode: only a `.go` file in a package's own folder reaches that package, the packages that embed it, and the packages that import any of them, or that package alone for its own `_test.go`. A changed symlink, or any compiled, test or embedded file of a package that resolves through a symlink, makes the step run every package. Any other file makes the step run every package, because a test of any package may read it or a C file may include it: `testdata`, an embedded file, a fixture, assembly, a cgo source or header, a file git ignores, `go.mod`, `go.sum`, `go.work`, vendored code, a nested repository or an `always` file.
- A tree with no change since the last pass skips the step only when go test's own cache provably replays the pass of every package, read without starting go. On Linux and macOS a whole pass records, per `go test` call of its shards, the test binary arguments and the action ID of each test binary's link (`go test -debug-actiongraph`), and a stamp (device, inode, mode, size, modification and change time) of every build input outside the files of the pass: the `GOROOT` sources and tools, the module cache, a `replace` or workspace module outside the repository, and the C compiler when cgo builds a package; a stamp is taken only of a file whose change time is more than 2 seconds before the run started. An unchanged run then reads go's cache as `go test` reads it: the list of variables and files the tests read at the last run of that binary and those arguments, their values now (the variables with the `TMPDIR` the shard gets, the files inside the module by mode, size and modification time, a file changed in the last 2 seconds being no hit), the result for them, which must be a pass newer than `go clean -testcache`. Anything it cannot show makes the step run whole and go test's cache decide (`whole    test  nothing changed since the last pass of test, but go test's cache cannot be shown to replay it (...)`): a changed stamp, variable or file a test reads, another go version or `GOCACHE`, `GOCACHEPROG`, a cross build, a `GOFLAGS` other than at the pass or holding a test flag or `-count`, a flag it does not mirror (`-v`, `-count`, `-cover`, `-bench`, `-fuzz`, `-exec`, `-overlay`, `-modfile`, `-args`…), a narrowed pass, `binaries: reuse`, Fortran, SWIG or `pkg-config` in the build, and Windows. A file outside the module that a test reads does not end the skip, as it does not end go's replay. A different key (another `GOFLAGS`, build tag, variable, toolchain or step definition), or no record at all, makes the step run every package, and the run says why (`whole    test  ...`).
- The packages the change does not reach are recorded as `unaffected` in the selection of `report.json` and printed by `vtc report` (`UNAFFECTED test: 2 packages, not run and not passed: ...`); a step that a change reaches nowhere is `unaffected`. Neither ever counts as passed.

## Tests, not only packages

After a whole pass vtc starts a detached `vtc learn-impact` that builds each package's test binary with coverage, runs every top-level test alone with the step's test binary flags (`-short`, `-cpu`, `-count`, `-parallel`, `-timeout`, also when the effective `GOFLAGS` sets them; the binary is built with its `-tags`, `-race`, `-ldflags`, `-gcflags`, `-asmflags` and `-trimpath`), twice, so a test whose coverage differs between runs, or that skips or has a skipped subtest while learning, always runs, and stores which functions each test executes in `.vtc/impact/<gate>-<step>.json`, under a lock file. The map is used only when it was learned on exactly the tree of the last pass, for the same key and Go version. With it, when every changed file is a `.go` file the pass knew and only function bodies changed, an affected package runs just the tests that execute those functions (`-run '^(TestA|TestB)$'`); when no learned test of a package covers a changed function that its tests link, the package runs whole, and a package that does not link the changed code still builds (`-run '^$'`). Any other change (a signature, import, `var`, `const`, type, `init`, comment or directive, a new or deleted file, a non-Go file) runs the affected packages whole, and so do packages that run commands or parse Go (`os/exec`, `syscall`, `plugin`, `go/*`, `debug/*`), that call `os.StartProcess`, that build with a package depending on `os/exec` or a project package or non-standard dependency that starts a process, use cgo, `//go:linkname` or `//go:embed`, or whose tests failed while learning. The same trust streak gates the test-level cut, and the selection rule says `N of M tests in <package>`.

## Every package on a push to the default branch or a schedule

The default run reads CI's event: a push to the default branch (`GITHUB_EVENT_NAME=push` on its `GITHUB_REF`, or on GitLab `CI_COMMIT_BRANCH` equal to `CI_DEFAULT_BRANCH`), a push when the default branch cannot be named, and a scheduled run (`GITHUB_EVENT_NAME=schedule`, `CI_PIPELINE_SOURCE=schedule`) all run every package, as `--all` does, and print `scope    all: <why>` before the steps. `--all`, `--force` and `--serial` print `scope    all: --all`, `scope    all: --force` and `scope    all: --serial, the reference run`. A pull request or another branch keeps the since-last-pass selection above.

An untrusted step runs every package, still records its passes, and keeps earning trust through `vtc shadow` as below. A run that narrowed or skipped a step carries its selection with `since: "last pass"`, so `vtc compare` never takes it as the full parallel run, and shows what it left out as `DIFF` when it is named; prove a parallel gate with `vtc run --all`. The completeness check of a narrowed step judges its shards against the packages it ran. A test that reads another package's Go source files as data, or builds it with `go run ../tool`, is not followed: run it with `--all`.

## Shadow: earning trust

```sh
vtc shadow                   # the selection against the default branch, then the full run, then the comparison
vtc shadow status            # streaks, misses, flakes, time saved
```

`vtc shadow` runs the selection as it is, trusted or not, then the full gate on the same tree, with every `go test` split step forced fresh (`-count=1`, go test's cache bypassed) except a wrapper `command`, which runs as written, so a selection that replays from the cache is still checked against tests that really ran. Both runs record the tree hash of the files they saw (`git` in `report.json`), and shadow hashes the tree again when the full run ends; when a head or a tree differs, because a step wrote a file that is not ignored (or an ignored Go file) or the tree was edited meanwhile, shadow stops, exits 1 and writes nothing, since two runs of different files prove nothing about the selection. A full-run step whose command, folder and isolation are identical to one the selection already ran reuses its result and is marked `reused_from` in the full run's `report.json` (`--independent-full` reruns it); a reused shard's results still feed the completeness check. Then, for each step of the file, by status, exit code, package result and test result:

- **AGREE**: every package and test the selection ran ended as in the full run, and every package or test that failed in the full run was among them. Packages the selection left out may only have passed.
- **MISS**: the full run failed on a step or a test the selection skipped; printed with the step, the tests and the changed files.
- **DIFFER**: the selection failed where the full run passed (its completeness check included), or the reverse, or a package or test both ran ended differently or ran on one side only.
- **FLAKY**: a disagreement that did not come back when the differing step ran once more on both sides (`--confirm`, on by default).
- **UNPROVEN**: a side was cancelled, timed out or stopped, or a shard that ran left no results, or a split step agreed but its full run could not be made fresh (`-count=1`), so go test may have replayed both sides; the step proves nothing either way.

```text
AGREE  vet  selection affected, passed vs full passed
MISS   test  selection narrowed, passed vs full failed: failed in the full run outside the selection: example.com/m/b, example.com/m/b.TestB; confirmed by a rerun
       changed: a/a.go
MISS: the selection disagreed with the full run on 1 step of 2; their streaks are reset
```

Each shadow run appends one JSON line to `.vtc/shadow/ledger.jsonl`: the commit, the tree hash, the merge base, the count and a hash of the changed files, the two run names and, per step, whether it was selected, both statuses, the verdict and the wall saved. A cancelled or refused shadow run writes nothing. `vtc shadow status` reads it: an agreement extends a step's streak only when the selection actually narrowed or skipped that step, and only once per tree and set of changed files (per commit for a line without a tree), so a step that ran whole, or the same change shadowed again, earns nothing, while the same commit with other uncommitted content is a new proof; a miss or a differ resets the streak to zero; a flaky or unproven line leaves it as it was, and flaky lines are listed.

## Trust

`trust: {agreements: N}` on a gate lets `vtc run --affected` narrow a step only once its streak reaches `N`. Below it, or without `trust`, the step runs in full and the run says why (`selection not trusted yet (12 agreements in a row, trust needs 30)`). So a selection goes from shadow to enforced step by step, and a single miss sends it back to shadow. `--force-selection` narrows every step anyway, for experiments; the report records it (`"forced": true`).

The ledger lives in the checkout, so a fresh clone, a CI runner included, starts with no trust; keep running `vtc shadow` where the ledger is kept.
